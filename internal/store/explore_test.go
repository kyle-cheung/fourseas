package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestExploreTablesAndRows(t *testing.T) {
	ctx := context.Background()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	tables, err := s.Tables(ctx)
	if err != nil {
		t.Fatalf("Tables: %v", err)
	}
	if len(tables) == 0 {
		t.Fatal("expected tables and views in main schema")
	}

	foundView := false
	for _, tbl := range tables {
		if tbl.Name == "v_transactions" && tbl.Type == "VIEW" {
			foundView = true
		}
	}
	if !foundView {
		t.Fatalf("v_transactions view not found in %+v", tables)
	}

	res, err := s.TableRows(ctx, "schema_version", 10)
	if err != nil {
		t.Fatalf("TableRows: %v", err)
	}
	if len(res.Columns) != 1 || len(res.Rows) != 1 {
		t.Fatalf("unexpected schema_version result: %+v", res)
	}

	if _, err := s.TableRows(ctx, "does_not_exist", 10); err == nil {
		t.Fatal("expected error for unknown table")
	}
}

func TestQueryReadOnlyValidationAndExecution(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "explore.duckdb")
	rw, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := rw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	ro, err := OpenReadOnly(dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close()

	res, err := ro.QueryReadOnly(ctx, "SELECT 1 AS a, 'hello' AS b;", 10)
	if err != nil {
		t.Fatalf("QueryReadOnly SELECT: %v", err)
	}
	if len(res.Columns) != 2 || len(res.Rows) != 1 || res.Rows[0][0] != "1" || res.Rows[0][1] != "hello" {
		t.Fatalf("unexpected result: %+v", res)
	}

	rejected := []string{
		"",
		"   ",
		"DROP TABLE transactions",
		"DELETE FROM transactions",
		"INSERT INTO schema_version VALUES (99)",
		"UPDATE accounts SET nickname = 'x'",
		"SELECT 1; DROP TABLE accounts",
		"COPY transactions TO '/tmp/out.csv'",
	}
	for _, q := range rejected {
		if _, err := ro.QueryReadOnly(ctx, q, 10); !errors.Is(err, ErrReadOnlyQuery) {
			t.Errorf("QueryReadOnly(%q) error = %v, want ErrReadOnlyQuery", q, err)
		}
	}
}
