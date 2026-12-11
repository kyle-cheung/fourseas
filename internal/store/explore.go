package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/duckdb/duckdb-go/v2"
	"github.com/shopspring/decimal"

	"github.com/kyle-cheung/fourseas/providence/internal/model"
)

// ErrReadOnlyQuery is returned when a user-supplied SQL statement is not a
// read-only query.
var ErrReadOnlyQuery = errors.New("only read-only queries (SELECT, WITH, SHOW, DESCRIBE, EXPLAIN, SUMMARIZE) are allowed")

// TableInfo describes one table or view in the main DuckDB schema.
type TableInfo struct {
	Name string
	Type string
	Rows int64
}

// QueryResult is the tabular result of browsing a table or running a read-only
// SQL query.
type QueryResult struct {
	Columns   []string
	Rows      [][]string
	Truncated bool
}

// OpenReadOnly opens an existing DuckDB file in read-only mode without mutating
// the schema.
func OpenReadOnly(path string) (*Store, error) {
	dsn := path
	if path != ":memory:" && path != "" {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		dsn = path + sep + "access_mode=READ_ONLY"
	}
	db, err := sql.Open("duckdb", dsn)
	if err != nil {
		return nil, fmt.Errorf("open duckdb read-only at %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// Tables returns every base table and view in the main schema with its row count.
func (s *Store) Tables(ctx context.Context) ([]TableInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT table_name, table_type
		FROM information_schema.tables
		WHERE table_schema = 'main'
		ORDER BY CASE WHEN table_type = 'VIEW' THEN 0 ELSE 1 END, table_name`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer rows.Close()

	var infos []TableInfo
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			return nil, fmt.Errorf("scan table info: %w", err)
		}
		shortType := "TABLE"
		if strings.EqualFold(kind, "VIEW") {
			shortType = "VIEW"
		}
		infos = append(infos, TableInfo{Name: name, Type: shortType})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range infos {
		var count int64
		q := fmt.Sprintf("SELECT COUNT(*) FROM %s", quoteIdent(infos[i].Name))
		if err := s.db.QueryRowContext(ctx, q).Scan(&count); err != nil {
			return nil, fmt.Errorf("count %s: %w", infos[i].Name, err)
		}
		infos[i].Rows = count
	}
	return infos, nil
}

// TableRows returns up to limit rows from a known table or view in main.
func (s *Store) TableRows(ctx context.Context, tableName string, limit int) (QueryResult, error) {
	if limit <= 0 {
		limit = 200
	}
	var exists int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM information_schema.tables
		WHERE table_schema = 'main' AND table_name = ?`, tableName).Scan(&exists)
	if err != nil {
		return QueryResult{}, fmt.Errorf("check table %s: %w", tableName, err)
	}
	if exists == 0 {
		return QueryResult{}, fmt.Errorf("table %q not found", tableName)
	}

	var hasDate int
	_ = s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM information_schema.columns
		WHERE table_schema = 'main' AND table_name = ? AND column_name = 'date'`, tableName).Scan(&hasDate)

	orderClause := ""
	if hasDate > 0 {
		orderClause = " ORDER BY date DESC"
	}
	q := fmt.Sprintf("SELECT * FROM %s%s LIMIT %d", quoteIdent(tableName), orderClause, limit+1)
	return s.scanResult(ctx, q, limit)
}

// QueryReadOnly runs one read-only SQL statement and returns up to limit rows.
func (s *Store) QueryReadOnly(ctx context.Context, query string, limit int) (QueryResult, error) {
	if limit <= 0 {
		limit = 200
	}
	cleaned, err := validateReadOnlySQL(query)
	if err != nil {
		return QueryResult{}, err
	}
	return s.scanResult(ctx, cleaned, limit)
}

// TransactionsForAccount returns all non-superseded rows from v_transactions,
// optionally filtered to one account, newest first.
func (s *Store) TransactionsForAccount(ctx context.Context, accountID string) ([]model.TransactionView, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if accountID == "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+transactionViewColumns+`
			FROM `+transactionsView+`
			ORDER BY date DESC, external_id DESC`)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+transactionViewColumns+`
			FROM `+transactionsView+`
			WHERE account_id = ?
			ORDER BY date DESC, external_id DESC`, accountID)
	}
	if err != nil {
		return nil, fmt.Errorf("query %s: %w", transactionsView, err)
	}
	defer rows.Close()

	var out []model.TransactionView
	for rows.Next() {
		view, err := scanTransactionView(rows)
		if err != nil {
			return nil, fmt.Errorf("scan view row: %w", err)
		}
		out = append(out, view)
	}
	return out, rows.Err()
}

func (s *Store) scanResult(ctx context.Context, query string, limit int) (QueryResult, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return QueryResult{}, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return QueryResult{}, fmt.Errorf("read columns: %w", err)
	}

	raw := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range raw {
		ptrs[i] = &raw[i]
	}

	var resultRows [][]string
	truncated := false
	for rows.Next() {
		if len(resultRows) >= limit {
			truncated = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return QueryResult{}, fmt.Errorf("scan row: %w", err)
		}
		line := make([]string, len(cols))
		for i, v := range raw {
			line[i] = formatCell(v)
		}
		resultRows = append(resultRows, line)
	}
	if err := rows.Err(); err != nil {
		return QueryResult{}, err
	}
	return QueryResult{
		Columns:   cols,
		Rows:      resultRows,
		Truncated: truncated,
	}, nil
}

func formatCell(v any) string {
	switch val := v.(type) {
	case nil:
		return "—"
	case duckdb.Decimal:
		if val.Value == nil {
			return "—"
		}
		return decimal.NewFromBigInt(val.Value, -int32(val.Scale)).String()
	case time.Time:
		if val.Hour() == 0 && val.Minute() == 0 && val.Second() == 0 && val.Nanosecond() == 0 {
			return val.Format("2006-01-02")
		}
		return val.Format("2006-01-02 15:04")
	case []byte:
		return string(val)
	default:
		return fmt.Sprint(val)
	}
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func validateReadOnlySQL(query string) (string, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return "", ErrReadOnlyQuery
	}
	q = strings.TrimRight(q, "; \t\r\n")
	if q == "" || strings.Contains(q, ";") {
		return "", ErrReadOnlyQuery
	}

	// Strip leading -- line comments to inspect the first keyword.
	inspect := q
	for {
		inspect = strings.TrimSpace(inspect)
		if strings.HasPrefix(inspect, "--") {
			if idx := strings.IndexByte(inspect, '\n'); idx >= 0 {
				inspect = inspect[idx+1:]
				continue
			}
			return "", ErrReadOnlyQuery
		}
		break
	}

	fields := strings.Fields(inspect)
	if len(fields) == 0 {
		return "", ErrReadOnlyQuery
	}
	switch strings.ToUpper(fields[0]) {
	case "SELECT", "WITH", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "SUMMARIZE", "FROM":
		return q, nil
	default:
		return "", ErrReadOnlyQuery
	}
}
