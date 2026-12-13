package portfolio

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/xml"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// SanitizeSpreadsheetCell guards against OWASP Excel/CSV formula injection (DDE / formula execution)
// by prefixing "'" when the first byte or first non-space byte is a formula trigger character.
func SanitizeSpreadsheetCell(raw string) string {
	if raw == "" {
		return ""
	}
	isTrigger := func(b byte) bool {
		switch b {
		case '=', '+', '-', '@', '\t', '\r', '\n', '|':
			return true
		default:
			return false
		}
	}
	if isTrigger(raw[0]) {
		return "'" + raw
	}
	trimmed := strings.TrimLeft(raw, " ")
	if len(trimmed) > 0 && isTrigger(trimmed[0]) {
		return "'" + raw
	}
	return raw
}

// ExportProjectReport generates a pure-stdlib multi-sheet .xlsx or vector .pdf report for projectID.
func (s *Service) ExportProjectReport(ctx context.Context, rc reqctx.RequestContext, projectID, format, portfolioID string) (*ExportResult, error) {
	if _, _, err := s.authorizeProject(ctx, rc, projectID, "export:read"); err != nil {
		return nil, err
	}
	fmtLower := strings.ToLower(strings.TrimSpace(format))
	if fmtLower == "" {
		fmtLower = "xlsx"
	}
	if fmtLower != "xlsx" && fmtLower != "pdf" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_REPORT_EXPORT_FORMAT", "报表导出格式仅支持 xlsx 或 pdf")
	}

	report, err := s.GetProjectReport(ctx, rc, projectID, portfolioID)
	if err != nil {
		return nil, err
	}

	safeCode := sanitizeFilenamePart(report.ProjectCode)
	if safeCode == "" {
		safeCode = "project"
	}

	if fmtLower == "xlsx" {
		data, err := renderReportXLSX(report)
		if err != nil {
			return nil, err
		}
		return &ExportResult{
			ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
			Filename:    fmt.Sprintf("report-%s-%s.xlsx", safeCode, report.TodayDate),
			Data:        data,
		}, nil
	}

	data, err := renderReportVectorPDF(report)
	if err != nil {
		return nil, err
	}
	return &ExportResult{
		ContentType: "application/pdf",
		Filename:    fmt.Sprintf("report-%s-%s.pdf", safeCode, report.TodayDate),
		Data:        data,
	}, nil
}

func sanitizeFilenamePart(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ============================================================================
// Pure-Stdlib Multi-Sheet OOXML (.xlsx) Report Generator (4 Sheets)
// ============================================================================

type xlsxCell struct {
	text  string
	num   float64
	isNum bool
	style int // 0 = normal, 1 = header, 2 = numeric 2dp
}

func renderReportXLSX(rep *ProjectReportDTO) ([]byte, error) {
	// Sheet 1: Summary + EVM
	summaryRows := [][]xlsxCell{
		{{text: "指标类别", style: 1}, {text: "指标名称", style: 1}, {text: "数值", style: 1}, {text: "说明", style: 1}},
		{{text: "项目信息"}, {text: "项目名称"}, {text: SanitizeSpreadsheetCell(rep.ProjectName)}, {text: "代号: " + SanitizeSpreadsheetCell(rep.ProjectCode)}},
		{{text: "项目信息"}, {text: "统计日期"}, {text: rep.TodayDate}, {text: "健康状态: " + healthStatusZH(rep.HealthStatus)}},
		{{text: "项目信息"}, {text: "健康评分"}, {num: float64(rep.HealthScore), isNum: true}, {text: "满分 100"}},
		{{text: "项目信息"}, {text: "总体进度 (%)"}, {num: float64(rep.ProgressPct), isNum: true}, {text: fmt.Sprintf("已完成 %d / %d 项叶子任务", rep.DoneCount, rep.TaskCount)}},
		{{text: "挣值分析 (EVM)"}, {text: "总计划工时 (BAC)"}, {num: rep.EVM.PlannedHours, isNum: true, style: 2}, {text: "单位: 小时"}},
		{{text: "挣值分析 (EVM)"}, {text: "计划值 (PV)"}, {num: rep.EVM.PVHours, isNum: true, style: 2}, {text: "截至今日应完成计划工时 (小时)"}},
		{{text: "挣值分析 (EVM)"}, {text: "挣值 (EV)"}, {num: rep.EVM.EVHours, isNum: true, style: 2}, {text: "按任务进度折算已完成价值 (小时)"}},
		{{text: "挣值分析 (EVM)"}, {text: "实际工时 (AC)"}, {num: rep.EVM.ACHours, isNum: true, style: 2}, {text: "来自已登记工时记录 (小时)"}},
		{{text: "挣值分析 (EVM)"}, {text: "进度绩效指数 (SPI)"}, {num: rep.EVM.SPI, isNum: true, style: 2}, {text: "SPI = EV / PV (" + spiStatusZH(rep.EVM.SPIStatus) + ")"}},
	}
	if rep.EVM.CostEnabled {
		rateYuan := float64(rep.EVM.HourlyCostRateCents) / 100.0
		summaryRows = append(summaryRows, []xlsxCell{
			{text: "成本绩效"}, {text: "工时单价 (元/小时)"}, {num: rateYuan, isNum: true, style: 2}, {text: "项目集配置成本单价"},
		})
		if rep.EVM.CPI != nil {
			summaryRows = append(summaryRows, []xlsxCell{
				{text: "成本绩效"}, {text: "成本绩效指数 (CPI)"}, {num: *rep.EVM.CPI, isNum: true, style: 2}, {text: "CPI = EV / AC"},
			})
		}
		if rep.EVM.PlannedCostCny != nil {
			summaryRows = append(summaryRows, []xlsxCell{
				{text: "成本绩效"}, {text: "计划总成本 (元)"}, {num: *rep.EVM.PlannedCostCny, isNum: true, style: 2}, {text: "BAC × 单价"},
			})
		}
		if rep.EVM.EarnedCostCny != nil {
			summaryRows = append(summaryRows, []xlsxCell{
				{text: "成本绩效"}, {text: "挣值成本 (元)"}, {num: *rep.EVM.EarnedCostCny, isNum: true, style: 2}, {text: "EV × 单价"},
			})
		}
		if rep.EVM.ActualCostCny != nil {
			summaryRows = append(summaryRows, []xlsxCell{
				{text: "成本绩效"}, {text: "实际成本 (元)"}, {num: *rep.EVM.ActualCostCny, isNum: true, style: 2}, {text: "AC × 单价"},
			})
		}
	}
	summaryRows = append(summaryRows,
		[]xlsxCell{{text: "计划偏差"}, {text: "基线完工偏差 (工作日)"}, {num: rep.Variance.BaselineVarianceDays, isNum: true, style: 2}, {text: "正值表示延期，负值表示提前"}},
		[]xlsxCell{{text: "计划偏差"}, {text: "平均开工偏差 (工作日)"}, {num: rep.Variance.AvgStartVarianceDays, isNum: true, style: 2}, {text: "实际开始 vs 计划开始"}},
		[]xlsxCell{{text: "计划偏差"}, {text: "平均完工偏差 (工作日)"}, {num: rep.Variance.AvgFinishVarianceDays, isNum: true, style: 2}, {text: "实际完成 vs 计划完成"}},
		[]xlsxCell{{text: "里程碑"}, {text: "里程碑按期达成率 (%)"}, {num: float64(rep.Milestones.AttainmentRatePct), isNum: true}, {text: fmt.Sprintf("按期 %d / 延期达成 %d / 逾期 %d / 总计 %d", rep.Milestones.AchievedOnTime, rep.Milestones.AchievedLate, rep.Milestones.Overdue, rep.Milestones.Total)}},
		[]xlsxCell{{text: "风险与问题"}, {text: "未关闭 RAID 项"}, {num: float64(rep.RAID.OpenCount), isNum: true}, {text: fmt.Sprintf("总计 %d 项 (已关闭 %d)", rep.RAID.Total, rep.RAID.ClosedCount)}},
	)

	// Sheet 2: Milestones
	mlsRows := [][]xlsxCell{
		{{text: "里程碑名称", style: 1}, {text: "状态", style: 1}, {text: "达成评估", style: 1}, {text: "目标日期", style: 1}, {text: "预测日期", style: 1}, {text: "偏差(工作日)", style: 1}},
	}
	for _, m := range rep.Milestones.Items {
		mlsRows = append(mlsRows, []xlsxCell{
			{text: SanitizeSpreadsheetCell(m.Name)},
			{text: milestoneStatusZH(m.Status)},
			{text: milestoneOutcomeZH(m.Outcome)},
			{text: m.TargetDate},
			{text: m.PredictedDate},
			{num: m.SlipDays, isNum: true, style: 2},
		})
	}

	// Sheet 3: Members
	memRows := [][]xlsxCell{
		{{text: "成员", style: 1}, {text: "负责任务数", style: 1}, {text: "已完成", style: 1}, {text: "进行中", style: 1}, {text: "受阻", style: 1}, {text: "已逾期", style: 1}, {text: "协作参与", style: 1}, {text: "完成率(%)", style: 1}, {text: "按期率(%)", style: 1}, {text: "计划工时(h)", style: 1}, {text: "实记工时(h)", style: 1}},
	}
	for _, m := range rep.Members {
		memRows = append(memRows, []xlsxCell{
			{text: SanitizeSpreadsheetCell(m.UserName)},
			{num: float64(m.TotalTasks), isNum: true},
			{num: float64(m.DoneTasks), isNum: true},
			{num: float64(m.InProgressTasks), isNum: true},
			{num: float64(m.BlockedTasks), isNum: true},
			{num: float64(m.OverdueTasks), isNum: true},
			{num: float64(m.CollaboratorTasks), isNum: true},
			{num: float64(m.CompletionRatePct), isNum: true},
			{num: float64(m.OnTimeRatePct), isNum: true},
			{num: m.PlannedHours, isNum: true, style: 2},
			{num: m.LoggedHours, isNum: true, style: 2},
		})
	}

	// Sheet 4: Schedule Variance Detail
	varRows := [][]xlsxCell{
		{{text: "任务名称", style: 1}, {text: "状态", style: 1}, {text: "关键路径", style: 1}, {text: "计划开始", style: 1}, {text: "计划结束", style: 1}, {text: "实际开始", style: 1}, {text: "实际完成", style: 1}, {text: "开工偏差(天)", style: 1}, {text: "完工偏差(天)", style: 1}, {text: "基线偏差(天)", style: 1}},
	}
	for _, v := range rep.Variance.TaskVariances {
		critStr := "否"
		if v.IsCritical {
			critStr = "是"
		}
		svCell := xlsxCell{text: "-"}
		if v.StartVarianceDays != nil {
			svCell = xlsxCell{num: *v.StartVarianceDays, isNum: true, style: 2}
		}
		fvCell := xlsxCell{text: "-"}
		if v.FinishVarianceDays != nil {
			fvCell = xlsxCell{num: *v.FinishVarianceDays, isNum: true, style: 2}
		}
		bvCell := xlsxCell{text: "-"}
		if v.BaselineSlipDays != nil {
			bvCell = xlsxCell{num: *v.BaselineSlipDays, isNum: true, style: 2}
		}
		varRows = append(varRows, []xlsxCell{
			{text: SanitizeSpreadsheetCell(v.Title)},
			{text: taskStatusZH(v.Status)},
			{text: critStr},
			{text: v.PlannedStartDate},
			{text: v.PlannedEndDate},
			{text: v.ActualStartDate},
			{text: v.ActualEndDate},
			svCell,
			fvCell,
			bvCell,
		})
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := []struct {
		name string
		body string
	}{
		{"[Content_Types].xml", reportXLSXContentTypesXML},
		{"_rels/.rels", reportXLSXRootRelsXML},
		{"xl/workbook.xml", reportXLSXWorkbookXML},
		{"xl/_rels/workbook.xml.rels", reportXLSXWorkbookRelsXML},
		{"xl/styles.xml", reportXLSXStylesXML},
		{"xl/worksheets/sheet1.xml", buildReportWorksheetXML(summaryRows, []float64{18, 24, 18, 36})},
		{"xl/worksheets/sheet2.xml", buildReportWorksheetXML(mlsRows, []float64{28, 12, 14, 14, 14, 14})},
		{"xl/worksheets/sheet3.xml", buildReportWorksheetXML(memRows, []float64{18, 12, 10, 10, 10, 10, 10, 12, 12, 12, 12})},
		{"xl/worksheets/sheet4.xml", buildReportWorksheetXML(varRows, []float64{30, 12, 10, 13, 13, 13, 13, 14, 14, 14})},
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

func buildReportWorksheetXML(rows [][]xlsxCell, colWidths []float64) string {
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
			ref := xlsxColName(cIdx) + strconv.Itoa(rowNum)
			if cell.isNum {
				if cell.style > 0 {
					fmt.Fprintf(&sb, `<c r="%s" s="%d"><v>%s</v></c>`, ref, cell.style, strconv.FormatFloat(cell.num, 'f', -1, 64))
				} else {
					fmt.Fprintf(&sb, `<c r="%s"><v>%s</v></c>`, ref, strconv.FormatFloat(cell.num, 'f', -1, 64))
				}
			} else {
				escaped := xmlEscapeStr(stripInvalidXML(cell.text))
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

func xlsxColName(zeroBased int) string {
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

func stripInvalidXML(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x09 || r == 0x0A || r == 0x0D || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, s)
}

func xmlEscapeStr(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

const reportXLSXContentTypesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
	`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
	`<Default Extension="xml" ContentType="application/xml"/>` +
	`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
	`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet3.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet4.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`</Types>`

const reportXLSXRootRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
	`</Relationships>`

const reportXLSXWorkbookXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
	`<sheets>` +
	`<sheet name="概览与挣值" sheetId="1" r:id="rId1"/>` +
	`<sheet name="里程碑达成" sheetId="2" r:id="rId2"/>` +
	`<sheet name="成员完成率" sheetId="3" r:id="rId3"/>` +
	`<sheet name="计划偏差明细" sheetId="4" r:id="rId4"/>` +
	`</sheets></workbook>`

const reportXLSXWorkbookRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
	`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/>` +
	`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet3.xml"/>` +
	`<Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet4.xml"/>` +
	`<Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
	`</Relationships>`

const reportXLSXStylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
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

// ============================================================================
// Pure-Stdlib Zero-Dependency Vector PDF 1.4 Report Generator (A4 Landscape)
// Uses standard Type0 CIDFont (STSong-Light + UniGB-UTF16-H) for crisp CJK + ASCII
// rendering with FlateDecode compressed vector streams and exact xref offsets.
// ============================================================================

type pdfCanvas struct {
	pageH float64
	buf   bytes.Buffer
}

func (c *pdfCanvas) y(top float64) float64 {
	return c.pageH - top
}

func (c *pdfCanvas) fillRect(x, top, w, h float64, r, g, b float64) {
	fmt.Fprintf(&c.buf, "q %.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f Q\n", r, g, b, x, c.y(top+h), w, h)
}

func (c *pdfCanvas) strokeRect(x, top, w, h float64, r, g, b, lw float64) {
	fmt.Fprintf(&c.buf, "q %.2f w %.3f %.3f %.3f RG %.2f %.2f %.2f %.2f re S Q\n", lw, r, g, b, x, c.y(top+h), w, h)
}

func (c *pdfCanvas) line(x1, top1, x2, top2 float64, r, g, b, lw float64) {
	fmt.Fprintf(&c.buf, "q %.2f w %.3f %.3f %.3f RG %.2f %.2f m %.2f %.2f l S Q\n", lw, r, g, b, x1, c.y(top1), x2, c.y(top2))
}

// drawText renders mixed Chinese/ASCII text via the Type0 UniGB-UTF16-H CJK font (/F3).
func (c *pdfCanvas) drawText(x, top, size float64, r, g, b float64, text string) {
	if text == "" {
		return
	}
	hexStr := encodeUTF16BEHex(text)
	fmt.Fprintf(&c.buf, "q BT /F3 %.2f Tf %.3f %.3f %.3f rg 1 0 0 1 %.2f %.2f Tm <%s> Tj ET Q\n",
		size, r, g, b, x, c.y(top), hexStr)
}

func encodeUTF16BEHex(s string) string {
	units := utf16.Encode([]rune(s))
	var sb strings.Builder
	sb.Grow(len(units) * 4)
	const hexDigits = "0123456789ABCDEF"
	for _, u := range units {
		sb.WriteByte(hexDigits[(u>>12)&0xF])
		sb.WriteByte(hexDigits[(u>>8)&0xF])
		sb.WriteByte(hexDigits[(u>>4)&0xF])
		sb.WriteByte(hexDigits[u&0xF])
	}
	return sb.String()
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}

func renderReportVectorPDF(rep *ProjectReportDTO) ([]byte, error) {
	const pageW = 841.89
	const pageH = 595.28
	cv := &pdfCanvas{pageH: pageH}

	// Header banner
	cv.fillRect(28, 22, pageW-56, 48, 0.059, 0.090, 0.165)
	cv.drawText(42, 43, 14, 1, 1, 1, fmt.Sprintf("序格 PhaseGrid · 《%s》项目数据分析报告", truncateRunes(rep.ProjectName, 36)))
	cv.drawText(42, 60, 8.5, 0.796, 0.835, 0.882,
		fmt.Sprintf("项目代号: %s · 统计日期: %s · 健康指数: %d/100 (%s) · 总体进度: %d%%",
			rep.ProjectCode, rep.TodayDate, rep.HealthScore, healthStatusZH(rep.HealthStatus), rep.ProgressPct))

	// 5 KPI Cards
	cpiValStr := "未配置单价"
	if rep.EVM.CPI != nil {
		cpiValStr = fmt.Sprintf("%.2f", *rep.EVM.CPI)
	} else if rep.EVM.CostEnabled {
		cpiValStr = "暂无实记工时"
	}
	kpis := []struct{ label, val, sub string }{
		{"进度绩效 SPI", fmt.Sprintf("%.2f", rep.EVM.SPI), fmt.Sprintf("EV %.1fh / PV %.1fh", rep.EVM.EVHours, rep.EVM.PVHours)},
		{"成本绩效 CPI", cpiValStr, fmt.Sprintf("AC %.1fh / BAC %.1fh", rep.EVM.ACHours, rep.EVM.PlannedHours)},
		{"里程碑按期率", fmt.Sprintf("%d%%", rep.Milestones.AttainmentRatePct), fmt.Sprintf("按期 %d · 逾期 %d · 共 %d", rep.Milestones.AchievedOnTime, rep.Milestones.Overdue, rep.Milestones.Total)},
		{"总体完成进度", fmt.Sprintf("%d%%", rep.ProgressPct), fmt.Sprintf("已完成 %d / %d 项任务", rep.DoneCount, rep.TaskCount)},
		{"基线完工偏差", fmt.Sprintf("%+.1f 天", rep.Variance.BaselineVarianceDays), fmt.Sprintf("完工均值 %+.1f 天", rep.Variance.AvgFinishVarianceDays)},
	}
	cardGap := 10.0
	cardW := (pageW - 56 - cardGap*4) / 5.0
	for i, k := range kpis {
		cx := 28.0 + float64(i)*(cardW+cardGap)
		cv.fillRect(cx, 82, cardW, 56, 0.973, 0.980, 0.988)
		cv.strokeRect(cx, 82, cardW, 56, 0.886, 0.910, 0.941, 0.7)
		cv.drawText(cx+10, 98, 8, 0.392, 0.455, 0.545, k.label)
		cv.drawText(cx+10, 117, 13, 0.059, 0.090, 0.165, k.val)
		cv.drawText(cx+10, 131, 7.2, 0.450, 0.510, 0.590, k.sub)
	}

	// Left Column: Task Status Vector Bar Chart + Milestones Table
	leftX := 28.0
	leftW := 385.0
	cv.drawText(leftX, 158, 10.5, 0.059, 0.090, 0.165, "一、任务状态分布与进度概览")
	cv.line(leftX, 163, leftX+leftW, 163, 0.886, 0.910, 0.941, 0.6)

	statusBars := []struct {
		label   string
		cnt     int
		r, g, b float64
	}{
		{"已完成", rep.StatusCounts.Done, 0.063, 0.725, 0.506},
		{"进行中", rep.StatusCounts.InProgress, 0.310, 0.275, 0.898},
		{"待验收", rep.StatusCounts.InReview, 0.961, 0.620, 0.043},
		{"受阻挂起", rep.StatusCounts.Blocked, 0.937, 0.267, 0.267},
		{"待开始", rep.StatusCounts.Todo, 0.392, 0.455, 0.545},
		{"待规划", rep.StatusCounts.Backlog, 0.580, 0.639, 0.722},
	}
	maxBarCnt := 1
	for _, sb := range statusBars {
		if sb.cnt > maxBarCnt {
			maxBarCnt = sb.cnt
		}
	}
	barY := 174.0
	for _, sb := range statusBars {
		cv.drawText(leftX, barY+10, 8, 0.200, 0.255, 0.333, sb.label)
		cv.fillRect(leftX+58, barY+2, 260, 10, 0.945, 0.961, 0.976)
		fillW := (float64(sb.cnt) / float64(maxBarCnt)) * 260.0
		if sb.cnt > 0 && fillW < 4 {
			fillW = 4
		}
		if fillW > 0 {
			cv.fillRect(leftX+58, barY+2, fillW, 10, sb.r, sb.g, sb.b)
		}
		cv.drawText(leftX+326, barY+10, 8, 0.200, 0.255, 0.333, fmt.Sprintf("%d 项", sb.cnt))
		barY += 17.5
	}

	// Milestones Table
	mlsTop := 296.0
	cv.drawText(leftX, mlsTop, 10.5, 0.059, 0.090, 0.165, "二、阶段里程碑达成追踪")
	cv.line(leftX, mlsTop+5, leftX+leftW, mlsTop+5, 0.886, 0.910, 0.941, 0.6)
	cv.fillRect(leftX, mlsTop+10, leftW, 18, 0.945, 0.961, 0.976)
	cv.drawText(leftX+6, mlsTop+22, 7.8, 0.200, 0.255, 0.333, "里程碑名称")
	cv.drawText(leftX+176, mlsTop+22, 7.8, 0.200, 0.255, 0.333, "目标日期")
	cv.drawText(leftX+244, mlsTop+22, 7.8, 0.200, 0.255, 0.333, "预测日期")
	cv.drawText(leftX+316, mlsTop+22, 7.8, 0.200, 0.255, 0.333, "状态")

	rowY := mlsTop + 32
	if len(rep.Milestones.Items) == 0 {
		cv.drawText(leftX+6, rowY+10, 8, 0.45, 0.51, 0.59, "当前项目暂无里程碑节点")
	} else {
		limit := min(len(rep.Milestones.Items), 10)
		for i := 0; i < limit; i++ {
			m := rep.Milestones.Items[i]
			if i%2 == 1 {
				cv.fillRect(leftX, rowY-2, leftW, 19, 0.973, 0.980, 0.988)
			}
			cv.drawText(leftX+6, rowY+10, 8, 0.118, 0.161, 0.231, truncateRunes(m.Name, 20))
			cv.drawText(leftX+176, rowY+10, 8, 0.392, 0.455, 0.545, m.TargetDate)
			cv.drawText(leftX+244, rowY+10, 8, 0.392, 0.455, 0.545, m.PredictedDate)
			cv.drawText(leftX+316, rowY+10, 8, 0.200, 0.255, 0.333, milestoneOutcomeZH(m.Outcome))
			rowY += 20
		}
	}

	// Right Column: Member Completion & On-Time Table + Variance/RAID Summary
	rightX := 430.0
	rightW := pageW - rightX - 28.0
	cv.drawText(rightX, 158, 10.5, 0.059, 0.090, 0.165, "三、成员完成率与按期率表现")
	cv.line(rightX, 163, rightX+rightW, 163, 0.886, 0.910, 0.941, 0.6)
	cv.fillRect(rightX, 168, rightW, 18, 0.945, 0.961, 0.976)
	cv.drawText(rightX+6, 180, 7.8, 0.200, 0.255, 0.333, "成员")
	cv.drawText(rightX+116, 180, 7.8, 0.200, 0.255, 0.333, "完成/总数")
	cv.drawText(rightX+182, 180, 7.8, 0.200, 0.255, 0.333, "完成率")
	cv.drawText(rightX+236, 180, 7.8, 0.200, 0.255, 0.333, "按期率")
	cv.drawText(rightX+292, 180, 7.8, 0.200, 0.255, 0.333, "实记/计划(h)")

	mY := 190.0
	if len(rep.Members) == 0 {
		cv.drawText(rightX+6, mY+10, 8, 0.45, 0.51, 0.59, "暂无成员指派数据")
	} else {
		limit := min(len(rep.Members), 9)
		for i := 0; i < limit; i++ {
			mb := rep.Members[i]
			if i%2 == 1 {
				cv.fillRect(rightX, mY-2, rightW, 19, 0.973, 0.980, 0.988)
			}
			cv.drawText(rightX+6, mY+10, 8, 0.118, 0.161, 0.231, truncateRunes(mb.UserName, 12))
			cv.drawText(rightX+116, mY+10, 8, 0.200, 0.255, 0.333, fmt.Sprintf("%d / %d", mb.DoneTasks, mb.TotalTasks))
			cv.drawText(rightX+182, mY+10, 8, 0.063, 0.450, 0.310, fmt.Sprintf("%d%%", mb.CompletionRatePct))
			cv.drawText(rightX+236, mY+10, 8, 0.200, 0.255, 0.333, fmt.Sprintf("%d%%", mb.OnTimeRatePct))
			cv.drawText(rightX+292, mY+10, 8, 0.392, 0.455, 0.545, fmt.Sprintf("%.1f / %.1f", mb.LoggedHours, mb.PlannedHours))
			mY += 20
		}
	}

	// Bottom-Right: Top Schedule Variance & RAID Summary
	varTop := 390.0
	cv.drawText(rightX, varTop, 10.5, 0.059, 0.090, 0.165, "四、关键偏差任务与工时风险摘要")
	cv.line(rightX, varTop+5, rightX+rightW, varTop+5, 0.886, 0.910, 0.941, 0.6)
	vY := varTop + 18
	if len(rep.Variance.TaskVariances) == 0 {
		cv.drawText(rightX+6, vY+4, 8, 0.45, 0.51, 0.59, "当前未发现显著基线或实际偏差任务。")
	} else {
		limit := min(len(rep.Variance.TaskVariances), 6)
		for i := 0; i < limit; i++ {
			tv := rep.Variance.TaskVariances[i]
			slipStr := "按期"
			if tv.FinishVarianceDays != nil && *tv.FinishVarianceDays != 0 {
				slipStr = fmt.Sprintf("完工 %+.1f天", *tv.FinishVarianceDays)
			} else if tv.BaselineSlipDays != nil && *tv.BaselineSlipDays != 0 {
				slipStr = fmt.Sprintf("基线 %+.1f天", *tv.BaselineSlipDays)
			}
			cv.drawText(rightX+6, vY+4, 8, 0.118, 0.161, 0.231, truncateRunes(tv.Title, 24))
			cv.drawText(rightX+220, vY+4, 8, 0.392, 0.455, 0.545, fmt.Sprintf("%s ~ %s", tv.PlannedStartDate, tv.PlannedEndDate))
			cv.drawText(rightX+326, vY+4, 8, 0.745, 0.141, 0.141, slipStr)
			vY += 18
		}
	}

	// Footer
	cv.line(28, pageH-34, pageW-28, pageH-34, 0.886, 0.910, 0.941, 0.6)
	cv.drawText(28, pageH-18, 7.8, 0.580, 0.639, 0.722,
		fmt.Sprintf("序格 PhaseGrid 报表中心 · 零依赖纯 Go 矢量引擎生成 · 未关闭 RAID: %d 项 · 实记工时: %.1f 小时",
			rep.RAID.OpenCount, rep.Timesheet.TotalLoggedHours))

	return assembleSinglePagePDF(pageW, pageH, cv.buf.Bytes())
}

func assembleSinglePagePDF(pageW, pageH float64, content []byte) ([]byte, error) {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write(content); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	streamBytes := compressed.Bytes()

	// 8 indirect PDF objects:
	// 1: Catalog, 2: Pages, 3: Page, 4: FlateDecode Content Stream,
	// 5: Helvetica, 6: Type0 CJK Font (/F3), 7: CIDFontType0, 8: FontDescriptor
	objs := [][]byte{
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		[]byte(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /Font << /F1 5 0 R /F3 6 0 R >> >> /Contents 4 0 R >>", pageW, pageH)),
		append(append([]byte(fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n", len(streamBytes))), streamBytes...), []byte("\nendstream")...),
		[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"),
		[]byte("<< /Type /Font /Subtype /Type0 /BaseFont /STSong-Light /Encoding /UniGB-UTF16-H /DescendantFonts [7 0 R] >>"),
		[]byte("<< /Type /Font /Subtype /CIDFontType0 /BaseFont /STSong-Light /CIDSystemInfo << /Registry (Adobe) /Ordering (GB1) /Supplement 2 >> /FontDescriptor 8 0 R /DW 1000 /W [1 [250] 17 26 500 34 95 500] >>"),
		[]byte("<< /Type /FontDescriptor /FontName /STSong-Light /Flags 4 /FontBBox [-250 -250 1000 1000] /ItalicAngle 0 /Ascent 880 /Descent -120 /CapHeight 700 /StemV 80 >>"),
	}

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(objs)+1)
	for i, body := range objs {
		offsets[i+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n", i+1)
		out.Write(body)
		out.WriteString("\nendobj\n")
	}

	xrefPos := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n", len(objs)+1)
	out.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&out, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xrefPos)
	return out.Bytes(), nil
}

func healthStatusZH(s string) string {
	switch s {
	case "on_track":
		return "正常受控"
	case "at_risk":
		return "存在偏差"
	case "off_track":
		return "延期预警"
	default:
		return s
	}
}

func spiStatusZH(s string) string {
	switch s {
	case "ahead":
		return "进度领先"
	case "on_track":
		return "正常受控"
	case "at_risk":
		return "轻度滞后"
	case "off_track":
		return "严重滞后"
	default:
		return s
	}
}

func milestoneStatusZH(s string) string {
	switch s {
	case "achieved":
		return "已达成"
	case "at_risk":
		return "延期风险"
	case "overdue":
		return "已逾期"
	default:
		return "待达成"
	}
}

func milestoneOutcomeZH(o string) string {
	switch o {
	case "achieved_on_time":
		return "按期达成"
	case "achieved_late":
		return "延期达成"
	case "at_risk":
		return "延期风险"
	case "overdue":
		return "已逾期"
	default:
		return "待达成"
	}
}

func taskStatusZH(s string) string {
	switch s {
	case "backlog":
		return "待规划"
	case "todo":
		return "待开始"
	case "in_progress":
		return "进行中"
	case "blocked":
		return "受阻挂起"
	case "in_review":
		return "待验收"
	case "done":
		return "已完成"
	case "cancelled":
		return "已取消"
	default:
		return s
	}
}

var _ = math.Round
