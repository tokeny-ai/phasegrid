package interop

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Style indices in xl/styles.xml.
const (
	xlsxStyleDefault      = 0
	xlsxStyleHeader       = 1
	xlsxStyleBodyText     = 2
	xlsxStyleSummaryText  = 3
	xlsxStyleCriticalText = 4
	xlsxStyleBodyNum      = 5
	xlsxStyleSummaryNum   = 6
	xlsxStyleCriticalNum  = 7
)

// ExportXLSX generates a 3-sheet OpenXML .xlsx workbook for projectID (pure Go stdlib archive/zip + encoding/xml).
// Caller must already have verified `export:read` authorization and pass the resolved workspace role.
func (s *Service) ExportXLSX(ctx context.Context, rc reqctx.RequestContext, projectID string, role string) ([]byte, string, error) {
	bundle, err := s.loadExportBundle(ctx, rc, projectID, role)
	if err != nil {
		return nil, "", err
	}
	data, err := BuildXLSXWorkbook(bundle)
	if err != nil {
		return nil, "", err
	}
	filename := SafeDownloadSlug(bundle.Project.Code, bundle.Project.ID) + "_schedule.xlsx"
	return data, filename, nil
}

type xlsxCellValue struct {
	isNum bool
	num   float64
	str   string
	style int
}

type xlsxSheetSpec struct {
	name      string
	colWidths []float64
	rows      [][]xlsxCellValue
}

// BuildXLSXWorkbook serializes a ProjectExportBundle into a valid OpenXML .xlsx archive with 3 sheets:
// 1. 任务计划 (WBS indented tasks + dependencies + custom WBS columns)
// 2. 里程碑 (milestones summary)
// 3. 资源与分配 (member workload & planned hours rollup)
func BuildXLSXWorkbook(bundle *ProjectExportBundle) ([]byte, error) {
	if bundle == nil {
		return nil, fmt.Errorf("interop: nil export bundle")
	}

	sheets := []xlsxSheetSpec{
		buildTasksWorksheet(bundle),
		buildMilestonesWorksheet(bundle),
		buildResourcesWorksheet(bundle),
	}

	sst := newSharedStringTable()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	if err := writeZipXML(zw, "[Content_Types].xml", buildContentTypesXML(len(sheets))); err != nil {
		return nil, err
	}
	if err := writeZipXML(zw, "_rels/.rels", buildRootRelsXML()); err != nil {
		return nil, err
	}
	if err := writeZipXML(zw, "xl/workbook.xml", buildWorkbookXML(sheets)); err != nil {
		return nil, err
	}
	if err := writeZipXML(zw, "xl/_rels/workbook.xml.rels", buildWorkbookRelsXML(len(sheets))); err != nil {
		return nil, err
	}
	if err := writeZipXML(zw, "xl/styles.xml", buildStylesXML()); err != nil {
		return nil, err
	}

	// Build each worksheet first so sharedStringTable collects every distinct string in order.
	for i, sh := range sheets {
		sheetXML := buildWorksheetXML(sh, sst, i == 0)
		entryName := fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1)
		if err := writeZipXML(zw, entryName, sheetXML); err != nil {
			return nil, err
		}
	}

	if err := writeZipXML(zw, "xl/sharedStrings.xml", sst.buildXML()); err != nil {
		return nil, err
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildTasksWorksheet(bundle *ProjectExportBundle) xlsxSheetSpec {
	var customCols []project.WBSCustomColumnDef
	if bundle.Settings.WBSTable != nil {
		customCols = bundle.Settings.WBSTable.CustomColumns
	}

	baseHeaders := []string{
		"WBS编号", "任务标题", "事项类型", "状态", "优先级",
		"负责人", "投入比例(%)", "计划工期(天)", "计划开始", "计划完成",
		"实际开始", "实际完成", "进度(%)", "前置依赖", "里程碑", "关键路径",
	}
	colWidths := []float64{
		11, 36, 10, 12, 10,
		16, 13, 14, 15, 14,
		14, 14, 11, 20, 18, 11,
	}

	headerRow := make([]xlsxCellValue, 0, len(baseHeaders)+len(customCols))
	for _, h := range baseHeaders {
		headerRow = append(headerRow, xlsxCellValue{str: SanitizeFormulaCell(h), style: xlsxStyleHeader})
	}
	for _, cc := range customCols {
		headerRow = append(headerRow, xlsxCellValue{str: SanitizeFormulaCell(cc.Title), style: xlsxStyleHeader})
		colWidths = append(colWidths, 18)
	}

	wbsByTaskID := make(map[string]string, len(bundle.Tasks))
	for i, t := range bundle.Tasks {
		if i < len(bundle.WBSCodes) {
			wbsByTaskID[t.ID] = bundle.WBSCodes[i]
		}
	}
	mlsNameByID := make(map[string]string, len(bundle.Milestones))
	for _, m := range bundle.Milestones {
		mlsNameByID[m.ID] = m.Name
	}

	rows := make([][]xlsxCellValue, 0, len(bundle.Tasks)+1)
	rows = append(rows, headerRow)

	for i, t := range bundle.Tasks {
		wbsCode := ""
		if i < len(bundle.WBSCodes) {
			wbsCode = bundle.WBSCodes[i]
		}
		depth := t.WBSDepth
		if depth < 1 {
			depth = 1
		}
		// Indent title visually by WBS depth (2 spaces per level) and defend against formula injection.
		indentedTitle := strings.Repeat("  ", depth-1) + t.Title

		textStyle := xlsxStyleBodyText
		numStyle := xlsxStyleBodyNum
		if t.IsSummary == 1 {
			textStyle = xlsxStyleSummaryText
			numStyle = xlsxStyleSummaryNum
		} else if t.IsCritical == 1 {
			textStyle = xlsxStyleCriticalText
			numStyle = xlsxStyleCriticalNum
		}

		assigneeName := ""
		if t.AssigneeID != nil && *t.AssigneeID != "" {
			if m, ok := bundle.MemberByID[*t.AssigneeID]; ok {
				assigneeName = m.DisplayName
			} else {
				assigneeName = *t.AssigneeID
			}
		}

		mlsLabel := ""
		if t.MilestoneID != nil && *t.MilestoneID != "" {
			mlsLabel = mlsNameByID[*t.MilestoneID]
		} else if t.IsSummary == 0 && t.DurationHalfDays == 0 {
			mlsLabel = "是"
		}

		critLabel := "否"
		if t.IsCritical == 1 {
			critLabel = "是"
		}

		preds := formatPredecessorsDisplay(t.ID, bundle.Deps, wbsByTaskID)
		allocPct := t.AllocationPct
		if allocPct <= 0 {
			allocPct = 100
		}

		row := make([]xlsxCellValue, 0, len(baseHeaders)+len(customCols))
		row = append(row,
			xlsxCellValue{str: SanitizeFormulaCell(wbsCode), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(indentedTitle), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(itemTypeLabelZH(t.ItemType)), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(statusLabelZH(t.Status)), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(priorityLabelZH(t.Priority)), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(assigneeName), style: textStyle},
			xlsxCellValue{isNum: true, num: float64(allocPct), style: numStyle},
			xlsxCellValue{isNum: true, num: formatHalfDaysNumber(t.DurationHalfDays), style: numStyle},
			xlsxCellValue{str: SanitizeFormulaCell(formatStartSlotDate(t.StartSlot)), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(formatEndSlotInclusiveDate(t.StartSlot, t.EndSlot)), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(formatOptionalSlotDate(t.ActualStartSlot)), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(formatOptionalSlotDate(t.ActualEndSlot)), style: textStyle},
			xlsxCellValue{isNum: true, num: float64(t.ProgressPct), style: numStyle},
			xlsxCellValue{str: SanitizeFormulaCell(preds), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(mlsLabel), style: textStyle},
			xlsxCellValue{str: SanitizeFormulaCell(critLabel), style: textStyle},
		)

		taskCustom := bundle.Settings.WBSCustomValues[t.ID]
		for _, cc := range customCols {
			rawVal := ""
			if taskCustom != nil {
				rawVal = taskCustom[cc.ID]
			}
			displayVal := resolveCustomColumnDisplay(cc, rawVal)
			if cc.Type == "number" && displayVal != "" {
				if f, err := strconv.ParseFloat(displayVal, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
					row = append(row, xlsxCellValue{isNum: true, num: f, style: numStyle})
					continue
				}
			}
			row = append(row, xlsxCellValue{str: SanitizeFormulaCell(displayVal), style: textStyle})
		}

		rows = append(rows, row)
	}

	return xlsxSheetSpec{
		name:      "任务计划",
		colWidths: colWidths,
		rows:      rows,
	}
}

func resolveCustomColumnDisplay(col project.WBSCustomColumnDef, rawVal string) string {
	if rawVal == "" || col.Type != "select" {
		return rawVal
	}
	for _, opt := range col.Options {
		if (opt.ID != "" && opt.ID == rawVal) || (opt.Value != "" && opt.Value == rawVal) {
			if opt.Label != "" {
				return opt.Label
			}
		}
	}
	return rawVal
}

func buildMilestonesWorksheet(bundle *ProjectExportBundle) xlsxSheetSpec {
	headers := []string{"里程碑名称", "目标日期", "预测日期", "状态", "负责人"}
	colWidths := []float64{28, 16, 16, 14, 18}

	rows := make([][]xlsxCellValue, 0, len(bundle.Milestones)+1)
	headerRow := make([]xlsxCellValue, len(headers))
	for i, h := range headers {
		headerRow[i] = xlsxCellValue{str: SanitizeFormulaCell(h), style: xlsxStyleHeader}
	}
	rows = append(rows, headerRow)

	for _, m := range bundle.Milestones {
		ownerName := ""
		if m.OwnerID != nil && *m.OwnerID != "" {
			if info, ok := bundle.MemberByID[*m.OwnerID]; ok {
				ownerName = info.DisplayName
			} else {
				ownerName = *m.OwnerID
			}
		}
		stStyle := xlsxStyleBodyText
		if m.Status == project.MilestoneOverdue || m.Status == project.MilestoneAtRisk {
			stStyle = xlsxStyleCriticalText
		}
		rows = append(rows, []xlsxCellValue{
			{str: SanitizeFormulaCell(m.Name), style: xlsxStyleBodyText},
			{str: SanitizeFormulaCell(formatMilestoneSlotDate(m.TargetSlot)), style: xlsxStyleBodyText},
			{str: SanitizeFormulaCell(formatMilestoneSlotDate(m.PredictedSlot)), style: xlsxStyleBodyText},
			{str: SanitizeFormulaCell(milestoneStatusLabelZH(m.Status)), style: stStyle},
			{str: SanitizeFormulaCell(ownerName), style: xlsxStyleBodyText},
		})
	}

	return xlsxSheetSpec{
		name:      "里程碑",
		colWidths: colWidths,
		rows:      rows,
	}
}

func buildResourcesWorksheet(bundle *ProjectExportBundle) xlsxSheetSpec {
	headers := []string{"成员姓名", "角色", "任务数", "计划总工时(小时)", "关键路径任务数"}
	colWidths := []float64{20, 14, 12, 20, 16}

	type memberAgg struct {
		userID        string
		name          string
		role          string
		taskCount     int
		plannedHours  float64
		criticalCount int
	}

	byUser := make(map[string]*memberAgg, len(bundle.Members)+1)
	for _, m := range bundle.Members {
		byUser[m.UserID] = &memberAgg{
			userID: m.UserID,
			name:   m.DisplayName,
			role:   workspaceRoleLabelZH(m.Role),
		}
	}
	var unassigned *memberAgg

	for _, t := range bundle.Tasks {
		if t.IsSummary == 1 || t.Status == project.StatusCancelled {
			continue
		}
		allocPct := t.AllocationPct
		if allocPct <= 0 {
			allocPct = 100
		}
		primaryHours := float64(t.DurationHalfDays) * 4.0 * float64(allocPct) / 100.0
		if t.PlannedHoursOverrideTenths != nil {
			primaryHours = float64(*t.PlannedHoursOverrideTenths) / 10.0
		}

		if t.AssigneeID != nil && *t.AssigneeID != "" {
			uid := *t.AssigneeID
			agg, ok := byUser[uid]
			if !ok {
				agg = &memberAgg{userID: uid, name: uid, role: "成员"}
				byUser[uid] = agg
			}
			agg.taskCount++
			agg.plannedHours += primaryHours
			if t.IsCritical == 1 {
				agg.criticalCount++
			}
		} else {
			if unassigned == nil {
				unassigned = &memberAgg{name: "未指派", role: "-"}
			}
			unassigned.taskCount++
			unassigned.plannedHours += primaryHours
			if t.IsCritical == 1 {
				unassigned.criticalCount++
			}
		}

		// Include collaborators in resource workload rollup per D09 §4.4.
		for _, c := range t.Collaborators {
			if c.UserID == "" {
				continue
			}
			agg, ok := byUser[c.UserID]
			if !ok {
				agg = &memberAgg{userID: c.UserID, name: c.UserID, role: "成员"}
				byUser[c.UserID] = agg
			}
			cHours := float64(t.DurationHalfDays) * 4.0 * float64(c.AllocationPct) / 100.0
			agg.taskCount++
			agg.plannedHours += cHours
			if t.IsCritical == 1 {
				agg.criticalCount++
			}
		}
	}

	aggs := make([]*memberAgg, 0, len(byUser)+1)
	for _, a := range byUser {
		aggs = append(aggs, a)
	}
	sort.Slice(aggs, func(i, j int) bool {
		if aggs[i].taskCount != aggs[j].taskCount {
			return aggs[i].taskCount > aggs[j].taskCount
		}
		return aggs[i].name < aggs[j].name
	})
	if unassigned != nil {
		aggs = append(aggs, unassigned)
	}

	rows := make([][]xlsxCellValue, 0, len(aggs)+1)
	headerRow := make([]xlsxCellValue, len(headers))
	for i, h := range headers {
		headerRow[i] = xlsxCellValue{str: SanitizeFormulaCell(h), style: xlsxStyleHeader}
	}
	rows = append(rows, headerRow)

	for _, a := range aggs {
		roundedHours := math.Round(a.plannedHours*10.0) / 10.0
		rows = append(rows, []xlsxCellValue{
			{str: SanitizeFormulaCell(a.name), style: xlsxStyleBodyText},
			{str: SanitizeFormulaCell(a.role), style: xlsxStyleBodyText},
			{isNum: true, num: float64(a.taskCount), style: xlsxStyleBodyNum},
			{isNum: true, num: roundedHours, style: xlsxStyleBodyNum},
			{isNum: true, num: float64(a.criticalCount), style: xlsxStyleBodyNum},
		})
	}

	return xlsxSheetSpec{
		name:      "资源与分配",
		colWidths: colWidths,
		rows:      rows,
	}
}

// ============================================================================
// Pure-Stdlib OpenXML Serialization Primitives
// ============================================================================

type sharedStringTable struct {
	index map[string]int
	list  []string
	total int
}

func newSharedStringTable() *sharedStringTable {
	return &sharedStringTable{index: make(map[string]int, 256)}
}

func (t *sharedStringTable) add(s string) int {
	t.total++
	if idx, ok := t.index[s]; ok {
		return idx
	}
	idx := len(t.list)
	t.list = append(t.list, s)
	t.index[s] = idx
	return idx
}

func (t *sharedStringTable) buildXML() any {
	type xmlSSTText struct {
		Space string `xml:"xml:space,attr,omitempty"`
		Text  string `xml:",chardata"`
	}
	type xmlSSTItem struct {
		T xmlSSTText `xml:"t"`
	}
	type xmlSST struct {
		XMLName     xml.Name     `xml:"http://schemas.openxmlformats.org/spreadsheetml/2006/main sst"`
		Count       int          `xml:"count,attr"`
		UniqueCount int          `xml:"uniqueCount,attr"`
		Items       []xmlSSTItem `xml:"si"`
	}
	items := make([]xmlSSTItem, len(t.list))
	for i, s := range t.list {
		space := ""
		if strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") || strings.ContainsAny(s, "\t\n\r") {
			space = "preserve"
		}
		items[i] = xmlSSTItem{T: xmlSSTText{Space: space, Text: s}}
	}
	return xmlSST{
		Count:       t.total,
		UniqueCount: len(t.list),
		Items:       items,
	}
}

func writeZipXML(zw *zip.Writer, name string, doc any) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(xml.Header)); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	return enc.Flush()
}

func buildContentTypesXML(sheetCount int) any {
	type xmlDefault struct {
		Extension   string `xml:"Extension,attr"`
		ContentType string `xml:"ContentType,attr"`
	}
	type xmlOverride struct {
		PartName    string `xml:"PartName,attr"`
		ContentType string `xml:"ContentType,attr"`
	}
	type xmlTypes struct {
		XMLName   xml.Name      `xml:"http://schemas.openxmlformats.org/package/2006/content-types Types"`
		Defaults  []xmlDefault  `xml:"Default"`
		Overrides []xmlOverride `xml:"Override"`
	}
	overrides := []xmlOverride{
		{PartName: "/xl/workbook.xml", ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"},
		{PartName: "/xl/styles.xml", ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"},
		{PartName: "/xl/sharedStrings.xml", ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"},
	}
	for i := 1; i <= sheetCount; i++ {
		overrides = append(overrides, xmlOverride{
			PartName:    fmt.Sprintf("/xl/worksheets/sheet%d.xml", i),
			ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml",
		})
	}
	return xmlTypes{
		Defaults: []xmlDefault{
			{Extension: "rels", ContentType: "application/vnd.openxmlformats-package.relationships+xml"},
			{Extension: "xml", ContentType: "application/xml"},
		},
		Overrides: overrides,
	}
}

func buildRootRelsXML() any {
	type xmlRel struct {
		ID     string `xml:"Id,attr"`
		Type   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
	}
	type xmlRels struct {
		XMLName xml.Name `xml:"http://schemas.openxmlformats.org/package/2006/relationships Relationships"`
		Rels    []xmlRel `xml:"Relationship"`
	}
	return xmlRels{
		Rels: []xmlRel{
			{
				ID:     "rId1",
				Type:   "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument",
				Target: "xl/workbook.xml",
			},
		},
	}
}

func buildWorkbookXML(sheets []xlsxSheetSpec) any {
	type xmlSheet struct {
		Name    string `xml:"name,attr"`
		SheetID int    `xml:"sheetId,attr"`
		RID     string `xml:"r:id,attr"`
	}
	type xmlWorkbook struct {
		XMLName xml.Name   `xml:"http://schemas.openxmlformats.org/spreadsheetml/2006/main workbook"`
		XmlnsR  string     `xml:"xmlns:r,attr"`
		Sheets  []xmlSheet `xml:"sheets>sheet"`
	}
	list := make([]xmlSheet, len(sheets))
	for i, sh := range sheets {
		list[i] = xmlSheet{
			Name:    sh.name,
			SheetID: i + 1,
			RID:     fmt.Sprintf("rId%d", i+1),
		}
	}
	return xmlWorkbook{
		XmlnsR: "http://schemas.openxmlformats.org/officeDocument/2006/relationships",
		Sheets: list,
	}
}

func buildWorkbookRelsXML(sheetCount int) any {
	type xmlRel struct {
		ID     string `xml:"Id,attr"`
		Type   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
	}
	type xmlRels struct {
		XMLName xml.Name `xml:"http://schemas.openxmlformats.org/package/2006/relationships Relationships"`
		Rels    []xmlRel `xml:"Relationship"`
	}
	rels := make([]xmlRel, 0, sheetCount+2)
	for i := 1; i <= sheetCount; i++ {
		rels = append(rels, xmlRel{
			ID:     fmt.Sprintf("rId%d", i),
			Type:   "http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet",
			Target: fmt.Sprintf("worksheets/sheet%d.xml", i),
		})
	}
	rels = append(rels,
		xmlRel{
			ID:     fmt.Sprintf("rId%d", sheetCount+1),
			Type:   "http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles",
			Target: "styles.xml",
		},
		xmlRel{
			ID:     fmt.Sprintf("rId%d", sheetCount+2),
			Type:   "http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings",
			Target: "sharedStrings.xml",
		},
	)
	return xmlRels{Rels: rels}
}

func buildStylesXML() any {
	type xmlValAttr struct {
		Val string `xml:"val,attr"`
	}
	type xmlColor struct {
		RGB string `xml:"rgb,attr"`
	}
	type xmlFont struct {
		Bold  *struct{}  `xml:"b,omitempty"`
		Sz    xmlValAttr `xml:"sz"`
		Color *xmlColor  `xml:"color,omitempty"`
		Name  xmlValAttr `xml:"name"`
	}
	type xmlPatternFill struct {
		PatternType string    `xml:"patternType,attr"`
		FgColor     *xmlColor `xml:"fgColor,omitempty"`
	}
	type xmlFill struct {
		PatternFill xmlPatternFill `xml:"patternFill"`
	}
	type xmlBorderSide struct {
		Style string    `xml:"style,attr,omitempty"`
		Color *xmlColor `xml:"color,omitempty"`
	}
	type xmlBorder struct {
		Left   xmlBorderSide `xml:"left"`
		Right  xmlBorderSide `xml:"right"`
		Top    xmlBorderSide `xml:"top"`
		Bottom xmlBorderSide `xml:"bottom"`
	}
	type xmlAlign struct {
		Horizontal string `xml:"horizontal,attr,omitempty"`
		Vertical   string `xml:"vertical,attr,omitempty"`
	}
	type xmlXF struct {
		NumFmtID          int       `xml:"numFmtId,attr"`
		FontID            int       `xml:"fontId,attr"`
		FillID            int       `xml:"fillId,attr"`
		BorderID          int       `xml:"borderId,attr"`
		XfID              *int      `xml:"xfId,attr,omitempty"`
		ApplyFont         int       `xml:"applyFont,attr,omitempty"`
		ApplyFill         int       `xml:"applyFill,attr,omitempty"`
		ApplyBorder       int       `xml:"applyBorder,attr,omitempty"`
		ApplyAlignment    int       `xml:"applyAlignment,attr,omitempty"`
		ApplyNumberFormat int       `xml:"applyNumberFormat,attr,omitempty"`
		Alignment         *xmlAlign `xml:"alignment,omitempty"`
	}
	type xmlCellStyle struct {
		Name      string `xml:"name,attr"`
		XfID      int    `xml:"xfId,attr"`
		BuiltinID int    `xml:"builtinId,attr"`
	}
	type xmlFonts struct {
		Count int       `xml:"count,attr"`
		Items []xmlFont `xml:"font"`
	}
	type xmlFills struct {
		Count int       `xml:"count,attr"`
		Items []xmlFill `xml:"fill"`
	}
	type xmlBorders struct {
		Count int         `xml:"count,attr"`
		Items []xmlBorder `xml:"border"`
	}
	type xmlXFs struct {
		Count int     `xml:"count,attr"`
		Items []xmlXF `xml:"xf"`
	}
	type xmlCellStyles struct {
		Count int            `xml:"count,attr"`
		Items []xmlCellStyle `xml:"cellStyle"`
	}
	type xmlStyleSheet struct {
		XMLName      xml.Name      `xml:"http://schemas.openxmlformats.org/spreadsheetml/2006/main styleSheet"`
		Fonts        xmlFonts      `xml:"fonts"`
		Fills        xmlFills      `xml:"fills"`
		Borders      xmlBorders    `xml:"borders"`
		CellStyleXfs xmlXFs        `xml:"cellStyleXfs"`
		CellXfs      xmlXFs        `xml:"cellXfs"`
		CellStyles   xmlCellStyles `xml:"cellStyles"`
	}

	zero := 0
	thinBorder := xmlBorderSide{Style: "thin", Color: &xmlColor{RGB: "FFE2E8F0"}}
	vCenter := &xmlAlign{Vertical: "center"}
	numAlign := &xmlAlign{Horizontal: "right", Vertical: "center"}

	fonts := []xmlFont{
		// 0: normal body
		{Sz: xmlValAttr{Val: "10"}, Color: &xmlColor{RGB: "FF1E293B"}, Name: xmlValAttr{Val: "Microsoft YaHei"}},
		// 1: header bold white
		{Bold: &struct{}{}, Sz: xmlValAttr{Val: "10"}, Color: &xmlColor{RGB: "FFFFFFFF"}, Name: xmlValAttr{Val: "Microsoft YaHei"}},
		// 2: summary bold slate
		{Bold: &struct{}{}, Sz: xmlValAttr{Val: "10"}, Color: &xmlColor{RGB: "FF0F172A"}, Name: xmlValAttr{Val: "Microsoft YaHei"}},
		// 3: critical crimson
		{Sz: xmlValAttr{Val: "10"}, Color: &xmlColor{RGB: "FFB91C1C"}, Name: xmlValAttr{Val: "Microsoft YaHei"}},
	}
	fills := []xmlFill{
		// 0 & 1 are mandatory OpenXML reserved fills ("none" and "gray125").
		{PatternFill: xmlPatternFill{PatternType: "none"}},
		{PatternFill: xmlPatternFill{PatternType: "gray125"}},
		// 2: indigo header
		{PatternFill: xmlPatternFill{PatternType: "solid", FgColor: &xmlColor{RGB: "FF4338CA"}}},
		// 3: summary soft slate
		{PatternFill: xmlPatternFill{PatternType: "solid", FgColor: &xmlColor{RGB: "FFF1F5F9"}}},
		// 4: critical soft rose tint
		{PatternFill: xmlPatternFill{PatternType: "solid", FgColor: &xmlColor{RGB: "FFFEF2F2"}}},
	}
	borders := []xmlBorder{
		{},
		{Left: thinBorder, Right: thinBorder, Top: thinBorder, Bottom: thinBorder},
	}
	styleXfs := []xmlXF{
		{NumFmtID: 0, FontID: 0, FillID: 0, BorderID: 0},
	}
	cellXfs := []xmlXF{
		// 0: default
		{NumFmtID: 0, FontID: 0, FillID: 0, BorderID: 0, XfID: &zero},
		// 1: header
		{NumFmtID: 0, FontID: 1, FillID: 2, BorderID: 1, XfID: &zero, ApplyFont: 1, ApplyFill: 1, ApplyBorder: 1, ApplyAlignment: 1, Alignment: vCenter},
		// 2: body text
		{NumFmtID: 0, FontID: 0, FillID: 0, BorderID: 1, XfID: &zero, ApplyFont: 1, ApplyBorder: 1, ApplyAlignment: 1, Alignment: vCenter},
		// 3: summary text
		{NumFmtID: 0, FontID: 2, FillID: 3, BorderID: 1, XfID: &zero, ApplyFont: 1, ApplyFill: 1, ApplyBorder: 1, ApplyAlignment: 1, Alignment: vCenter},
		// 4: critical text
		{NumFmtID: 0, FontID: 3, FillID: 4, BorderID: 1, XfID: &zero, ApplyFont: 1, ApplyFill: 1, ApplyBorder: 1, ApplyAlignment: 1, Alignment: vCenter},
		// 5: body numeric
		{NumFmtID: 0, FontID: 0, FillID: 0, BorderID: 1, XfID: &zero, ApplyFont: 1, ApplyBorder: 1, ApplyAlignment: 1, Alignment: numAlign},
		// 6: summary numeric
		{NumFmtID: 0, FontID: 2, FillID: 3, BorderID: 1, XfID: &zero, ApplyFont: 1, ApplyFill: 1, ApplyBorder: 1, ApplyAlignment: 1, Alignment: numAlign},
		// 7: critical numeric
		{NumFmtID: 0, FontID: 3, FillID: 4, BorderID: 1, XfID: &zero, ApplyFont: 1, ApplyFill: 1, ApplyBorder: 1, ApplyAlignment: 1, Alignment: numAlign},
	}
	cellStyles := []xmlCellStyle{
		{Name: "Normal", XfID: 0, BuiltinID: 0},
	}

	return xmlStyleSheet{
		Fonts:        xmlFonts{Count: len(fonts), Items: fonts},
		Fills:        xmlFills{Count: len(fills), Items: fills},
		Borders:      xmlBorders{Count: len(borders), Items: borders},
		CellStyleXfs: xmlXFs{Count: len(styleXfs), Items: styleXfs},
		CellXfs:      xmlXFs{Count: len(cellXfs), Items: cellXfs},
		CellStyles:   xmlCellStyles{Count: len(cellStyles), Items: cellStyles},
	}
}

func buildWorksheetXML(sh xlsxSheetSpec, sst *sharedStringTable, isFirstTab bool) any {
	type xmlPane struct {
		YSplit      int    `xml:"ySplit,attr"`
		TopLeftCell string `xml:"topLeftCell,attr"`
		ActivePane  string `xml:"activePane,attr"`
		State       string `xml:"state,attr"`
	}
	type xmlSheetView struct {
		TabSelected    int      `xml:"tabSelected,attr,omitempty"`
		WorkbookViewID int      `xml:"workbookViewId,attr"`
		Pane           *xmlPane `xml:"pane,omitempty"`
	}
	type xmlCol struct {
		Min         int     `xml:"min,attr"`
		Max         int     `xml:"max,attr"`
		Width       float64 `xml:"width,attr"`
		CustomWidth int     `xml:"customWidth,attr"`
	}
	type xmlCell struct {
		Ref   string `xml:"r,attr"`
		Style int    `xml:"s,attr,omitempty"`
		Type  string `xml:"t,attr,omitempty"`
		Val   string `xml:"v,omitempty"`
	}
	type xmlRow struct {
		R            int       `xml:"r,attr"`
		Ht           float64   `xml:"ht,attr,omitempty"`
		CustomHeight int       `xml:"customHeight,attr,omitempty"`
		Cells        []xmlCell `xml:"c"`
	}
	type xmlAutoFilter struct {
		Ref string `xml:"ref,attr"`
	}
	type xmlWorksheet struct {
		XMLName    xml.Name       `xml:"http://schemas.openxmlformats.org/spreadsheetml/2006/main worksheet"`
		SheetViews []xmlSheetView `xml:"sheetViews>sheetView"`
		Cols       []xmlCol       `xml:"cols>col,omitempty"`
		Rows       []xmlRow       `xml:"sheetData>row"`
		AutoFilter *xmlAutoFilter `xml:"autoFilter,omitempty"`
	}

	cols := make([]xmlCol, len(sh.colWidths))
	for i, w := range sh.colWidths {
		cols[i] = xmlCol{Min: i + 1, Max: i + 1, Width: w, CustomWidth: 1}
	}

	rows := make([]xmlRow, len(sh.rows))
	maxColCount := 0
	for rIdx, rVals := range sh.rows {
		if len(rVals) > maxColCount {
			maxColCount = len(rVals)
		}
		cells := make([]xmlCell, 0, len(rVals))
		for cIdx, cv := range rVals {
			ref := colIndexToLetters(cIdx) + strconv.Itoa(rIdx+1)
			if cv.isNum {
				cells = append(cells, xmlCell{
					Ref:   ref,
					Style: cv.style,
					Val:   strconv.FormatFloat(cv.num, 'f', -1, 64),
				})
			} else if cv.str != "" {
				sIdx := sst.add(cv.str)
				cells = append(cells, xmlCell{
					Ref:   ref,
					Style: cv.style,
					Type:  "s",
					Val:   strconv.Itoa(sIdx),
				})
			} else {
				cells = append(cells, xmlCell{
					Ref:   ref,
					Style: cv.style,
				})
			}
		}
		xr := xmlRow{R: rIdx + 1, Cells: cells}
		if rIdx == 0 {
			xr.Ht = 24
			xr.CustomHeight = 1
		}
		rows[rIdx] = xr
	}

	tabSel := 0
	if isFirstTab {
		tabSel = 1
	}
	var af *xmlAutoFilter
	if maxColCount > 0 && len(sh.rows) > 0 {
		af = &xmlAutoFilter{
			Ref: fmt.Sprintf("A1:%s%d", colIndexToLetters(maxColCount-1), len(sh.rows)),
		}
	}

	return xmlWorksheet{
		SheetViews: []xmlSheetView{
			{
				TabSelected:    tabSel,
				WorkbookViewID: 0,
				Pane: &xmlPane{
					YSplit:      1,
					TopLeftCell: "A2",
					ActivePane:  "bottomLeft",
					State:       "frozen",
				},
			},
		},
		Cols:       cols,
		Rows:       rows,
		AutoFilter: af,
	}
}

func colIndexToLetters(idx int) string {
	var buf [4]byte
	pos := len(buf)
	n := idx + 1
	for n > 0 {
		n--
		pos--
		buf[pos] = byte('A' + n%26)
		n /= 26
	}
	return string(buf[pos:])
}
