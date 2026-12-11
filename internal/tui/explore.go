package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/shopspring/decimal"

	"github.com/kyle-cheung/fourseas/providence/internal/app"
	accountformat "github.com/kyle-cheung/fourseas/providence/internal/format"
)

const (
	exploreRowLimit   = 200
	defaultPageRows   = 15
	maxCellChars      = 28
	spendingBarWidth  = 22
	barFilledGlyph    = "█"
	barEmptyGlyph     = "░"
	defaultSQLPreview = "SELECT category, COUNT(*) AS txns, ROUND(SUM(amount), 2) AS net FROM v_transactions WHERE pending = false AND category != 'LOAN_PAYMENTS' GROUP BY 1 ORDER BY 3 DESC"
)

type exploreState struct {
	accountIdx  int
	period      app.SpendingPeriod
	month       time.Time
	hidePrior   bool
	spending    app.SpendingData
	catCursor   int
	txScroll    int
	tables      []app.TableInfo
	tableCursor int
	resultTitle string
	lastSQL     string
	result      app.QueryResult
	rowOffset   int
	colOffset   int
	sqlReturnTo screen
}

func (m *Model) openExplore() tea.Cmd {
	m.explore.accountIdx = clampCursor(m.explore.accountIdx, m.exploreAccountCount())
	return m.startSpending()
}

// exploreAccountCount is the number of individual accounts plus "All accounts".
func (m *Model) exploreAccountCount() int {
	return len(m.accounts.rows) + 1
}

// exploreAccountID returns the account id for the current selector position,
// or "" for "All accounts".
func (m *Model) exploreAccountID() string {
	if m.explore.accountIdx >= 0 && m.explore.accountIdx < len(m.accounts.rows) {
		return m.accounts.rows[m.explore.accountIdx].AccountID
	}
	return ""
}

func (m *Model) startSpending() tea.Cmd {
	filter := app.SpendingFilter{
		AccountID: m.exploreAccountID(),
		Period:    m.explore.period,
		Month:     m.explore.month,
	}
	cmd := m.start(spendingOperation, func(ctx context.Context) (any, error) {
		return m.app.Spending(ctx, filter)
	})
	m.recovery.retry = func() tea.Cmd { return m.startSpending() }
	return cmd
}

func (m *Model) startTables() tea.Cmd {
	cmd := m.start(tablesOperation, func(ctx context.Context) (any, error) {
		return m.app.Tables(ctx)
	})
	m.recovery.retry = func() tea.Cmd { return m.startTables() }
	return cmd
}

func (m *Model) startTableRows(tableName string) tea.Cmd {
	m.explore.resultTitle = tableName
	cmd := m.start(tableRowsOperation, func(ctx context.Context) (any, error) {
		return m.app.TableRows(ctx, tableName, exploreRowLimit)
	})
	m.recovery.retry = func() tea.Cmd { return m.startTableRows(tableName) }
	return cmd
}

func (m *Model) startRunSQL(query string) tea.Cmd {
	m.explore.lastSQL = query
	m.explore.resultTitle = "SQL query"
	cmd := m.start(sqlOperation, func(ctx context.Context) (any, error) {
		return m.app.RunSQL(ctx, query, exploreRowLimit)
	})
	m.recovery.retry = func() tea.Cmd { return m.startRunSQL(query) }
	return cmd
}

func (m *Model) openSQLPrompt(returnTo screen) tea.Cmd {
	m.explore.sqlReturnTo = returnTo
	initial := m.explore.lastSQL
	if strings.TrimSpace(initial) == "" {
		initial = defaultSQLPreview
	}
	return m.openPrompt(sqlPromptScreen, "SELECT ... FROM v_transactions LIMIT 50", initial)
}

func (m *Model) submitSQL() tea.Cmd {
	query := strings.TrimSpace(m.prompt.input.Value())
	if query == "" {
		m.prompt.err = app.ErrReadOnlyQuery
		return nil
	}
	m.prompt.err = nil
	return m.startRunSQL(query)
}

func (m *Model) finishExplore(msg operationMsg) bool {
	switch msg.kind {
	case spendingOperation:
		data, _ := msg.value.(app.SpendingData)
		m.explore.spending = data
		if data.Period == app.PeriodMonth && !data.Month.IsZero() {
			m.explore.month = data.Month
		}
		m.explore.catCursor = clampCursor(m.explore.catCursor, len(data.Categories))
		m.explore.txScroll = 0
		m.screen = spendingScreen
		return true
	case tablesOperation:
		tables, _ := msg.value.([]app.TableInfo)
		m.explore.tables = tables
		m.explore.tableCursor = clampCursor(m.explore.tableCursor, len(tables))
		m.screen = tablesScreen
		return true
	case tableRowsOperation:
		res, _ := msg.value.(app.QueryResult)
		m.explore.result = res
		m.explore.rowOffset = 0
		m.explore.colOffset = 0
		m.screen = tableRowsScreen
		return true
	case sqlOperation:
		res, _ := msg.value.(app.QueryResult)
		m.prompt.input.Blur()
		m.prompt = promptState{}
		m.explore.result = res
		m.explore.rowOffset = 0
		m.explore.colOffset = 0
		m.screen = tableRowsScreen
		return true
	}
	return false
}

// exploreKey handles keys specific to the spending and DuckDB table screens.
// It returns (handled, cmd).
func (m *Model) exploreKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	switch m.screen {
	case spendingScreen:
		return true, m.spendingKey(msg)
	case spendingDetailScreen:
		return true, m.spendingDetailKey(msg)
	case tablesScreen:
		return true, m.tablesKey(msg)
	case tableRowsScreen:
		return true, m.tableRowsKey(msg)
	}
	return false, nil
}

func (m *Model) spendingKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.Code {
	case tea.KeyUp:
		m.explore.catCursor = clampCursor(m.explore.catCursor-1, len(m.explore.spending.Categories))
	case tea.KeyDown:
		m.explore.catCursor = clampCursor(m.explore.catCursor+1, len(m.explore.spending.Categories))
	case tea.KeyLeft:
		count := m.exploreAccountCount()
		m.explore.accountIdx = (m.explore.accountIdx - 1 + count) % count
		m.explore.catCursor = 0
		return m.startSpending()
	case tea.KeyRight:
		count := m.exploreAccountCount()
		m.explore.accountIdx = (m.explore.accountIdx + 1) % count
		m.explore.catCursor = 0
		return m.startSpending()
	case tea.KeyTab:
		return m.startTables()
	case tea.KeyEnter:
		if len(m.explore.spending.Categories) > 0 {
			m.explore.txScroll = 0
			m.screen = spendingDetailScreen
		}
	case tea.KeyEsc:
		m.screen = mainScreen
	default:
		switch msg.String() {
		case "k":
			m.explore.catCursor = clampCursor(m.explore.catCursor-1, len(m.explore.spending.Categories))
		case "j":
			m.explore.catCursor = clampCursor(m.explore.catCursor+1, len(m.explore.spending.Categories))
		case "h":
			count := m.exploreAccountCount()
			m.explore.accountIdx = (m.explore.accountIdx - 1 + count) % count
			m.explore.catCursor = 0
			return m.startSpending()
		case "l":
			count := m.exploreAccountCount()
			m.explore.accountIdx = (m.explore.accountIdx + 1) % count
			m.explore.catCursor = 0
			return m.startSpending()
		case "p":
			m.explore.period = nextPeriod(m.explore.period)
			if m.explore.period == app.PeriodMonth {
				m.explore.month = time.Time{}
			}
			m.explore.catCursor = 0
			return m.startSpending()
		case "[", "<":
			return m.stepSpendingMonth(-1)
		case "]", ">":
			return m.stepSpendingMonth(1)
		case "c":
			m.explore.hidePrior = !m.explore.hidePrior
		case "q":
			return tea.Quit
		}
	}
	return nil
}

func (m *Model) spendingDetailKey(msg tea.KeyPressMsg) tea.Cmd {
	maxScroll := m.maxSpendingDetailScroll()
	page := m.tablePageSize()
	switch msg.Code {
	case tea.KeyUp:
		m.explore.txScroll = clampScroll(m.explore.txScroll-1, maxScroll)
	case tea.KeyDown:
		m.explore.txScroll = clampScroll(m.explore.txScroll+1, maxScroll)
	case tea.KeyPgUp:
		m.explore.txScroll = clampScroll(m.explore.txScroll-page, maxScroll)
	case tea.KeyPgDown:
		m.explore.txScroll = clampScroll(m.explore.txScroll+page, maxScroll)
	case tea.KeyEsc:
		m.screen = spendingScreen
	default:
		switch msg.String() {
		case "k":
			m.explore.txScroll = clampScroll(m.explore.txScroll-1, maxScroll)
		case "j":
			m.explore.txScroll = clampScroll(m.explore.txScroll+1, maxScroll)
		case "q":
			return tea.Quit
		}
	}
	return nil
}

func (m *Model) tablesKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.Code {
	case tea.KeyUp:
		m.explore.tableCursor = clampCursor(m.explore.tableCursor-1, len(m.explore.tables))
	case tea.KeyDown:
		m.explore.tableCursor = clampCursor(m.explore.tableCursor+1, len(m.explore.tables))
	case tea.KeyTab:
		return m.startSpending()
	case tea.KeyEnter:
		if m.explore.tableCursor < len(m.explore.tables) {
			return m.startTableRows(m.explore.tables[m.explore.tableCursor].Name)
		}
	case tea.KeyEsc:
		m.screen = mainScreen
	default:
		switch msg.String() {
		case "k":
			m.explore.tableCursor = clampCursor(m.explore.tableCursor-1, len(m.explore.tables))
		case "j":
			m.explore.tableCursor = clampCursor(m.explore.tableCursor+1, len(m.explore.tables))
		case "/", "s":
			return m.openSQLPrompt(tablesScreen)
		case "q":
			return tea.Quit
		}
	}
	return nil
}

func (m *Model) tableRowsKey(msg tea.KeyPressMsg) tea.Cmd {
	page := m.tablePageSize()
	maxRow := max(len(m.explore.result.Rows)-page, 0)
	maxCol := max(len(m.explore.result.Columns)-1, 0)
	switch msg.Code {
	case tea.KeyUp:
		m.explore.rowOffset = clampScroll(m.explore.rowOffset-1, maxRow)
	case tea.KeyDown:
		m.explore.rowOffset = clampScroll(m.explore.rowOffset+1, maxRow)
	case tea.KeyPgUp:
		m.explore.rowOffset = clampScroll(m.explore.rowOffset-page, maxRow)
	case tea.KeyPgDown:
		m.explore.rowOffset = clampScroll(m.explore.rowOffset+page, maxRow)
	case tea.KeyLeft:
		m.explore.colOffset = clampScroll(m.explore.colOffset-1, maxCol)
	case tea.KeyRight:
		m.explore.colOffset = clampScroll(m.explore.colOffset+1, maxCol)
	case tea.KeyEsc:
		m.screen = tablesScreen
	default:
		switch msg.String() {
		case "k":
			m.explore.rowOffset = clampScroll(m.explore.rowOffset-1, maxRow)
		case "j":
			m.explore.rowOffset = clampScroll(m.explore.rowOffset+1, maxRow)
		case "h":
			m.explore.colOffset = clampScroll(m.explore.colOffset-1, maxCol)
		case "l":
			m.explore.colOffset = clampScroll(m.explore.colOffset+1, maxCol)
		case "/", "s":
			return m.openSQLPrompt(tableRowsScreen)
		case "q":
			return tea.Quit
		}
	}
	return nil
}

func (m *Model) stepSpendingMonth(delta int) tea.Cmd {
	if m.explore.period != app.PeriodMonth {
		m.explore.period = app.PeriodMonth
		m.explore.month = time.Time{}
		m.explore.catCursor = 0
		return m.startSpending()
	}
	if delta < 0 && !m.explore.spending.HasPrevMonth {
		return nil
	}
	if delta > 0 && !m.explore.spending.HasNextMonth {
		return nil
	}
	base := m.explore.month
	if base.IsZero() {
		base = m.explore.spending.Month
	}
	if base.IsZero() {
		return nil
	}
	m.explore.month = base.AddDate(0, delta, 0)
	m.explore.catCursor = 0
	return m.startSpending()
}

func nextPeriod(p app.SpendingPeriod) app.SpendingPeriod {
	switch p {
	case app.PeriodLastStatement:
		return app.PeriodMonth
	case app.PeriodMonth:
		return app.PeriodLast30Days
	case app.PeriodLast30Days:
		return app.PeriodLast90Days
	case app.PeriodLast90Days:
		return app.PeriodAllTime
	default:
		return app.PeriodLastStatement
	}
}

func periodLabel(data app.SpendingData) string {
	var base string
	switch data.Period {
	case app.PeriodLastStatement:
		if data.StatementMatched {
			base = "Last statement"
		} else {
			base = "Last 30 days"
		}
	case app.PeriodMonth:
		if !data.Month.IsZero() {
			nav := ""
			switch {
			case data.HasPrevMonth && data.HasNextMonth:
				nav = "  [prev/next]"
			case data.HasPrevMonth:
				nav = "  [prev]"
			case data.HasNextMonth:
				nav = "  [next]"
			}
			return "Month · " + data.Month.Format("Jan 2006") + nav
		}
		base = "Month"
	case app.PeriodLast30Days:
		base = "Last 30 days"
	case app.PeriodLast90Days:
		base = "Last 90 days"
	case app.PeriodAllTime:
		base = "All time"
	}
	if data.StartDate != nil && data.EndDate != nil {
		return fmt.Sprintf("%s (%s – %s)", base, data.StartDate.Format("Jan 2, 2006"), data.EndDate.Format("Jan 2, 2006"))
	}
	return base
}

func (m *Model) tablePageSize() int {
	if m.height > 14 {
		return m.height - 12
	}
	return defaultPageRows
}

func (m *Model) maxSpendingDetailScroll() int {
	if m.explore.catCursor >= len(m.explore.spending.Categories) {
		return 0
	}
	n := len(m.explore.spending.Categories[m.explore.catCursor].Transactions)
	return max(n-m.tablePageSize(), 0)
}

func clampScroll(offset, maxOffset int) int {
	if offset < 0 || maxOffset <= 0 {
		return 0
	}
	if offset > maxOffset {
		return maxOffset
	}
	return offset
}

// --- View builders ---

func (m *Model) exploreTabs(active string) string {
	spend := mutedStyle.Render("Spending")
	tables := mutedStyle.Render("DuckDB tables")
	if active == "spending" {
		spend = selectedStyle.Render("Spending")
	} else {
		tables = selectedStyle.Render("DuckDB tables")
	}
	return truncate(blankMark+spend+mutedStyle.Render("  ·  ")+tables, m.contentWidth())
}

func (m *Model) spendingLines() []string {
	data := m.explore.spending
	width := m.contentWidth()
	showPrior := data.HasPrior && !m.explore.hidePrior
	netVal := formatMoneyValue(data.TotalNet, data.Currency)
	if showPrior {
		priorSummary := fmt.Sprintf("vs %s %s", formatCompactAmount(data.PriorTotalNet), data.PriorLabel)
		netVal += "  " + mutedStyle.Render(priorSummary+"  ·  "+plural(data.TxCount, "transaction"))
	} else {
		netVal += "  " + mutedStyle.Render(plural(data.TxCount, "transaction"))
	}

	lines := []string{
		truncate(blankMark+brandStyle.Render(brandName)+" "+brandMarkStyle.Render(brandMark), width),
		"",
		m.exploreTabs("spending"),
		"",
		m.fieldRow("Account", displayText(data.AccountLabel)+"  "+mutedStyle.Render("("+data.Currency+")")),
		m.fieldRow("Period", periodLabel(data)),
		m.fieldRow("Net spend", netVal),
	}
	if data.Credits.IsNegative() {
		lines = append(lines, m.fieldRow("Refunds/credits", healthyStyle.Render(formatMoneyValue(data.Credits, data.Currency))))
	}
	lines = append(lines, "")

	if len(data.Categories) == 0 {
		lines = append(lines, truncate(blankMark+mutedStyle.Render("No posted spending transactions in this period."), width))
		return append(lines, m.footer(spendingFooterKeys(data))...)
	}

	maxAmt := decimal.Zero
	for _, cat := range data.Categories {
		if cat.NetAmount.GreaterThan(maxAmt) {
			maxAmt = cat.NetAmount
		}
	}

	labelW := 18
	amtStrings := make([]string, len(data.Categories))
	priorStrings := make([]string, len(data.Categories))
	cntStrings := make([]string, len(data.Categories))
	amtW, priorW, cntW := 0, lipgloss.Width(data.PriorLabel), 0
	for i, cat := range data.Categories {
		if w := len(formatCategoryName(cat.Category)); w > labelW && w <= 22 {
			labelW = w
		}
		amtStrings[i] = formatMoneyValue(cat.NetAmount, data.Currency)
		if w := lipgloss.Width(amtStrings[i]); w > amtW {
			amtW = w
		}
		if cat.HasPrior && !cat.PriorAmount.IsZero() {
			priorStrings[i] = formatCompactAmount(cat.PriorAmount)
		} else {
			priorStrings[i] = "—"
		}
		if w := lipgloss.Width(priorStrings[i]); w > priorW {
			priorW = w
		}
		cntStrings[i] = fmt.Sprintf("(%d)", cat.Count)
		if w := lipgloss.Width(cntStrings[i]); w > cntW {
			cntW = w
		}
	}

	rightWidth := amtW + 2 + 5 + 2 + cntW
	if showPrior {
		rightWidth += 2 + priorW
	}
	// Fit bar cleanly so the right-aligned columns stay crisp at any width.
	barW := width - rightPad - lipgloss.Width(blankMark) - labelW - 2 - minGap - rightWidth
	if barW > spendingBarWidth {
		barW = spendingBarWidth
	}
	if barW < 6 {
		barW = 6
	}

	if showPrior {
		headerRight := fmt.Sprintf("%*s  %*s  %5s  %*s",
			amtW, "Current",
			priorW, data.PriorLabel,
			"Share",
			cntW, "")
		lines = append(lines, columns(blankMark+mutedStyle.Render("Category"), mutedStyle.Render(headerRight), width))
	}

	for i, cat := range data.Categories {
		selected := i == m.explore.catCursor
		name := padRight(formatCategoryName(cat.Category), labelW)
		bar := renderBar(cat.NetAmount, maxAmt, barW, selected)
		pct := formatPct(cat.NetAmount, data.TotalNet)
		amtCol := fmt.Sprintf("%*s", amtW, amtStrings[i])
		cntCol := mutedStyle.Render(fmt.Sprintf("%*s", cntW, cntStrings[i]))
		var note string
		if showPrior {
			priorCol := mutedStyle.Render(fmt.Sprintf("%*s", priorW, priorStrings[i]))
			note = fmt.Sprintf("%s  %s  %5s  %s", amtCol, priorCol, pct, cntCol)
		} else {
			note = fmt.Sprintf("%s  %5s  %s", amtCol, pct, cntCol)
		}
		left := mark(selected) + choiceStyle(selected).Render(name) + "  " + bar
		lines = append(lines, columns(left, note, width))
	}

	return append(lines, m.footer(spendingFooterKeys(data))...)
}

func spendingFooterKeys(data app.SpendingData) string {
	switch {
	case data.Period == app.PeriodMonth:
		return "↑/↓ cat · enter txns · ←/→ acct · [/] month · p period · c prior · tab tables"
	case data.HasPrior:
		return "↑/↓ cat · enter txns · ←/→ acct · p period · c prior · tab tables · esc back"
	default:
		return "↑/↓ cat · enter txns · ←/→ acct · p period · tab tables · esc back"
	}
}

func (m *Model) spendingDetailLines() []string {
	data := m.explore.spending
	if m.explore.catCursor >= len(data.Categories) {
		return append(m.header("Spending"), m.footer("esc back · q quit")...)
	}
	cat := data.Categories[m.explore.catCursor]
	width := m.contentWidth()
	title := fmt.Sprintf("%s · %s", displayText(data.AccountLabel), formatCategoryName(cat.Category))
	lines := m.header(title)
	lines = append(lines,
		m.fieldRow("Period", periodLabel(data)),
		m.fieldRow("Category total", formatMoneyValue(cat.NetAmount, data.Currency)+"  "+mutedStyle.Render(plural(cat.Count, "transaction"))),
		"",
	)

	page := m.tablePageSize()
	start := clampScroll(m.explore.txScroll, max(len(cat.Transactions)-page, 0))
	end := min(start+page, len(cat.Transactions))
	slice := cat.Transactions[start:end]

	t := table.New().
		Headers("Date", "Merchant", "Amount").
		Wrap(false).
		BorderTop(false).
		BorderBottom(false).
		BorderLeft(false).
		BorderRight(false).
		BorderHeader(false).
		BorderColumn(false).
		BorderRow(false).
		StyleFunc(func(row, col int) lipgloss.Style {
			style := itemStyle
			if row == table.HeaderRow {
				style = headingStyle
			}
			if col < 2 {
				style = style.PaddingRight(2)
			}
			return style
		})

	for _, tx := range slice {
		merchant := tx.MerchantName
		if merchant == "" {
			merchant = tx.Name
		}
		merchant = truncateCell(displayText(merchant), 40)
		amt := tx.Amount
		cur := tx.Currency
		if data.AccountID == "" && tx.BaseAmount.Valid {
			amt = tx.BaseAmount.Decimal
			cur = data.Currency
		}
		t.Row(tx.Date.Format("2006-01-02"), merchant, formatMoneyValue(amt, cur))
	}

	for _, line := range strings.Split(t.Render(), "\n") {
		lines = append(lines, truncate(blankMark+line, width))
	}
	if len(cat.Transactions) > page {
		lines = append(lines, "", truncate(blankMark+mutedStyle.Render(
			fmt.Sprintf("Showing %d–%d of %d", start+1, end, len(cat.Transactions))), width))
	}

	return append(lines, m.footer("↑/↓ scroll · esc back · q quit")...)
}

func (m *Model) tablesLines() []string {
	width := m.contentWidth()
	lines := []string{
		truncate(blankMark+brandStyle.Render(brandName)+" "+brandMarkStyle.Render(brandMark), width),
		"",
		m.exploreTabs("tables"),
		"",
	}
	if len(m.explore.tables) == 0 {
		lines = append(lines, truncate(blankMark+mutedStyle.Render("No tables found in DuckDB."), width))
		return append(lines, m.footer("/ sql · tab spending · esc back · q quit")...)
	}
	for i, tbl := range m.explore.tables {
		note := mutedStyle.Render(fmt.Sprintf("%-5s  %s", tbl.Type, plural(int(tbl.Rows), "row")))
		lines = append(lines, m.menuRow(i == m.explore.tableCursor, tbl.Name, note))
	}
	return append(lines, m.footer("↑/↓ move · enter browse · / sql · tab spending · esc back · q quit")...)
}

func (m *Model) tableRowsLines() []string {
	res := m.explore.result
	width := m.contentWidth()
	title := "DuckDB · " + displayText(m.explore.resultTitle)
	lines := m.header(title)

	if len(res.Columns) == 0 {
		lines = append(lines, truncate(blankMark+mutedStyle.Render("Query returned no columns."), width))
		return append(lines, m.footer("/ sql · esc back · q quit")...)
	}

	page := m.tablePageSize()
	rowStart := clampScroll(m.explore.rowOffset, max(len(res.Rows)-page, 0))
	rowEnd := min(rowStart+page, len(res.Rows))

	colStart := clampScroll(m.explore.colOffset, max(len(res.Columns)-1, 0))
	visCols := visibleColumnSlice(res.Columns, res.Rows[rowStart:rowEnd], colStart, width-lipgloss.Width(blankMark)-rightPad)
	colEnd := colStart + len(visCols)

	truncNote := ""
	if res.Truncated {
		truncNote = " (capped at " + strconv.Itoa(exploreRowLimit) + ")"
	}
	summary := fmt.Sprintf("rows %d–%d of %d%s  ·  cols %d–%d of %d",
		min(rowStart+1, len(res.Rows)), rowEnd, len(res.Rows), truncNote,
		colStart+1, colEnd, len(res.Columns))
	if len(res.Rows) == 0 {
		summary = fmt.Sprintf("0 rows  ·  %d cols", len(res.Columns))
	}
	lines = append(lines, truncate(blankMark+mutedStyle.Render(summary), width), "")

	if len(res.Rows) == 0 {
		lines = append(lines, truncate(blankMark+mutedStyle.Render("No rows returned."), width))
		return append(lines, m.footer("/ sql · esc back · q quit")...)
	}

	t := table.New().
		Headers(visCols...).
		Wrap(false).
		BorderTop(false).
		BorderBottom(false).
		BorderLeft(false).
		BorderRight(false).
		BorderHeader(false).
		BorderColumn(false).
		BorderRow(false).
		StyleFunc(func(row, col int) lipgloss.Style {
			style := itemStyle
			if row == table.HeaderRow {
				style = headingStyle
			}
			if col < len(visCols)-1 {
				style = style.PaddingRight(2)
			}
			return style
		})

	for _, row := range res.Rows[rowStart:rowEnd] {
		cells := make([]string, len(visCols))
		for i := range visCols {
			cells[i] = truncateCell(displayText(row[colStart+i]), maxCellChars)
		}
		t.Row(cells...)
	}

	for _, line := range strings.Split(t.Render(), "\n") {
		lines = append(lines, truncate(blankMark+line, width))
	}

	return append(lines, m.footer("↑/↓ scroll rows · ←/→ scroll cols · / sql · esc back · q quit")...)
}

func visibleColumnSlice(cols []string, rows [][]string, start, maxWidth int) []string {
	if start >= len(cols) {
		return nil
	}
	if maxWidth < 20 {
		maxWidth = 20
	}
	var out []string
	used := 0
	for i := start; i < len(cols); i++ {
		colW := lipgloss.Width(cols[i])
		for _, r := range rows {
			if i < len(r) {
				if w := lipgloss.Width(truncateCell(displayText(r[i]), maxCellChars)); w > colW {
					colW = w
				}
			}
		}
		if colW > maxCellChars {
			colW = maxCellChars
		}
		gap := 0
		if len(out) > 0 {
			gap = 2
		}
		if len(out) > 0 && used+gap+colW > maxWidth {
			break
		}
		out = append(out, cols[i])
		used += gap + colW
	}
	return out
}

func renderBar(value, maxValue decimal.Decimal, width int, selected bool) string {
	filled := 0
	if maxValue.IsPositive() && value.IsPositive() {
		ratio, _ := value.Div(maxValue).Float64()
		filled = int(ratio*float64(width) + 0.5)
		if filled == 0 {
			filled = 1
		}
		if filled > width {
			filled = width
		}
	}
	fillStyle := healthyStyle
	if selected {
		fillStyle = selectedStyle
	}
	return fillStyle.Render(strings.Repeat(barFilledGlyph, filled)) +
		mutedStyle.Render(strings.Repeat(barEmptyGlyph, width-filled))
}

func formatCategoryName(raw string) string {
	if raw == "" {
		return "Uncategorized"
	}
	parts := strings.Split(strings.ToLower(raw), "_")
	for i, p := range parts {
		if len(p) == 0 {
			continue
		}
		if p == "and" && i > 0 {
			parts[i] = "&"
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

func formatMoneyValue(amount decimal.Decimal, currency string) string {
	return accountformat.Money(decimal.NullDecimal{Decimal: amount, Valid: true}, currency)
}

func formatCompactAmount(amount decimal.Decimal) string {
	return accountformat.Money(decimal.NullDecimal{Decimal: amount, Valid: true}, "")
}

func formatPct(part, total decimal.Decimal) string {
	if !total.IsPositive() {
		return "0.0%"
	}
	f, _ := part.Mul(decimal.NewFromInt(100)).Div(total).Float64()
	return fmt.Sprintf("%.1f%%", f)
}

func padRight(s string, width int) string {
	if w := lipgloss.Width(s); w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return truncateCell(s, width)
}

func truncateCell(s string, maxChars int) string {
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	if maxChars <= 1 {
		return "…"
	}
	return string(runes[:maxChars-1]) + "…"
}
