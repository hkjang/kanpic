package importexport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"kanpic/internal/workbook"
	"kanpic/pkg/cellrange"
)

type scopeFixture struct {
	repository *workbook.MemoryRepository
	service    *Service
	book       workbook.Workbook
	sales      string
	summary    string
}

// 매출 시트: 머리글 + 다섯 줄, 서울만 남기는 alice 의 필터(4, 6행이 빠진다).
// 요약 시트: 매출을 가리키는 수식과 제 시트만 보는 수식.
func newScopeFixture(t *testing.T) scopeFixture {
	t.Helper()
	ctx := context.Background()
	repository := workbook.NewMemoryRepository()
	raw := func(value any) json.RawMessage { data, _ := json.Marshal(value); return data }
	merge := func(startRow, endRow int) json.RawMessage {
		style, err := workbook.StyleWithMerge(nil, workbook.MergeMetadata{StartRow: startRow, StartColumn: 4, EndRow: endRow, EndColumn: 4}, true)
		if err != nil {
			t.Fatal(err)
		}
		return style
	}
	sales := []workbook.CellInput{
		{Row: 1, Column: 1, Value: raw("지역")}, {Row: 1, Column: 2, Value: raw("금액")}, {Row: 1, Column: 3, Value: raw("두배")}, {Row: 1, Column: 4, Value: raw("담당")},
		{Row: 4, Column: 4, Value: raw("민지"), Style: merge(4, 5)}, {Row: 5, Column: 4, Style: merge(4, 5)},
	}
	for index, region := range []string{"서울", "서울", "부산", "서울", "대구"} {
		row := index + 2
		sales = append(sales,
			workbook.CellInput{Row: row, Column: 1, Value: raw(region)},
			workbook.CellInput{Row: row, Column: 2, Value: raw(row * 10)},
			workbook.CellInput{Row: row, Column: 3, Value: raw(row * 20), Formula: "=" + cellrange.Address(row, 2) + "*2"})
	}
	book, err := repository.ImportWorkbook(ctx, workbook.ImportWorkbookInput{ActorID: "alice", OwnerID: "alice", Title: "보고", IdempotencyKey: "scope", Sheets: []workbook.ImportSheet{
		{Name: "매출", Cells: sales},
		{Name: "요약", Cells: []workbook.CellInput{
			{Row: 1, Column: 1, Value: raw(200), Formula: "=SUM(매출!B2:B6)"},
			{Row: 2, Column: 1, Value: raw(3)},
			{Row: 3, Column: 1, Value: raw(6), Formula: "=A2*2"},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	fixture := scopeFixture{repository: repository, service: New(repository), book: book, sales: book.Sheets[0].ID, summary: book.Sheets[1].ID}
	if _, err := repository.CreateFilterView(ctx, fixture.sales, "alice", workbook.CreateFilterViewInput{IdempotencyKey: "f", Name: "서울", Range: "A1:D6", HeaderRows: 1, Active: true,
		Criteria: []workbook.FilterCriterion{{Column: 1, Operator: "values", Values: []json.RawMessage{raw("서울")}}}}); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func (f scopeFixture) open(t *testing.T, request ExportRequest) (*excelize.File, ExportedFile) {
	t.Helper()
	request.WorkbookID, request.Format = f.book.ID, "xlsx"
	exported, err := f.service.Export(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	file, err := excelize.OpenReader(bytes.NewReader(exported.Data))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file, exported
}

func expectCell(t *testing.T, file *excelize.File, sheet, cell, value, formula string) {
	t.Helper()
	gotValue, _ := file.GetCellValue(sheet, cell)
	gotFormula, _ := file.GetCellFormula(sheet, cell)
	gotFormula = strings.TrimPrefix(gotFormula, "=")
	if gotFormula != formula || (formula == "" && gotValue != value) {
		t.Errorf("%s!%s = %q (formula %q), want %q (formula %q)", sheet, cell, gotValue, gotFormula, value, formula)
	}
}

func TestExportHoldsOnlyTheChosenSheet(t *testing.T) {
	t.Parallel()
	fixture := newScopeFixture(t)
	file, exported := fixture.open(t, ExportRequest{SheetIDs: []string{fixture.summary}})
	if names := file.GetSheetList(); len(names) != 1 || names[0] != "요약" {
		t.Fatalf("sheets = %v", names)
	}
	if exported.Name != "보고-요약.xlsx" {
		t.Errorf("name = %q", exported.Name)
	}
	// 빠진 시트를 가리키는 수식은 값으로, 제 시트만 보는 수식은 수식으로.
	expectCell(t, file, "요약", "A1", "200", "")
	expectCell(t, file, "요약", "A3", "", "A2*2")
}

func TestExportWithoutAChoiceKeepsEverything(t *testing.T) {
	t.Parallel()
	fixture := newScopeFixture(t)
	file, exported := fixture.open(t, ExportRequest{ActorID: "alice"})
	if len(file.GetSheetList()) != 2 || exported.Name != "보고.xlsx" {
		t.Fatalf("sheets = %v, name = %q", file.GetSheetList(), exported.Name)
	}
	expectCell(t, file, "매출", "A4", "부산", "")
	expectCell(t, file, "매출", "C4", "", "B4*2")
	expectCell(t, file, "요약", "A1", "", "SUM(매출!B2:B6)")
}

func TestExportDropsTheRowsMyFilterHides(t *testing.T) {
	t.Parallel()
	fixture := newScopeFixture(t)
	file, _ := fixture.open(t, ExportRequest{FilteredOnly: true, ActorID: "alice"})
	for cell, value := range map[string]string{"A1": "지역", "B2": "20", "B3": "30", "A4": "서울", "B4": "50", "C4": "100", "A5": ""} {
		expectCell(t, file, "매출", cell, value, "")
	}
	// 병합의 첫 줄(4행)이 빠져도 병합이 보여 주던 값은 남은 줄에 남는다.
	expectCell(t, file, "매출", "D4", "민지", "")
	if merges, _ := file.GetMergeCells("매출"); len(merges) != 0 {
		t.Errorf("merges = %v", merges)
	}
	// 걸러진 시트를 더하던 수식은 엑셀에서 다른 합이 되지 않게 값으로 담는다.
	expectCell(t, file, "요약", "A1", "200", "")
	expectCell(t, file, "요약", "A3", "", "A2*2")

	other, _ := fixture.open(t, ExportRequest{FilteredOnly: true, ActorID: "bob"})
	expectCell(t, other, "매출", "A4", "부산", "")
}

func TestFilteredExportMovesRulesRangesAndCharts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := newScopeFixture(t)
	repository := fixture.repository
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := repository.CreateNamedRange(ctx, fixture.book.ID, "alice", workbook.CreateNamedRangeInput{IdempotencyKey: "n", Name: "금액들", SheetID: fixture.sales, Range: "B2:B6"})
	must(err)
	_, err = repository.CreateConditionalFormat(ctx, fixture.sales, "alice", workbook.CreateConditionalFormatInput{IdempotencyKey: "c", Name: "큰 값", Range: "B4:B6", RuleType: "custom_formula", Formula: "=$B4>$B$1", Style: json.RawMessage(`{"bold":true}`)})
	must(err)
	_, err = repository.CreateDataValidation(ctx, fixture.sales, "alice", workbook.CreateDataValidationInput{IdempotencyKey: "v", Range: "A2:A6", RuleType: "list", Options: []workbook.ValidationOption{{Value: json.RawMessage(`"서울"`)}, {Value: json.RawMessage(`"부산"`)}, {Value: json.RawMessage(`"대구"`)}}})
	must(err)
	_, err = repository.CreateChart(ctx, fixture.book.ID, "alice", workbook.CreateChartInput{IdempotencyKey: "h", SheetID: fixture.summary, SourceSheetID: fixture.sales, Type: "bar", SourceRange: "A1:B6"})
	must(err)

	file, exported := fixture.open(t, ExportRequest{FilteredOnly: true, ActorID: "alice"})
	names := file.GetDefinedName()
	if len(names) != 1 || !strings.HasSuffix(names[0].RefersTo, "$B$2:$B$4") {
		t.Errorf("defined names = %#v", names)
	}
	formats, _ := file.GetConditionalFormats("매출")
	if rules := formats["B4"]; len(rules) != 1 || rules[0].Criteria != "$B4>$B$1" {
		t.Errorf("conditional formats = %#v", formats)
	}
	rules, _ := file.GetDataValidations("매출")
	if len(rules) != 1 || rules[0].Sqref != "A2:A4" {
		t.Errorf("validations = %#v", rules)
	}
	if exported.SkippedCharts != 0 {
		t.Errorf("skipped charts = %d", exported.SkippedCharts)
	}
	// 자료가 있는 시트를 고르지 않으면 그 차트는 그릴 수 없다. 조용히 빼지 않는다.
	if _, alone := fixture.open(t, ExportRequest{SheetIDs: []string{fixture.summary}}); alone.SkippedCharts != 1 {
		t.Errorf("skipped charts without the source sheet = %d", alone.SkippedCharts)
	}
}

func TestFilteredCSVAndBadChoices(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := newScopeFixture(t)
	exported, err := fixture.service.Export(ctx, ExportRequest{WorkbookID: fixture.book.ID, SheetIDs: []string{fixture.sales}, Format: "csv", FilteredOnly: true, ActorID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if text := string(exported.Data); strings.Contains(text, "부산") || strings.Contains(text, "대구") || strings.Count(text, "\n") != 4 {
		t.Errorf("csv = %q", text)
	}
	if _, err := fixture.service.Export(ctx, ExportRequest{WorkbookID: fixture.book.ID, SheetIDs: []string{fixture.sales, fixture.summary}, Format: "csv"}); err == nil {
		t.Error("a csv of two sheets was accepted")
	}
	if _, err := fixture.service.Export(ctx, ExportRequest{WorkbookID: fixture.book.ID, SheetIDs: []string{"other-book-sheet"}, Format: "xlsx"}); !errors.Is(err, workbook.ErrNotFound) {
		t.Errorf("unknown sheet error = %v", err)
	}
}

func TestHiddenRowsMoveSpansAndFormulas(t *testing.T) {
	t.Parallel()
	hidden := hiddenRows{3, 4, 7}
	for _, item := range []struct {
		start, end, first, last int
		ok                      bool
	}{{1, 2, 1, 2, true}, {3, 4, 3, 2, false}, {3, 5, 3, 3, true}, {2, 8, 2, 5, true}, {7, 9, 5, 6, true}} {
		first, last, ok := hidden.span(item.start, item.end)
		if ok != item.ok || (ok && (first != item.first || last != item.last)) {
			t.Errorf("span(%d,%d) = %d,%d,%v", item.start, item.end, first, last, ok)
		}
	}
	// 범위의 첫 줄(3행)이 빠지면 처음 남은 5행이 새 3행이 된다.
	if text, ok := hidden.formula("=$B3>$B$1", 3, "시트"); !ok || text != "=$B3>$B$1" {
		t.Errorf("formula = %q, %v", text, ok)
	}
	if text, ok := hidden.formula("=B8>1", 8, "시트"); !ok || text != "=B5>1" {
		t.Errorf("formula below = %q, %v", text, ok)
	}
	if _, ok := hidden.formula("=B2>$B$4", 2, "시트"); ok {
		t.Error("a rule comparing with a dropped row was kept")
	}
	layout := hidden.layout(workbook.SheetLayout{FrozenRows: 3, PrintArea: "A1:C8", RowHeights: []workbook.DimensionSize{{Index: 4, Size: 40}, {Index: 5, Size: 50}}, HiddenRows: []workbook.DimensionRange{{Start: 4, End: 6}}})
	if layout.FrozenRows != 2 || layout.PrintArea != "A1:C5" || len(layout.RowHeights) != 1 || layout.RowHeights[0].Index != 3 || layout.HiddenRows[0] != (workbook.DimensionRange{Start: 3, End: 4}) {
		t.Errorf("layout = %#v", layout)
	}
}
