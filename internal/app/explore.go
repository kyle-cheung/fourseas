package app

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/kyle-cheung/fourseas/providence/internal/model"
	"github.com/kyle-cheung/fourseas/providence/internal/store"
)

// ErrReadOnlyQuery lets presentation code classify a rejected SQL query
// without importing internal/store.
var ErrReadOnlyQuery = store.ErrReadOnlyQuery

// SpendingPeriod selects the date window for the spending breakdown.
type SpendingPeriod uint8

const (
	PeriodLastStatement SpendingPeriod = iota
	PeriodMonth
	PeriodLast30Days
	PeriodLast90Days
	PeriodAllTime
)

// SpendingFilter specifies which account and time window to summarize.
type SpendingFilter struct {
	AccountID string
	Period    SpendingPeriod
	// Month selects the calendar month when Period is PeriodMonth.
	// A zero value defaults to the newest transaction's month (or now).
	Month time.Time
}

// CategorySpend is the aggregated net spend for one category alongside its
// matching transactions so the TUI can drill down without another DB read.
type CategorySpend struct {
	Category     string
	NetAmount    decimal.Decimal
	PriorAmount  decimal.Decimal
	HasPrior     bool
	Count        int
	Transactions []model.TransactionView
}

// SpendingData is the full spending summary for one account (or all accounts)
// over one period.
type SpendingData struct {
	AccountID        string
	AccountLabel     string
	Currency         string
	Period           SpendingPeriod
	Month            time.Time
	HasPrevMonth     bool
	HasNextMonth     bool
	StatementMatched bool
	StartDate        *time.Time
	EndDate          *time.Time
	HasPrior         bool
	PriorLabel       string
	PriorTotalNet    decimal.Decimal
	TotalNet         decimal.Decimal
	GrossSpend       decimal.Decimal
	Credits          decimal.Decimal
	TxCount          int
	Categories       []CategorySpend
}

// TableInfo describes one DuckDB table or view in the main schema.
type TableInfo struct {
	Name string
	Type string
	Rows int64
}

// QueryResult is the tabular output of browsing a table or running a read-only
// SQL query.
type QueryResult struct {
	Columns   []string
	Rows      [][]string
	Truncated bool
}

// Spending computes the category breakdown for one account (or all accounts
// when AccountID is empty) over the requested period.
func (a *App) Spending(ctx context.Context, filter SpendingFilter) (SpendingData, error) {
	db, err := store.Open(a.cfg.DBPath)
	if err != nil {
		return SpendingData{}, err
	}
	defer db.Close()

	views, err := db.AccountViews(ctx)
	if err != nil {
		return SpendingData{}, err
	}
	txs, err := db.TransactionsForAccount(ctx, filter.AccountID)
	if err != nil {
		return SpendingData{}, err
	}

	var acct *model.AccountView
	for i := range views {
		if views[i].AccountID == filter.AccountID {
			acct = &views[i]
			break
		}
	}

	return buildSpending(filter, acct, txs, time.Now()), nil
}

// Tables returns every table and view in the local DuckDB file with row counts.
func (a *App) Tables(ctx context.Context) ([]TableInfo, error) {
	db, err := store.Open(a.cfg.DBPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	infos, err := db.Tables(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TableInfo, len(infos))
	for i, info := range infos {
		out[i] = TableInfo{Name: info.Name, Type: info.Type, Rows: info.Rows}
	}
	return out, nil
}

// TableRows returns up to limit rows from a named DuckDB table or view.
func (a *App) TableRows(ctx context.Context, tableName string, limit int) (QueryResult, error) {
	db, err := store.Open(a.cfg.DBPath)
	if err != nil {
		return QueryResult{}, err
	}
	defer db.Close()

	res, err := db.TableRows(ctx, tableName, limit)
	if err != nil {
		return QueryResult{}, err
	}
	return QueryResult{Columns: res.Columns, Rows: res.Rows, Truncated: res.Truncated}, nil
}

// RunSQL executes a read-only SQL query against the local DuckDB file.
func (a *App) RunSQL(ctx context.Context, query string, limit int) (QueryResult, error) {
	db, err := store.OpenReadOnly(a.cfg.DBPath)
	if err != nil {
		return QueryResult{}, err
	}
	defer db.Close()

	res, err := db.QueryReadOnly(ctx, query, limit)
	if err != nil {
		return QueryResult{}, err
	}
	return QueryResult{Columns: res.Columns, Rows: res.Rows, Truncated: res.Truncated}, nil
}

func buildSpending(
	filter SpendingFilter,
	acct *model.AccountView,
	txs []model.TransactionView,
	now time.Time,
) SpendingData {
	accountID := filter.AccountID
	period := filter.Period
	data := SpendingData{
		AccountID:    accountID,
		AccountLabel: "All accounts",
		Currency:     "USD",
		Period:       period,
	}
	useBase := accountID == ""
	if acct != nil {
		data.AccountLabel = accountLabel(*acct)
		if acct.Currency != "" {
			data.Currency = acct.Currency
		}
	}

	// Keep posted non-payment transactions for clean spending analysis.
	var eligible []model.TransactionView
	for _, tx := range txs {
		if tx.Pending || strings.EqualFold(tx.Category, "LOAN_PAYMENTS") {
			continue
		}
		eligible = append(eligible, tx)
	}

	var startDate, endDate *time.Time
	switch period {
	case PeriodLastStatement:
		if acct != nil && acct.Liability != nil && acct.Liability.LastStatementBalance.Valid &&
			acct.Liability.LastStatementBalance.Decimal.GreaterThan(decimal.Zero) {
			if s, e, ok := findStatementWindow(eligible, acct.Liability.LastStatementBalance.Decimal, acct.BalanceCurrent); ok {
				startDate, endDate = &s, &e
				data.StatementMatched = true
			}
		}
		if !data.StatementMatched {
			s := dateOnly(now).AddDate(0, 0, -30)
			e := dateOnly(now)
			startDate, endDate = &s, &e
		}
	case PeriodMonth:
		selected := filter.Month
		if selected.IsZero() {
			if len(eligible) > 0 {
				selected = monthStart(eligible[0].Date)
			} else {
				selected = monthStart(now)
			}
		} else {
			selected = monthStart(selected)
		}
		s := selected
		e := selected.AddDate(0, 1, -1)
		startDate, endDate = &s, &e
		data.Month = selected
		if len(eligible) > 0 {
			newestMonth := monthStart(eligible[0].Date)
			oldestMonth := monthStart(eligible[len(eligible)-1].Date)
			data.HasPrevMonth = selected.After(oldestMonth)
			data.HasNextMonth = selected.Before(newestMonth)
		}
	case PeriodLast30Days:
		s := dateOnly(now).AddDate(0, 0, -30)
		e := dateOnly(now)
		startDate, endDate = &s, &e
	case PeriodLast90Days:
		s := dateOnly(now).AddDate(0, 0, -90)
		e := dateOnly(now)
		startDate, endDate = &s, &e
	case PeriodAllTime:
		if len(eligible) > 0 {
			newest := dateOnly(eligible[0].Date)
			oldest := dateOnly(eligible[len(eligible)-1].Date)
			startDate, endDate = &oldest, &newest
		}
	}
	data.StartDate = startDate
	data.EndDate = endDate

	var priorStart, priorEnd *time.Time
	if startDate != nil && endDate != nil {
		switch period {
		case PeriodMonth:
			ps := startDate.AddDate(0, -1, 0)
			pe := ps.AddDate(0, 1, -1)
			priorStart, priorEnd = &ps, &pe
			data.HasPrior = true
			data.PriorLabel = ps.Format("Jan 2006")
		case PeriodLastStatement:
			var ps, pe time.Time
			if data.StatementMatched {
				ps = startDate.AddDate(0, -1, 0)
				pe = startDate.AddDate(0, 0, -1)
				data.PriorLabel = "prior stmt"
			} else {
				pe = startDate.AddDate(0, 0, -1)
				ps = pe.AddDate(0, 0, -30)
				data.PriorLabel = "prior 30d"
			}
			priorStart, priorEnd = &ps, &pe
			data.HasPrior = true
		case PeriodLast30Days:
			pe := startDate.AddDate(0, 0, -1)
			ps := pe.AddDate(0, 0, -30)
			priorStart, priorEnd = &ps, &pe
			data.HasPrior = true
			data.PriorLabel = "prior 30d"
		case PeriodLast90Days:
			pe := startDate.AddDate(0, 0, -1)
			ps := pe.AddDate(0, 0, -90)
			priorStart, priorEnd = &ps, &pe
			data.HasPrior = true
			data.PriorLabel = "prior 90d"
		}
	}

	byCategory := map[string]*CategorySpend{}
	priorByCategory := map[string]decimal.Decimal{}
	for _, tx := range eligible {
		d := dateOnly(tx.Date)
		amt := tx.Amount
		if useBase && tx.BaseAmount.Valid {
			amt = tx.BaseAmount.Decimal
		}
		cat := tx.Category
		if cat == "" {
			cat = "UNCATEGORIZED"
		}

		if priorStart != nil && priorEnd != nil && !d.Before(*priorStart) && !d.After(*priorEnd) {
			priorByCategory[cat] = priorByCategory[cat].Add(amt)
			data.PriorTotalNet = data.PriorTotalNet.Add(amt)
		}

		if startDate != nil && d.Before(*startDate) {
			continue
		}
		if endDate != nil && d.After(*endDate) {
			continue
		}

		entry, ok := byCategory[cat]
		if !ok {
			entry = &CategorySpend{Category: cat}
			byCategory[cat] = entry
		}
		entry.NetAmount = entry.NetAmount.Add(amt)
		entry.Count++
		entry.Transactions = append(entry.Transactions, tx)

		data.TotalNet = data.TotalNet.Add(amt)
		if amt.IsPositive() {
			data.GrossSpend = data.GrossSpend.Add(amt)
		} else if amt.IsNegative() {
			data.Credits = data.Credits.Add(amt)
		}
		data.TxCount++
	}

	cats := make([]CategorySpend, 0, len(byCategory))
	for _, entry := range byCategory {
		if data.HasPrior {
			if prev, ok := priorByCategory[entry.Category]; ok {
				entry.PriorAmount = prev
				entry.HasPrior = true
			}
		}
		cats = append(cats, *entry)
	}
	sort.Slice(cats, func(i, j int) bool {
		if !cats[i].NetAmount.Equal(cats[j].NetAmount) {
			return cats[i].NetAmount.GreaterThan(cats[j].NetAmount)
		}
		return cats[i].Category < cats[j].Category
	})
	data.Categories = cats
	return data
}

type daySum struct {
	date time.Time
	sum  decimal.Decimal
}

// findStatementWindow locates the contiguous date range of posted non-payment
// transactions whose sum matches lastStatementBalance to the cent.
func findStatementWindow(txs []model.TransactionView, target decimal.Decimal, currentBalance decimal.NullDecimal) (time.Time, time.Time, bool) {
	if len(txs) == 0 {
		return time.Time{}, time.Time{}, false
	}

	// Group by date, newest first (txs is already ordered newest first).
	var days []daySum
	for _, tx := range txs {
		d := dateOnly(tx.Date)
		if len(days) == 0 || !days[len(days)-1].date.Equal(d) {
			days = append(days, daySum{date: d, sum: tx.Amount})
		} else {
			days[len(days)-1].sum = days[len(days)-1].sum.Add(tx.Amount)
		}
	}

	targetRounded := target.Round(2)

	// First try the exact closing index implied by currentBalance - target.
	if currentBalance.Valid {
		delta := currentBalance.Decimal.Sub(target).Round(2)
		if delta.IsZero() {
			if s, ok := matchBackward(days, 0, targetRounded); ok {
				return s, days[0].date, true
			}
		} else if delta.IsPositive() {
			postClose := decimal.Zero
			for i := 0; i < len(days)-1; i++ {
				postClose = postClose.Add(days[i].sum)
				if postClose.Round(2).Equal(delta) {
					if s, ok := matchBackward(days, i+1, targetRounded); ok {
						return s, days[i+1].date, true
					}
				}
			}
		}
	}

	// Fallback: try recent candidate closing dates (within 45 days of newest tx).
	cutoff := days[0].date.AddDate(0, 0, -45)
	for endIdx := 0; endIdx < len(days) && !days[endIdx].date.Before(cutoff); endIdx++ {
		if s, ok := matchBackward(days, endIdx, targetRounded); ok {
			spanDays := int(days[endIdx].date.Sub(s).Hours() / 24)
			if spanDays >= 18 && spanDays <= 40 {
				return s, days[endIdx].date, true
			}
		}
	}
	return time.Time{}, time.Time{}, false
}

func matchBackward(days []daySum, endIdx int, targetRounded decimal.Decimal) (time.Time, bool) {
	running := decimal.Zero
	for i := endIdx; i < len(days); i++ {
		running = running.Add(days[i].sum)
		if running.Round(2).Equal(targetRounded) {
			return days[i].date, true
		}
		if days[endIdx].date.Sub(days[i].date).Hours()/24 > 45 {
			break
		}
	}
	return time.Time{}, false
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func monthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func accountLabel(a model.AccountView) string {
	if a.Nickname != "" {
		return a.Nickname
	}
	if a.Name != "" {
		return a.Name
	}
	return a.AccountID
}
