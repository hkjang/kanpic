package importexport

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"kanpic/internal/formula"
	"kanpic/internal/workbook"
	"kanpic/pkg/cellrange"
)

// exportScope 는 파일에 무엇을 담을지다. 고른 시트와, 필터가 걸러 낸 행.
//
// 시트나 행을 빼면 그것을 가리키던 수식이 엑셀에서 #REF! 가 되거나 다른 합을
// 낸다. 그래서 빠진 것에 기대는 수식은 지금 보이는 값으로 담는다. 빠진 것이
// 없으면 아무것도 바꾸지 않는다.
type exportScope struct {
	sheets []workbook.Sheet
	// excluded 는 워크북에는 있지만 고르지 않은 시트다.
	excluded map[string]bool
	hidden   map[string]hiddenRows
	cells    map[string][]workbook.Cell
	// brokenSheets 와 brokenNames 는 파일에서 온전하지 않은 시트와, 그 시트에
	// 기대는 이름(이름 범위, 표, 이름 있는 수식)이다.
	brokenSheets []string
	brokenNames  []string
}

func (s *Service) exportScope(ctx context.Context, wb workbook.Workbook, sheetIDs []string, filteredOnly bool, actorID string) (*exportScope, error) {
	scope := &exportScope{sheets: wb.Sheets, excluded: map[string]bool{}, hidden: map[string]hiddenRows{}, cells: map[string][]workbook.Cell{}}
	if len(sheetIDs) > 0 {
		wanted := make(map[string]bool, len(sheetIDs))
		for _, id := range sheetIDs {
			if _, err := selectSheet(wb, id); id == "" || err != nil {
				return nil, fmt.Errorf("sheet %q: %w", id, workbook.ErrNotFound)
			}
			wanted[id] = true
		}
		scope.sheets = make([]workbook.Sheet, 0, len(wanted))
		for _, sheet := range wb.Sheets {
			if wanted[sheet.ID] {
				scope.sheets = append(scope.sheets, sheet)
				continue
			}
			scope.excluded[sheet.ID] = true
			scope.brokenSheets = append(scope.brokenSheets, sheet.Name)
		}
	}
	if filteredOnly {
		scope.sheets = append([]workbook.Sheet(nil), scope.sheets...)
		for index, sheet := range scope.sheets {
			hidden, cells, err := s.filteredRows(ctx, sheet.ID, actorID)
			if err != nil {
				return nil, err
			}
			if len(hidden) == 0 {
				continue
			}
			scope.sheets[index].Layout = hidden.layout(sheet.Layout)
			scope.hidden[sheet.ID] = hidden
			scope.brokenSheets = append(scope.brokenSheets, sheet.Name)
			if scope.cells[sheet.ID], err = hidden.compact(cells); err != nil {
				return nil, err
			}
		}
	}
	if len(scope.brokenSheets) == 0 {
		return scope, nil
	}
	return scope, s.collectBrokenNames(ctx, wb.ID, scope)
}

// filteredRows 는 그 사람이 켜 둔 필터가 거른 행이다. 필터는 사람마다 따로
// 가지므로 남의 필터가 내 파일을 줄이지 않는다.
func (s *Service) filteredRows(ctx context.Context, sheetID, actorID string) (hiddenRows, []workbook.Cell, error) {
	views, err := s.repository.ListFilterViews(ctx, sheetID, actorID)
	if err != nil {
		return nil, nil, err
	}
	for _, view := range views {
		if !view.Active {
			continue
		}
		cells, err := s.repository.ReadAllCells(ctx, sheetID)
		if err != nil {
			return nil, nil, err
		}
		result, err := workbook.EvaluateFilter(view, cells)
		if err != nil {
			return nil, nil, err
		}
		hidden := hiddenRows(result.HiddenRows)
		sort.Ints(hidden)
		return hidden, cells, nil
	}
	return nil, nil, nil
}

func (s *Service) collectBrokenNames(ctx context.Context, workbookID string, scope *exportScope) error {
	broken := func(sheetID string) bool { return scope.excluded[sheetID] || len(scope.hidden[sheetID]) > 0 }
	tables, err := s.repository.ListSheetTables(ctx, workbookID)
	if err != nil {
		return err
	}
	for _, item := range tables {
		if broken(item.SheetID) {
			scope.brokenNames = append(scope.brokenNames, item.Name)
		}
	}
	named, err := s.repository.ListNamedRanges(ctx, workbookID)
	if err != nil {
		return err
	}
	for _, item := range named {
		if broken(item.SheetID) {
			scope.brokenNames = append(scope.brokenNames, item.Name)
		}
	}
	functions, err := s.repository.ListNamedFunctions(ctx, workbookID)
	if err != nil {
		return err
	}
	// 이름 있는 수식은 서로를 부를 수 있으므로 더 늘지 않을 때까지 본다.
	found := make(map[string]bool, len(functions))
	for grown := true; grown; {
		grown = false
		for _, item := range functions {
			if !found[item.ID] && scope.refersToBroken(item.Body) {
				found[item.ID], grown = true, true
				scope.brokenNames = append(scope.brokenNames, item.Name)
			}
		}
	}
	return nil
}

func (e *exportScope) readCells(ctx context.Context, repository workbook.Repository, sheetID string) ([]workbook.Cell, error) {
	if cells, ready := e.cells[sheetID]; ready {
		return cells, nil
	}
	cells, err := repository.ReadAllCells(ctx, sheetID)
	if err != nil || len(e.brokenSheets) == 0 {
		return cells, err
	}
	// 값으로 바꾼 배열 수식은 더 펼쳐지지 않는다. 펼쳐 둔 칸도 값으로 담는다.
	valued := make(map[string]bool)
	for index := range cells {
		if cells[index].Formula != "" && e.refersToBroken(cells[index].Formula) {
			valued[cellrange.Address(cells[index].Row, cells[index].Column)] = true
			cells[index] = asValue(cells[index])
		}
	}
	for index := range cells {
		if source := cells[index].SpillSource; source != "" && valued[strings.ReplaceAll(source, "$", "")] {
			cells[index].SpillSource = ""
		}
	}
	return cells, nil
}

// refersToBroken 은 수식이 파일에 온전히 담기지 않는 것을 가리키는지 본다.
// INDIRECT 는 무엇을 가리킬지 미리 알 수 없으므로 가리키는 것으로 센다.
func (e *exportScope) refersToBroken(text string) bool {
	if text == "" || len(e.brokenSheets) == 0 {
		return false
	}
	if formula.ReferencesName(text, "INDIRECT") {
		return true
	}
	if strings.Contains(text, "!") {
		for _, name := range e.brokenSheets {
			if formula.RenameSheetReferences(text, name, name+"_") != text {
				return true
			}
		}
	}
	for _, name := range e.brokenNames {
		if formula.ReferencesName(text, name) {
			return true
		}
	}
	return false
}

// conditional 과 validation 은 규칙을 파일의 자리로 옮긴다. 옮길 수 없는
// 규칙은 빼놓는다. 엉뚱한 칸을 칠하는 규칙은 없느니만 못하다.
func (e *exportScope) conditional(sheet workbook.Sheet, rule workbook.ConditionalFormat) (workbook.ConditionalFormat, bool) {
	var ok bool
	rule.Range, rule.Formula, ok = e.placeRule(sheet, rule.Range, rule.Formula)
	return rule, ok
}

func (e *exportScope) validation(sheet workbook.Sheet, rule workbook.DataValidation) (workbook.DataValidation, bool) {
	var ok bool
	if rule.Range, rule.Formula, ok = e.placeRule(sheet, rule.Range, rule.Formula); !ok {
		return rule, false
	}
	if rule.RuleType == "list_range" && (len(e.hidden[sheet.ID]) > 0 || e.refersToBroken(rule.SourceRange)) {
		// 목록이 있던 자리가 파일에 없다. 지금 고를 수 있는 값을 그대로 적는다.
		rule.RuleType, rule.Options = "list", rule.SourceOptions
	}
	return rule, true
}

func (e *exportScope) placeRule(sheet workbook.Sheet, area, text string) (string, string, bool) {
	hidden := e.hidden[sheet.ID]
	if len(hidden) > 0 {
		selected, err := cellrange.Parse(area)
		if err != nil {
			return "", "", false
		}
		placed, ok := hidden.area(area)
		if !ok {
			return "", "", false
		}
		if text, ok = hidden.formula(text, selected.Start.Row, sheet.Name); !ok {
			return "", "", false
		}
		area = placed
	}
	return area, text, !e.refersToBroken(text)
}

func asValue(cell workbook.Cell) workbook.Cell {
	cell.Formula, cell.SpillSource = "", ""
	// 스파크라인처럼 글자나 숫자가 아닌 결과는 수식 없이는 뜻이 없다.
	if raw := strings.TrimSpace(string(cell.Value)); strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[") {
		cell.Value = nil
	}
	return cell
}

// hiddenRows 는 오름차순으로 늘어놓은 빠진 행이다. 남은 행이 파일에서 몇 번째
// 줄이 되는지는 그 앞에 빠진 행의 수로 정해진다.
type hiddenRows []int

func (h hiddenRows) before(row int) int { return sort.SearchInts(h, row) }

func (h hiddenRows) row(row int) (int, bool) {
	index := h.before(row)
	return row - index, index == len(h) || h[index] != row
}

func (h hiddenRows) span(start, end int) (int, int, bool) {
	first, last := start-h.before(start), end-h.before(end+1)
	return first, last, first <= last
}

func (h hiddenRows) area(area string) (string, bool) {
	if len(h) == 0 {
		return area, true
	}
	selected, err := cellrange.Parse(area)
	if err != nil {
		return "", false
	}
	first, last, ok := h.span(selected.Start.Row, selected.End.Row)
	if !ok {
		return "", false
	}
	start, end := cellrange.Address(first, selected.Start.Column), cellrange.Address(last, selected.End.Column)
	if start == end {
		return start, true
	}
	return start + ":" + end, true
}

// formula 는 규칙의 수식을 옮긴다. 규칙의 수식은 범위의 첫 칸을 기준으로
// 적혀 있으므로, 첫 줄이 빠졌으면 처음 남은 줄 기준으로 먼저 고쳐 적는다.
func (h hiddenRows) formula(text string, firstRow int, sheetName string) (string, bool) {
	if text == "" {
		return "", true
	}
	visible := firstRow
	for index := h.before(firstRow); index < len(h) && h[index] == visible; index++ {
		visible++
	}
	text = formula.ShiftReferences(text, visible-firstRow, 0)
	for end := len(h) - 1; end >= 0; {
		start := end
		for start > 0 && h[start-1] == h[start]-1 {
			start--
		}
		text = formula.TransformStructuralReferences(text, formula.StructuralChange{
			Axis: "row", Action: "delete", Index: h[start], Count: end - start + 1, CurrentSheet: sheetName, TargetSheet: sheetName,
		})
		end = start - 1
	}
	return text, !strings.Contains(text, "#REF!")
}

func (h hiddenRows) layout(layout workbook.SheetLayout) workbook.SheetLayout {
	heights := make([]workbook.DimensionSize, 0, len(layout.RowHeights))
	for _, item := range layout.RowHeights {
		if row, visible := h.row(item.Index); visible {
			item.Index = row
			heights = append(heights, item)
		}
	}
	spans := make([]workbook.DimensionRange, 0, len(layout.HiddenRows))
	for _, item := range layout.HiddenRows {
		if first, last, ok := h.span(item.Start, item.End); ok {
			item.Start, item.End = first, last
			spans = append(spans, item)
		}
	}
	groups := make([]workbook.DimensionGroup, 0, len(layout.RowGroups))
	for _, item := range layout.RowGroups {
		if first, last, ok := h.span(item.Start, item.End); ok {
			item.Start, item.End = first, last
			groups = append(groups, item)
		}
	}
	layout.RowHeights, layout.HiddenRows, layout.RowGroups = heights, spans, groups
	layout.FrozenRows -= h.before(layout.FrozenRows + 1)
	if layout.PrintArea != "" {
		layout.PrintArea, _ = h.area(layout.PrintArea)
	}
	return layout
}

// compact 는 빠진 행을 덜어 내고 남은 행을 위로 붙인다. 수식은 모두 값이
// 된다. 병합의 첫 줄이 빠지면 값을 병합 안에서 처음 남은 줄로 옮긴다.
func (h hiddenRows) compact(cells []workbook.Cell) ([]workbook.Cell, error) {
	result := make([]workbook.Cell, 0, len(cells))
	moved := make(map[string]bool)
	place := func(cell workbook.Cell, row int, merge workbook.MergeMetadata, merged bool) error {
		if merged {
			first, last, _ := h.span(merge.StartRow, merge.EndRow)
			merge.StartRow, merge.EndRow = first, last
			style, err := workbook.StyleWithMerge(cell.Style, merge, first != last || merge.StartColumn != merge.EndColumn)
			if err != nil {
				return err
			}
			cell.Style = style
		}
		cell = asValue(cell)
		cell.Row = row
		result = append(result, cell)
		return nil
	}
	for _, cell := range cells {
		merge, merged, err := workbook.CellMerge(cell)
		if err != nil {
			return nil, err
		}
		if _, visible := h.row(cell.Row); visible || !merged || cell.Row != merge.StartRow || cell.Column != merge.StartColumn {
			continue
		}
		first, _, ok := h.span(merge.StartRow, merge.EndRow)
		if !ok {
			continue
		}
		moved[coordinateKey(first, cell.Column)] = true
		if err := place(cell, first, merge, true); err != nil {
			return nil, err
		}
	}
	for _, cell := range cells {
		row, visible := h.row(cell.Row)
		if !visible || moved[coordinateKey(row, cell.Column)] {
			continue
		}
		merge, merged, err := workbook.CellMerge(cell)
		if err != nil {
			return nil, err
		}
		if err := place(cell, row, merge, merged); err != nil {
			return nil, err
		}
	}
	return result, nil
}

var errOneSheetFormat = errors.New("csv and tsv hold a single sheet: choose one sheet")
