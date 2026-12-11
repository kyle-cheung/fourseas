package app

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/kyle-cheung/fourseas/providence/internal/model"
)

func TestBuildSpendingMatchesLastStatementAndExcludesPayments(t *testing.T) {
	day := func(s string) time.Time {
		tm, err := time.Parse("2006-01-02", s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	dec := decimal.RequireFromString

	acct := &model.AccountView{
		Account: model.Account{
			AccountID:      "acc-1",
			Nickname:       "amex-blue",
			Currency:       "USD",
			BalanceCurrent: decimal.NullDecimal{Decimal: dec("145.50"), Valid: true},
		},
		Liability: &model.CreditLiability{
			LastStatementBalance: decimal.NullDecimal{Decimal: dec("120.00"), Valid: true},
		},
	}

	txs := []model.TransactionView{
		// Pending after statement close (ignored)
		{Transaction: model.Transaction{Date: day("2026-12-10"), MerchantName: "Pending", Amount: dec("40.00"), Currency: "USD", Category: "FOOD_AND_DRINK", Pending: true}},
		// Posted after statement close: 25.50 = BalanceCurrent(145.50) - LastStatement(120.00)
		{Transaction: model.Transaction{Date: day("2026-12-10"), MerchantName: "Amazon", Amount: dec("25.50"), Currency: "USD", Category: "GENERAL_MERCHANDISE"}},
		// Statement period: Nov 9 – Dec 9 sums to 120.00
		{Transaction: model.Transaction{Date: day("2026-12-09"), MerchantName: "Whole Foods", Amount: dec("70.00"), Currency: "USD", Category: "FOOD_AND_DRINK"}},
		{Transaction: model.Transaction{Date: day("2026-11-25"), MerchantName: "Payment", Amount: dec("-80.00"), Currency: "USD", Category: "LOAN_PAYMENTS"}},
		{Transaction: model.Transaction{Date: day("2026-11-20"), MerchantName: "Vet", Amount: dec("60.00"), Currency: "USD", Category: "MEDICAL"}},
		{Transaction: model.Transaction{Date: day("2026-11-15"), MerchantName: "Refund", Amount: dec("-10.00"), Currency: "USD", Category: "FOOD_AND_DRINK"}},
		// Older statement (before Nov 9)
		{Transaction: model.Transaction{Date: day("2026-11-01"), MerchantName: "Old", Amount: dec("50.00"), Currency: "USD", Category: "TRAVEL"}},
	}

	got := buildSpending(SpendingFilter{AccountID: "acc-1", Period: PeriodLastStatement}, acct, txs, day("2026-12-11"))
	if !got.StatementMatched {
		t.Fatal("expected StatementMatched = true")
	}
	if !got.TotalNet.Equal(dec("120.00")) {
		t.Fatalf("TotalNet = %s, want 120.00", got.TotalNet)
	}
	if got.TxCount != 3 {
		t.Fatalf("TxCount = %d, want 3", got.TxCount)
	}
	if len(got.Categories) != 2 {
		t.Fatalf("Categories len = %d, want 2: %+v", len(got.Categories), got.Categories)
	}
	if got.Categories[0].Category != "FOOD_AND_DRINK" || !got.Categories[0].NetAmount.Equal(dec("60.00")) {
		t.Errorf("cat[0] = %+v, want FOOD_AND_DRINK 60.00", got.Categories[0])
	}
	if got.Categories[1].Category != "MEDICAL" || !got.Categories[1].NetAmount.Equal(dec("60.00")) {
		t.Errorf("cat[1] = %+v, want MEDICAL 60.00", got.Categories[1])
	}
	if !got.Credits.Equal(dec("-10.00")) {
		t.Errorf("Credits = %s, want -10.00", got.Credits)
	}
}

func TestBuildSpendingByMonth(t *testing.T) {
	day := func(s string) time.Time {
		tm, err := time.Parse("2006-01-02", s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	dec := decimal.RequireFromString

	acct := &model.AccountView{
		Account: model.Account{AccountID: "acc-1", Nickname: "amex-blue", Currency: "USD"},
	}
	txs := []model.TransactionView{
		{Transaction: model.Transaction{Date: day("2026-12-09"), MerchantName: "Whole Foods", Amount: dec("70.00"), Currency: "USD", Category: "FOOD_AND_DRINK"}},
		{Transaction: model.Transaction{Date: day("2026-11-20"), MerchantName: "Vet", Amount: dec("60.00"), Currency: "USD", Category: "MEDICAL"}},
		{Transaction: model.Transaction{Date: day("2026-11-01"), MerchantName: "Avis", Amount: dec("50.00"), Currency: "USD", Category: "TRAVEL"}},
		{Transaction: model.Transaction{Date: day("2026-10-15"), MerchantName: "Amazon", Amount: dec("25.00"), Currency: "USD", Category: "GENERAL_MERCHANDISE"}},
	}

	// Default month picks newest transaction month (Dec 2026).
	decData := buildSpending(SpendingFilter{AccountID: "acc-1", Period: PeriodMonth}, acct, txs, day("2026-12-11"))
	if decData.Month != day("2026-12-01") || !decData.HasPrevMonth || decData.HasNextMonth {
		t.Fatalf("decData month=%v prev=%v next=%v", decData.Month, decData.HasPrevMonth, decData.HasNextMonth)
	}
	if !decData.TotalNet.Equal(dec("70.00")) {
		t.Fatalf("decData TotalNet = %s, want 70.00", decData.TotalNet)
	}

	// Explicit Nov 2026 has both prev (Oct) and next (Dec), and Oct 2026 as prior period.
	novData := buildSpending(SpendingFilter{AccountID: "acc-1", Period: PeriodMonth, Month: day("2026-11-01")}, acct, txs, day("2026-12-11"))
	if novData.Month != day("2026-11-01") || !novData.HasPrevMonth || !novData.HasNextMonth {
		t.Fatalf("novData month=%v prev=%v next=%v", novData.Month, novData.HasPrevMonth, novData.HasNextMonth)
	}
	if !novData.TotalNet.Equal(dec("110.00")) || novData.TxCount != 2 {
		t.Fatalf("novData TotalNet=%s TxCount=%d, want 110.00 / 2", novData.TotalNet, novData.TxCount)
	}
	if !novData.HasPrior || novData.PriorLabel != "Oct 2026" || !novData.PriorTotalNet.Equal(dec("25.00")) {
		t.Fatalf("novData prior: has=%v label=%q total=%s, want true / Oct 2026 / 25.00",
			novData.HasPrior, novData.PriorLabel, novData.PriorTotalNet)
	}
}
