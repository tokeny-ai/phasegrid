package timesheet

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// SanitizeSpreadsheetCell defends against OWASP CSV/Excel Formula Injection (DDE / formula execution)
// by prepending a single quote "'" whenever the first byte or first non-space byte is a formula trigger.
func SanitizeSpreadsheetCell(raw string) string {
	if raw == "" {
		return ""
	}
	if isFormulaTrigger(raw[0]) {
		return "'" + raw
	}
	trimmed := strings.TrimLeft(raw, " ")
	if len(trimmed) > 0 && isFormulaTrigger(trimmed[0]) {
		return "'" + raw
	}
	return raw
}

func isFormulaTrigger(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r', '\n', '|':
		return true
	default:
		return false
	}
}

// ExportResult holds the rendered binary payload and HTTP headers for a timesheet export.
type ExportResult struct {
	ContentType string
	Filename    string
	Data        []byte
}

// Export renders workspace timesheet entries (and planned-vs-actual summary for xlsx) in CSV or XLSX format
// using pure Go standard library without external dependencies.
func (s *Service) Export(ctx context.Context, rc reqctx.RequestContext, q SummaryQuery, format string) (*ExportResult, error) {
	wsRole, err := s.authorizeWorkspace(ctx, rc, q.WorkspaceID, "export:read")
	if err != nil {
		return nil, err
	}
	visiblePrjs, restricted, err := s.loadVisibleProjectIDs(ctx, rc, q.WorkspaceID, wsRole)
	if err != nil {
		return nil, err
	}
	fromStr, toStr, err := s.normalizeDateRange(q.From, q.To)
	if err != nil {
		return nil, err
	}
	fmtLower := strings.ToLower(strings.TrimSpace(format))
	if fmtLower == "" {
		fmtLower = "xlsx"
	}
	if fmtLower != "csv" && fmtLower != "xlsx" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_EXPORT_FORMAT", "导出格式须为 xlsx 或 csv")
	}

	prjFilter := strings.TrimSpace(q.ProjectID)
	if prjFilter != "" {
		if !rc.IsProjectAllowed(prjFilter) {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "目标项目不在 API 密钥允许范围内")
		}
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, q.WorkspaceID, prjFilter).Scan(&exists); err != nil {
			return nil, err
		}
		if exists == 0 {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或不属于当前工作空间")
		}
		if restricted {
			if _, ok := visiblePrjs[prjFilter]; !ok {
				return nil, errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或不属于当前工作空间")
			}
		}
	}

	entries, err := s.loadReportEntries(ctx, rc, q.WorkspaceID, wsRole, fromStr, toStr, prjFilter, visiblePrjs, restricted)
	if err != nil {
		return nil, err
	}

	if fmtLower == "csv" {
		data, err := renderCSV(entries)
		if err != nil {
			return nil, err
		}
		return &ExportResult{
			ContentType: "text/csv; charset=utf-8",
			Filename:    fmt.Sprintf("timesheet-%s_%s.csv", fromStr, toStr),
			Data:        data,
		}, nil
	}

	summary, err := s.GetSummary(ctx, rc, SummaryQuery{
		WorkspaceID: q.WorkspaceID,
		From:        fromStr,
		To:          toStr,
		ProjectID:   prjFilter,
		GroupBy:     "project",
	})
	if err != nil {
		return nil, err
	}
	data, err := renderXLSX(entries, summary)
	if err != nil {
		return nil, err
	}
	return &ExportResult{
		ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		Filename:    fmt.Sprintf("timesheet-%s_%s.xlsx", fromStr, toStr),
		Data:        data,
	}, nil
}

func renderCSV(entries []EntryDTO) ([]byte, error) {
	var buf bytes.Buffer
	// Write UTF-8 BOM so Microsoft Excel opens Chinese headers and notes without mojibake.
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(&buf)
	header := []string{"日期", "成员", "项目代号", "项目名称", "任务名称", "分类", "工时(小时)", "工时(分钟)", "状态", "备注"}
	if err := cw.Write(header); err != nil {
		return nil, err
	}
	for _, e := range entries {
		row := []string{
			SanitizeSpreadsheetCell(e.WorkDate),
			SanitizeSpreadsheetCell(e.UserName),
			SanitizeSpreadsheetCell(e.ProjectCode),
			SanitizeSpreadsheetCell(e.ProjectName),
			SanitizeSpreadsheetCell(e.TaskTitle),
			SanitizeSpreadsheetCell(CategoryLabelZH(e.Category)),
			strconv.FormatFloat(e.Hours, 'f', 2, 64),
			strconv.Itoa(e.Minutes),
			SanitizeSpreadsheetCell(StatusLabelZH(e.Status)),
			SanitizeSpreadsheetCell(e.Note),
		}
		if err := cw.Write(row); err != nil {
			return nil, err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type xlsxCell struct {
	text  string
	num   float64
	isNum bool
	style int // 0 = normal, 1 = header, 2 = numeric 2dp
}

func renderXLSX(entries []EntryDTO, summary *SummaryReportDTO) ([]byte, error) {
	detailRows := make([][]xlsxCell, 0, len(entries)+1)
	detailHeaders := []string{"日期", "成员", "项目代号", "项目名称", "任务名称", "分类", "工时(小时)", "工时(分钟)", "状态", "备注"}
	hRow := make([]xlsxCell, len(detailHeaders))
	for i, h := range detailHeaders {
		hRow[i] = xlsxCell{text: h, style: 1}
	}
	detailRows = append(detailRows, hRow)
	for _, e := range entries {
		detailRows = append(detailRows, []xlsxCell{
			{text: SanitizeSpreadsheetCell(e.WorkDate)},
			{text: SanitizeSpreadsheetCell(e.UserName)},
			{text: SanitizeSpreadsheetCell(e.ProjectCode)},
			{text: SanitizeSpreadsheetCell(e.ProjectName)},
			{text: SanitizeSpreadsheetCell(e.TaskTitle)},
			{text: SanitizeSpreadsheetCell(CategoryLabelZH(e.Category))},
			{num: e.Hours, isNum: true, style: 2},
			{num: float64(e.Minutes), isNum: true},
			{text: SanitizeSpreadsheetCell(StatusLabelZH(e.Status))},
			{text: SanitizeSpreadsheetCell(e.Note)},
		})
	}

	sumRows := make([][]xlsxCell, 0, len(summary.Rows)+2)
	sumHeaders := []string{"项目 / 分组", "代号", "计划工时(小时)", "实际工时(小时)", "偏差(小时)", "状态", "记录条数"}
	shRow := make([]xlsxCell, len(sumHeaders))
	for i, h := range sumHeaders {
		shRow[i] = xlsxCell{text: h, style: 1}
	}
	sumRows = append(sumRows, shRow)
	for _, r := range summary.Rows {
		stLabel := "正常"
		if r.Overrun {
			stLabel = "超支"
		}
		sumRows = append(sumRows, []xlsxCell{
			{text: SanitizeSpreadsheetCell(r.Label)},
			{text: SanitizeSpreadsheetCell(r.ProjectCode)},
			{num: r.PlannedHours, isNum: true, style: 2},
			{num: r.LoggedHours, isNum: true, style: 2},
			{num: r.VarianceHours, isNum: true, style: 2},
			{text: stLabel},
			{num: float64(r.EntryCount), isNum: true},
		})
	}
	totalStatus := "正常"
	if summary.Overrun {
		totalStatus = "超支"
	}
	sumRows = append(sumRows, []xlsxCell{
		{text: "合计", style: 1},
		{text: "", style: 1},
		{num: summary.PlannedHours, isNum: true, style: 2},
		{num: summary.LoggedHours, isNum: true, style: 2},
		{num: summary.VarianceHours, isNum: true, style: 2},
		{text: totalStatus, style: 1},
		{num: float64(len(entries)), isNum: true},
	})

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	files := []struct {
		name string
		body string
	}{
		{"[Content_Types].xml", xlsxContentTypesXML},
		{"_rels/.rels", xlsxRootRelsXML},
		{"xl/workbook.xml", xlsxWorkbookXML},
		{"xl/_rels/workbook.xml.rels", xlsxWorkbookRelsXML},
		{"xl/styles.xml", xlsxStylesXML},
		{"xl/worksheets/sheet1.xml", buildWorksheetXML(detailRows, []float64{12, 14, 12, 20, 28, 12, 12, 12, 10, 32})},
		{"xl/worksheets/sheet2.xml", buildWorksheetXML(sumRows, []float64{28, 14, 15, 15, 14, 10, 12})},
	}

	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildWorksheetXML(rows [][]xlsxCell, colWidths []float64) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	sb.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	if len(colWidths) > 0 {
		sb.WriteString(`<cols>`)
		for i, w := range colWidths {
			fmt.Fprintf(&sb, `<col min="%d" max="%d" width="%.1f" customWidth="1"/>`, i+1, i+1, w)
		}
		sb.WriteString(`</cols>`)
	}
	sb.WriteString(`<sheetData>`)
	for rIdx, row := range rows {
		rowNum := rIdx + 1
		fmt.Fprintf(&sb, `<row r="%d">`, rowNum)
		for cIdx, cell := range row {
			ref := colName(cIdx) + strconv.Itoa(rowNum)
			if cell.isNum {
				if cell.style > 0 {
					fmt.Fprintf(&sb, `<c r="%s" s="%d"><v>%s</v></c>`, ref, cell.style, strconv.FormatFloat(cell.num, 'f', -1, 64))
				} else {
					fmt.Fprintf(&sb, `<c r="%s"><v>%s</v></c>`, ref, strconv.FormatFloat(cell.num, 'f', -1, 64))
				}
			} else {
				escaped := xmlEscapeString(stripInvalidXMLChars(cell.text))
				if cell.style > 0 {
					fmt.Fprintf(&sb, `<c r="%s" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, cell.style, escaped)
				} else {
					fmt.Fprintf(&sb, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, escaped)
				}
			}
		}
		sb.WriteString(`</row>`)
	}
	sb.WriteString(`</sheetData></worksheet>`)
	return sb.String()
}

func colName(zeroBased int) string {
	n := zeroBased + 1
	var buf [8]byte
	pos := len(buf)
	for n > 0 {
		n--
		pos--
		buf[pos] = byte('A' + (n % 26))
		n /= 26
	}
	return string(buf[pos:])
}

func stripInvalidXMLChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x09 || r == 0x0A || r == 0x0D || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, s)
}

func xmlEscapeString(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

const xlsxContentTypesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
	`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
	`<Default Extension="xml" ContentType="application/xml"/>` +
	`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
	`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`</Types>`

const xlsxRootRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
	`</Relationships>`

const xlsxWorkbookXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
	`<sheets>` +
	`<sheet name="工时明细" sheetId="1" r:id="rId1"/>` +
	`<sheet name="计划vs实际汇总" sheetId="2" r:id="rId2"/>` +
	`</sheets></workbook>`

const xlsxWorkbookRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
	`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/>` +
	`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
	`</Relationships>`

const xlsxStylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
	`<fonts count="2">` +
	`<font><sz val="11"/><name val="Calibri"/></font>` +
	`<font><b/><sz val="11"/><color rgb="FF1E293B"/><name val="Calibri"/></font>` +
	`</fonts>` +
	`<fills count="3">` +
	`<fill><patternFill patternType="none"/></fill>` +
	`<fill><patternFill patternType="gray125"/></fill>` +
	`<fill><patternFill patternType="solid"><fgColor rgb="FFF1F5F9"/></patternFill></fill>` +
	`</fills>` +
	`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
	`<cellXfs count="3">` +
	`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
	`<xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/>` +
	`<xf numFmtId="2" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
	`</cellXfs></styleSheet>`
