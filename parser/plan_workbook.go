package parser

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/shakinm/xlsReader/xls"
	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/charmap"
	"zakupki-parser/database"
)

func planWorkbook(name string, body []byte) (sheets [][][]string, err error) {
	switch strings.ToLower(path.Ext(name)) {
	case ".csv":
		body = bytes.TrimPrefix(body, []byte{0xef, 0xbb, 0xbf})
		if !utf8.Valid(body) {
			body, err = charmap.Windows1251.NewDecoder().Bytes(body)
			if err != nil {
				return nil, err
			}
		}
		for _, separator := range []rune{';', ',', '\t'} {
			reader := csv.NewReader(bytes.NewReader(body))
			reader.Comma, reader.FieldsPerRecord = separator, -1
			rows, e := reader.ReadAll()
			if e == nil && findPlanHeader(rows).title >= 0 {
				return [][][]string{rows}, nil
			}
		}
		return nil, errors.New("не распознаны колонки CSV")
	case ".xlsx":
		book, e := excelize.OpenReader(bytes.NewReader(body), excelize.Options{UnzipSizeLimit: 96 << 20, UnzipXMLSizeLimit: 12 << 20})
		if e != nil {
			return nil, e
		}
		defer book.Close()
		for _, sheet := range book.GetSheetList() {
			rows, e := book.GetRows(sheet)
			if e != nil {
				return nil, e
			}
			sheets = append(sheets, rows)
		}
	case ".xls":
		// The legacy reader may panic for damaged or sparse BIFF records.
		defer func() {
			if recover() != nil {
				sheets, err = nil, errors.New("не удалось прочитать повреждённый XLS")
			}
		}()
		book, e := xls.OpenReader(bytes.NewReader(body))
		if e != nil {
			return nil, e
		}
		for _, sheet := range book.GetSheets() {
			rows := make([][]string, sheet.GetNumberRows())
			for i := range rows {
				row, e := sheet.GetRow(i)
				if e != nil {
					return nil, e
				}
				cells := row.GetCols()
				values := make([]string, len(cells))
				for j, cell := range cells {
					values[j] = cell.GetString()
				}
				rows[i] = values
			}
			sheets = append(sheets, rows)
		}
	default:
		return nil, unsupportedPlanFile
	}
	return sheets, nil
}

type planColumns struct {
	row, title, number, amount, period int
}

func findPlanHeader(rows [][]string) planColumns {
	for i, row := range rows[:min(40, len(rows))] {
		h := planColumns{i, -1, -1, -1, -1}
		for j, cell := range row {
			label := strings.ToLower(strings.Join(strings.Fields(cell), " "))
			switch {
			case strings.Contains(label, "предмет договора"), strings.Contains(label, "предмета договора"), strings.Contains(label, "предмет закупки"), strings.Contains(label, "наименование закупки"), strings.Contains(label, "объект закупки"):
				h.title = j
			case label == "№", label == "№ п/п", strings.Contains(label, "номер позиции"), strings.Contains(label, "порядковый номер"):
				h.number = j
			case strings.Contains(label, "начальная"), strings.Contains(label, "финансового обеспечения"):
				h.amount = j
			case strings.Contains(label, "размещения извещения"), strings.Contains(label, "размещения информации о закупке"), strings.Contains(label, "планируемый срок"):
				h.period = j
			}
		}
		if h.title >= 0 && (h.number >= 0 || h.amount >= 0 || h.period >= 0) {
			return h
		}
	}
	return planColumns{title: -1}
}

func positionsFromTable(rows [][]string, card planCard, fileURL string) []database.PlanPosition {
	h := findPlanHeader(rows)
	if h.title < 0 {
		return nil
	}
	var items []database.PlanPosition
	for _, row := range rows[h.row+1:] {
		value := func(i int) string {
			if i < 0 || i >= len(row) {
				return ""
			}
			return strings.TrimSpace(row[i])
		}
		title := value(h.title)
		number := strings.TrimPrefix(value(h.number), "№")
		if title == "" || (number == "" && value(h.amount) == "" && value(h.period) == "") {
			continue
		}
		sum := sha256.Sum256([]byte(fileURL + "\x00" + strings.ToLower(title)))
		items = append(items, database.PlanPosition{Key: fmt.Sprintf("file-%x", sum[:16]), Number: strings.TrimSpace(number),
			Law: "223", PlanKey: card.key, Title: title, Amount: value(h.amount), Period: value(h.period), Updated: card.updated, URL: fileURL})
	}
	return items
}
