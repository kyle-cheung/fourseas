package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/shopspring/decimal"

	"github.com/kyle-cheung/fourseas/providence/internal/app"
	"github.com/kyle-cheung/fourseas/providence/internal/model"
)

func TestExploreSpendingAndDuckDBTablesFlow(t *testing.T) {
	start := time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	fake := &fakeService{
		data: app.AccountData{
			Accounts: []model.AccountView{
				{Account: model.Account{AccountID: "acc-1", Nickname: "amex-blue", Currency: "USD"}},
			},
		},
		spendingData: app.SpendingData{
			AccountID:        "acc-1",
			AccountLabel:     "amex-blue",
			Currency:         "USD",
			Period:           app.PeriodLastStatement,
			StatementMatched: true,
			StartDate:        &start,
			EndDate:          &end,
			HasPrior:         true,
			PriorLabel:       "prior stmt",
			PriorTotalNet:    decimal.RequireFromString("831.58"),
			TotalNet:         decimal.RequireFromString("1291.57"),
			TxCount:          2,
			Categories: []app.CategorySpend{
				{
					Category:    "FOOD_AND_DRINK",
					NetAmount:   decimal.RequireFromString("1291.57"),
					PriorAmount: decimal.RequireFromString("412.30"),
					HasPrior:    true,
					Count:       2,
					Transactions: []model.TransactionView{
						{Transaction: model.Transaction{Date: end, MerchantName: "Whole Foods", Amount: decimal.RequireFromString("71.28"), Currency: "USD", Category: "FOOD_AND_DRINK"}},
						{Transaction: model.Transaction{Date: start, MerchantName: "Hinata", Amount: decimal.RequireFromString("492.00"), Currency: "USD", Category: "FOOD_AND_DRINK"}},
					},
				},
			},
		},
		tablesData: []app.TableInfo{
			{Name: "v_transactions", Type: "VIEW", Rows: 56},
			{Name: "accounts", Type: "TABLE", Rows: 4},
		},
		tableRowsData: app.QueryResult{
			Columns: []string{"date", "description", "amount"},
			Rows:    [][]string{{"2026-12-09", "Whole Foods", "71.28"}},
		},
		sqlData: app.QueryResult{
			Columns: []string{"total"},
			Rows:    [][]string{{"3098.84"}},
		},
	}

	m := ready(t, fake)

	// Move cursor to Explore (4th item on main menu) and press Enter.
	for range choiceExplore {
		press(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	cmd := press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(operationResult(t, cmd))

	if m.screen != spendingScreen {
		t.Fatalf("screen = %v, want spendingScreen", m.screen)
	}
	view := content(m)
	if !strings.Contains(view, "Food & Drink") || !strings.Contains(view, "1,291.57 USD") || !strings.Contains(view, "412.30") {
		t.Fatalf("spending view missing category, total, or prior:\n%s", view)
	}
	// Toggle prior column off and back on with 'c'.
	press(t, m, tea.KeyPressMsg{Text: "c"})
	if strings.Contains(content(m), "412.30") {
		t.Fatalf("expected 'c' to hide prior column:\n%s", content(m))
	}
	press(t, m, tea.KeyPressMsg{Text: "c"})
	if !strings.Contains(content(m), "412.30") {
		t.Fatalf("expected second 'c' to restore prior column:\n%s", content(m))
	}

	// Drill into category transactions.
	press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.screen != spendingDetailScreen {
		t.Fatalf("screen = %v, want spendingDetailScreen", m.screen)
	}
	if !strings.Contains(content(m), "Whole Foods") {
		t.Fatalf("detail view missing merchant:\n%s", content(m))
	}
	press(t, m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.screen != spendingScreen {
		t.Fatalf("esc from detail went to %v, want spendingScreen", m.screen)
	}

	// Press 'p' to switch to Month view, then '[' to step to previous month.
	decMonth := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	fake.spendingData.Period = app.PeriodMonth
	fake.spendingData.Month = decMonth
	fake.spendingData.HasPrevMonth = true
	cmd = press(t, m, tea.KeyPressMsg{Text: "p"})
	m.Update(operationResult(t, cmd))
	if last := fake.spendingCalls[len(fake.spendingCalls)-1]; last.Period != app.PeriodMonth {
		t.Fatalf("period after p = %v, want PeriodMonth", last.Period)
	}
	if !strings.Contains(content(m), "Month · Dec 2026") {
		t.Fatalf("month view missing Month · Dec 2026:\n%s", content(m))
	}

	cmd = press(t, m, tea.KeyPressMsg{Text: "["})
	m.Update(operationResult(t, cmd))
	if last := fake.spendingCalls[len(fake.spendingCalls)-1]; !last.Month.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("month after [ = %v, want 2026-11-01", last.Month)
	}

	// Switch to DuckDB tables via Tab.
	cmd = press(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(operationResult(t, cmd))
	if m.screen != tablesScreen {
		t.Fatalf("screen = %v, want tablesScreen", m.screen)
	}
	if !strings.Contains(content(m), "v_transactions") {
		t.Fatalf("tables view missing v_transactions:\n%s", content(m))
	}

	// Open v_transactions rows.
	cmd = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(operationResult(t, cmd))
	if m.screen != tableRowsScreen {
		t.Fatalf("screen = %v, want tableRowsScreen", m.screen)
	}
	if !strings.Contains(content(m), "Whole Foods") {
		t.Fatalf("table rows view missing row data:\n%s", content(m))
	}

	// Open SQL prompt with '/', test error stays on prompt, then succeed.
	press(t, m, tea.KeyPressMsg{Text: "/"})
	if m.screen != sqlPromptScreen {
		t.Fatalf("screen = %v, want sqlPromptScreen", m.screen)
	}
	fake.sqlErr = app.ErrReadOnlyQuery
	cmd = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(operationResult(t, cmd))
	if m.screen != sqlPromptScreen || m.prompt.err == nil {
		t.Fatalf("expected failed SQL to stay on sqlPromptScreen with error, got screen=%v err=%v", m.screen, m.prompt.err)
	}

	fake.sqlErr = nil
	cmd = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(operationResult(t, cmd))
	if m.screen != tableRowsScreen {
		t.Fatalf("screen = %v, want tableRowsScreen after SQL success", m.screen)
	}
	if !strings.Contains(content(m), "3098.84") {
		t.Fatalf("SQL result view missing value:\n%s", content(m))
	}
}
