package exporters

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

type sheetWorkbook struct {
	ActiveSheet string         `json:"activeSheet"`
	Active      string         `json:"active"`
	Title       string         `json:"title"`
	Sheets      []sheetData    `json:"sheets"`
	Styles      map[string]any `json:"styles"`
}

type sheetData struct {
	Name         string                     `json:"name"`
	Title        string                     `json:"title"`
	Rows         [][]sheetCell              `json:"rows"`
	Cells        map[string]sheetCell       `json:"cells"`
	Columns      []sheetColumn              `json:"columns"`
	ColumnWidths []float64                  `json:"columnWidths"`
	ColWidths    map[string]float64         `json:"colWidths"`
	Styles       map[string]json.RawMessage `json:"styles"`
	Header       bool                       `json:"header"`
	HeaderRows   int                        `json:"headerRows"`
	Freeze       string                     `json:"freeze"`
	Hidden       bool                       `json:"hidden"`
}

type sheetColumn struct {
	Name   string  `json:"name"`
	Width  float64 `json:"width"`
	Hidden bool    `json:"hidden"`
}

type sheetCell struct {
	Value     any             `json:"value"`
	Formula   string          `json:"formula"`
	Type      string          `json:"type"`
	Style     json.RawMessage `json:"style"`
	StyleName string          `json:"styleName"`
	Format    string          `json:"format"`
}

func (cell *sheetCell) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*cell = sheetCell{}
		return nil
	}
	if data[0] == '{' {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(data, &object); err != nil {
			return err
		}
		if raw, ok := object["formula"]; ok {
			if err := json.Unmarshal(raw, &cell.Formula); err != nil {
				return fmt.Errorf("cell formula: %w", err)
			}
		}
		if raw, ok := object["value"]; ok {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&cell.Value); err != nil {
				return err
			}
		}
		if raw, ok := object["style"]; ok {
			cell.Style = append(cell.Style[:0], raw...)
		}
		if raw, ok := object["styleName"]; ok {
			_ = json.Unmarshal(raw, &cell.StyleName)
		}
		if raw, ok := object["format"]; ok {
			_ = json.Unmarshal(raw, &cell.Format)
		}
		if raw, ok := object["type"]; ok {
			_ = json.Unmarshal(raw, &cell.Type)
		}
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(&cell.Value)
}

func (data *sheetData) UnmarshalJSON(raw []byte) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err == nil {
		known := false
		for key := range object {
			switch key {
			case "name", "title", "rows", "cells", "columns", "columnWidths", "colWidths", "styles", "header", "headerRows", "freeze", "hidden":
				known = true
			}
		}
		if !known {
			// Sparse sheet representation: {"A1": 10, "B1": 20}.
			var cells map[string]sheetCell
			if err := json.Unmarshal(raw, &cells); err != nil {
				return err
			}
			*data = sheetData{Cells: cells}
			return nil
		}
	}
	type alias sheetData
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*data = sheetData(value)
	return nil
}

func (m *Manager) exportSheets(ctx context.Context, req ExportRequest, outputPath string) error {
	switch req.Format {
	case "xlsx":
		workbook, _, err := loadSheetWorkbook(filepath.Join(req.RootDir, "sheet", "sheet.json"))
		if err != nil {
			return err
		}
		file, err := buildExcelizeWorkbook(workbook)
		if err != nil {
			return err
		}
		defer file.Close()
		if err := file.SaveAs(outputPath); err != nil {
			return fmt.Errorf("export: save workbook: %w", err)
		}
		return nil
	case "csv":
		values, err := EvalWorkbook(filepath.Join(req.RootDir, "sheet", "sheet.json"))
		if err != nil {
			return err
		}
		workbook, _, err := loadSheetWorkbook(filepath.Join(req.RootDir, "sheet", "sheet.json"))
		if err != nil {
			return err
		}
		name := req.SheetName
		if name == "" {
			name = firstNonEmpty(workbook.ActiveSheet, workbook.Active)
		}
		if name == "" && len(workbook.Sheets) > 0 {
			name = workbook.Sheets[0].Name
		}
		rows, ok := values[name]
		if !ok {
			for candidate, candidateRows := range values {
				name, rows, ok = candidate, candidateRows, true
				break
			}
		}
		if !ok {
			return fmt.Errorf("export: workbook has no sheets")
		}
		var b bytes.Buffer
		writer := csv.NewWriter(&b)
		if err := writer.WriteAll(rows); err != nil {
			return err
		}
		writer.Flush()
		if err := writer.Error(); err != nil {
			return err
		}
		return writeAtomic(outputPath, b.Bytes(), 0o644)
	case "zip":
		return zipDirectory(ctx, req.RootDir, outputPath)
	default:
		return fmt.Errorf("export: sheets does not support format %q", req.Format)
	}
}

func loadSheetWorkbook(path string) (*sheetWorkbook, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("export: read sheet.json: %w", err)
	}
	var workbook sheetWorkbook
	if err := json.Unmarshal(data, &workbook); err == nil && len(workbook.Sheets) > 0 {
		normalizeWorkbook(&workbook)
		return &workbook, path, nil
	}
	var sheets []sheetData
	if err := json.Unmarshal(data, &sheets); err == nil && len(sheets) > 0 {
		workbook.Sheets = sheets
		normalizeWorkbook(&workbook)
		return &workbook, path, nil
	}
	var named map[string]json.RawMessage
	if err := json.Unmarshal(data, &named); err == nil {
		names := make([]string, 0, len(named))
		for name := range named {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			raw := named[name]
			if name == "sheets" || name == "activeSheet" || name == "active" || name == "styles" || name == "title" {
				continue
			}
			var sheet sheetData
			if json.Unmarshal(raw, &sheet) == nil {
				sheet.Name = firstNonEmpty(sheet.Name, sheet.Title, name)
				workbook.Sheets = append(workbook.Sheets, sheet)
			}
		}
	}
	if len(workbook.Sheets) == 0 {
		return nil, "", fmt.Errorf("export: sheet.json contains no sheets")
	}
	normalizeWorkbook(&workbook)
	return &workbook, path, nil
}

func normalizeWorkbook(workbook *sheetWorkbook) {
	used := map[string]bool{}
	for index := range workbook.Sheets {
		sheet := &workbook.Sheets[index]
		sheet.Name = sanitizeSheetName(firstNonEmpty(sheet.Name, sheet.Title, fmt.Sprintf("Sheet%d", index+1)), index+1, used)
		used[strings.ToLower(sheet.Name)] = true
	}
	if firstNonEmpty(workbook.ActiveSheet, workbook.Active) == "" {
		workbook.ActiveSheet = workbook.Sheets[0].Name
	} else if workbook.ActiveSheet == "" {
		workbook.ActiveSheet = workbook.Active
	}
}

func sanitizeSheetName(name string, index int, used map[string]bool) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fmt.Sprintf("Sheet%d", index)
	}
	name = strings.NewReplacer(":", "_", "\\", "_", "/", "_", "?", "_", "*", "_", "[", "_", "]", "_", "'", "_").Replace(name)
	runes := []rune(name)
	if len(runes) > 31 {
		runes = runes[:31]
	}
	if len(runes) == 0 || runes[0] == '\'' || runes[len(runes)-1] == '\'' {
		runes = []rune(fmt.Sprintf("Sheet%d", index))
	}
	name = string(runes)
	if used[strings.ToLower(name)] {
		name = fmt.Sprintf("%s_%d", name, index+1)
		if len(name) > 31 {
			name = name[:31]
		}
	}
	return name
}

// EvalWorkbook loads sheet.json into a real excelize workbook, evaluates every
// formula with CalcCellValue, and returns all computed sheets as strings.
func EvalWorkbook(sheetJSONPath string) (map[string][][]string, error) {
	workbook, _, err := loadSheetWorkbook(sheetJSONPath)
	if err != nil {
		return nil, err
	}
	file, err := buildExcelizeWorkbook(workbook)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	result := make(map[string][][]string, len(workbook.Sheets))
	for _, sheet := range workbook.Sheets {
		rows := materializeSheetRows(sheet)
		values := make([][]string, len(rows))
		for rowIndex, row := range rows {
			values[rowIndex] = make([]string, len(row))
			for columnIndex := range row {
				cellName, err := excelize.CoordinatesToCellName(columnIndex+1, rowIndex+1)
				if err != nil {
					return nil, err
				}
				value, err := file.CalcCellValue(sheet.Name, cellName)
				if err != nil {
					return nil, fmt.Errorf("evaluate %s!%s: %w", sheet.Name, cellName, err)
				}
				values[rowIndex][columnIndex] = value
			}
		}
		result[sheet.Name] = values
	}
	return result, nil
}

// ImportCSV converts CSV bytes into the canonical sheet.json representation.
func ImportCSV(csvBytes []byte, sheetName string) ([]byte, error) {
	reader := csv.NewReader(bytes.NewReader(csvBytes))
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("import CSV: %w", err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("import CSV: input is empty")
	}
	name := sanitizeSheetName(firstNonEmpty(sheetName, "Sheet1"), 1, map[string]bool{})
	rows := make([][]sheetCell, len(records))
	for rowIndex, record := range records {
		rows[rowIndex] = make([]sheetCell, len(record))
		for columnIndex, value := range record {
			rows[rowIndex][columnIndex] = sheetCell{Value: value}
		}
	}
	workbook := sheetWorkbook{ActiveSheet: name, Sheets: []sheetData{{Name: name, Rows: rows}}}
	return json.MarshalIndent(workbook, "", "  ")
}

func buildExcelizeWorkbook(workbook *sheetWorkbook) (*excelize.File, error) {
	file := excelize.NewFile()
	if err := file.SetSheetName("Sheet1", workbook.Sheets[0].Name); err != nil {
		return nil, err
	}
	for index := 1; index < len(workbook.Sheets); index++ {
		if _, err := file.NewSheet(workbook.Sheets[index].Name); err != nil {
			return nil, err
		}
	}

	for _, sheet := range workbook.Sheets {
		rows := materializeSheetRows(sheet)
		styleIDs := map[string]int{}
		for name, raw := range sheet.Styles {
			style, err := parseExcelStyle(raw)
			if err != nil {
				return nil, fmt.Errorf("sheet %s style %s: %w", sheet.Name, name, err)
			}
			id, err := file.NewStyle(style)
			if err != nil {
				return nil, err
			}
			styleIDs[strings.ToLower(name)] = id
		}
		for rowIndex, row := range rows {
			for columnIndex, cell := range row {
				coordinate, err := excelize.CoordinatesToCellName(columnIndex+1, rowIndex+1)
				if err != nil {
					return nil, err
				}
				formula := strings.TrimSpace(cell.Formula)
				if formula == "" && cell.Type == "formula" {
					formula = strings.TrimSpace(stringValue(cell.Value))
				}
				if formula == "" {
					if text, ok := cell.Value.(string); ok && strings.HasPrefix(strings.TrimSpace(text), "=") {
						formula = strings.TrimSpace(text)
					}
				}
				if formula != "" {
					if !strings.HasPrefix(formula, "=") {
						formula = "=" + formula
					}
					if err := file.SetCellFormula(sheet.Name, coordinate, formula); err != nil {
						return nil, fmt.Errorf("set formula %s!%s: %w", sheet.Name, coordinate, err)
					}
				} else if cell.Value != nil {
					if err := file.SetCellValue(sheet.Name, coordinate, excelCellValue(cell.Value)); err != nil {
						return nil, fmt.Errorf("set value %s!%s: %w", sheet.Name, coordinate, err)
					}
				}

				styleID := 0
				styleName := cell.StyleName
				if len(cell.Style) > 0 {
					style, err := parseExcelStyle(cell.Style)
					if err != nil {
						return nil, err
					}
					styleID, err = file.NewStyle(style)
					if err != nil {
						return nil, err
					}
				} else if styleName != "" {
					styleID = styleIDs[strings.ToLower(styleName)]
				}
				isHeader := (sheet.Header && rowIndex == 0) || (sheet.HeaderRows > 0 && rowIndex < sheet.HeaderRows) || strings.EqualFold(styleName, "header")
				if styleID == 0 && isHeader {
					headerStyle, err := headerExcelStyle()
					if err != nil {
						return nil, err
					}
					styleID, err = file.NewStyle(headerStyle)
					if err != nil {
						return nil, err
					}
				}
				if styleID != 0 {
					if err := file.SetCellStyle(sheet.Name, coordinate, coordinate, styleID); err != nil {
						return nil, err
					}
				}
				if cell.Format != "" {
					numberFormatID, err := file.NewStyle(&excelize.Style{NumFmt: 0, CustomNumFmt: &cell.Format})
					if err == nil {
						_ = file.SetCellStyle(sheet.Name, coordinate, coordinate, numberFormatID)
					}
				}
			}
		}
		applyColumnWidths(file, sheet)
		if sheet.Freeze != "" {
			_ = file.SetPanes(sheet.Name, &excelize.Panes{Freeze: true, XSplit: 0, YSplit: 1, TopLeftCell: sheet.Freeze, ActivePane: "bottomLeft"})
		}
		if sheet.Hidden {
			_ = file.SetSheetVisible(sheet.Name, false)
		}
	}

	activeIndex := 0
	for index, sheet := range workbook.Sheets {
		if sheet.Name == workbook.ActiveSheet {
			activeIndex = index
			break
		}
	}
	file.SetActiveSheet(activeIndex)
	calcMode := "auto"
	if err := file.SetCalcProps(&excelize.CalcPropsOptions{CalcMode: &calcMode}); err != nil {
		return nil, err
	}
	return file, nil
}

func materializeSheetRows(sheet sheetData) [][]sheetCell {
	if len(sheet.Rows) > 0 {
		return sheet.Rows
	}
	if len(sheet.Cells) == 0 {
		return nil
	}
	maxRow, maxColumn := 0, 0
	for coordinate := range sheet.Cells {
		column, row, err := excelize.CellNameToCoordinates(coordinate)
		if err != nil {
			continue
		}
		if row > maxRow {
			maxRow = row
		}
		if column > maxColumn {
			maxColumn = column
		}
	}
	rows := make([][]sheetCell, maxRow)
	for row := 0; row < maxRow; row++ {
		rows[row] = make([]sheetCell, maxColumn)
	}
	for coordinate, cell := range sheet.Cells {
		column, row, err := excelize.CellNameToCoordinates(coordinate)
		if err == nil && row > 0 && column > 0 {
			rows[row-1][column-1] = cell
		}
	}
	return rows
}

func parseExcelStyle(raw json.RawMessage) (*excelize.Style, error) {
	var style excelize.Style
	if err := json.Unmarshal(raw, &style); err != nil {
		return nil, err
	}
	// A compact {"bold":true,"color":"#fff","background":"#2563eb"}
	// representation is accepted alongside excelize's native style JSON.
	var compact map[string]any
	if json.Unmarshal(raw, &compact) == nil {
		if value, ok := compact["bold"].(bool); ok && value {
			color := ""
			if style.Font != nil {
				color = style.Font.Color
			}
			style.Font = &excelize.Font{Bold: value, Color: color}
		}
		if value, ok := compact["italic"].(bool); ok && value {
			if style.Font == nil {
				style.Font = &excelize.Font{}
			}
			style.Font.Italic = value
		}
		if value, ok := compact["color"].(string); ok {
			if style.Font == nil {
				style.Font = &excelize.Font{}
			}
			style.Font.Color = strings.TrimPrefix(value, "#")
		}
		if value, ok := compact["background"].(string); ok {
			style.Fill = excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{strings.TrimPrefix(value, "#")}}
		}
	}
	return &style, nil
}

func headerExcelStyle() (*excelize.Style, error) {
	return &excelize.Style{
		Font:      &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"2563EB"}},
		Alignment: &excelize.Alignment{Vertical: "center", Horizontal: "center"},
	}, nil
}

func applyColumnWidths(file *excelize.File, sheet sheetData) {
	for index, column := range sheet.Columns {
		if column.Width > 0 {
			_ = file.SetColWidth(sheet.Name, columnName(index+1), columnName(index+1), column.Width)
		}
		if column.Hidden {
			_ = file.SetColVisible(sheet.Name, columnName(index+1), false)
		}
	}
	for index, width := range sheet.ColumnWidths {
		if width > 0 {
			_ = file.SetColWidth(sheet.Name, columnName(index+1), columnName(index+1), width)
		}
	}
	for coordinate, width := range sheet.ColWidths {
		if width > 0 {
			_ = file.SetColWidth(sheet.Name, coordinate, coordinate, width)
		}
	}
}

func columnName(index int) string {
	name, _ := excelize.ColumnNumberToName(index)
	return name
}

func excelCellValue(value any) any {
	if number, ok := value.(json.Number); ok {
		if integer, err := number.Int64(); err == nil {
			return integer
		}
		if decimal, err := number.Float64(); err == nil {
			return decimal
		}
	}
	return value
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return fmt.Sprint(typed)
	}
}
