package interop

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// ParsedXLSXSheet holds the extracted 2D cell grid of a single worksheet.
type ParsedXLSXSheet struct {
	Name string
	Rows [][]string
}

// ParsedXLSXWorkbook holds all worksheets parsed from an OpenXML .xlsx archive.
type ParsedXLSXWorkbook struct {
	Date1904 bool
	Sheets   []ParsedXLSXSheet
}

// InspectXLSX parses an uploaded .xlsx workbook and returns sheets, headers, sample rows, and suggested field mapping.
func (s *Service) InspectXLSX(
	ctx context.Context,
	rc reqctx.RequestContext,
	projectID string,
	rawBytes []byte,
	requestedSheet string,
) (*XLSXInspectResult, error) {
	wb, err := ParseXLSXWorkbook(rawBytes)
	if err != nil {
		return nil, err
	}
	sheet, sheetNames := selectWorksheet(wb, requestedSheet)

	var customCols []CustomColInfo
	if s.projectSvc != nil && projectID != "" && rc.TenantID != "" {
		if agg, aErr := s.projectSvc.LoadRoomAggregate(ctx, rc.TenantID, projectID); aErr == nil {
			settings := project.ProjectSettingsWhitelist(agg.Project.SettingsJSON)
			if settings.WBSTable != nil {
				for _, cc := range settings.WBSTable.CustomColumns {
					customCols = append(customCols, CustomColInfo{
						ID:    cc.ID,
						Title: cc.Title,
						Type:  cc.Type,
					})
				}
			}
		}
	}

	headers := make([]string, 0)
	sampleRows := make([][]string, 0)
	totalRows := 0
	if sheet != nil && len(sheet.Rows) > 0 {
		headers = normalizeHeaders(sheet.Rows[0])
		dataRows := sheet.Rows[1:]
		totalRows = len(dataRows)
		sampleLimit := min(8, len(dataRows))
		sampleRows = make([][]string, 0, sampleLimit)
		for i := 0; i < sampleLimit; i++ {
			row := make([]string, len(headers))
			for j := 0; j < len(headers) && j < len(dataRows[i]); j++ {
				row[j] = dataRows[i][j]
			}
			sampleRows = append(sampleRows, row)
		}
	}

	suggested := SuggestXLSXMapping(headers, customCols)
	selectedName := ""
	if sheet != nil {
		selectedName = sheet.Name
	}

	return &XLSXInspectResult{
		Sheets:           sheetNames,
		SelectedSheet:    selectedName,
		Headers:          headers,
		SampleRows:       sampleRows,
		TotalRows:        totalRows,
		SuggestedMapping: suggested,
		CustomColumns:    customCols,
	}, nil
}

// ImportXLSX performs either a dry-run diff preview or a committed import of an .xlsx workbook.
func (s *Service) ImportXLSX(
	ctx context.Context,
	rc reqctx.RequestContext,
	projectID string,
	rawBytes []byte,
	sheetName string,
	explicitMapping map[string]string,
	dryRun bool,
	confirmToken string,
) (*ImportResult, error) {
	wb, err := ParseXLSXWorkbook(rawBytes)
	if err != nil {
		return nil, err
	}
	sheet, _ := selectWorksheet(wb, sheetName)
	if sheet == nil || len(sheet.Rows) == 0 {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "EMPTY_WORKSHEET", "选中的工作表不包含表头或数据行")
	}

	if s.projectSvc == nil {
		return nil, errs.New("PHG_INTEROP_UNAVAILABLE", http.StatusServiceUnavailable, "PROJECT_SERVICE_MISSING", "项目服务暂不可用")
	}
	agg, err := s.projectSvc.LoadRoomAggregate(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	settings := project.ProjectSettingsWhitelist(agg.Project.SettingsJSON)
	var customCols []CustomColInfo
	customColDefByID := make(map[string]project.WBSCustomColumnDef)
	if settings.WBSTable != nil {
		for _, cc := range settings.WBSTable.CustomColumns {
			customCols = append(customCols, CustomColInfo{ID: cc.ID, Title: cc.Title, Type: cc.Type})
			customColDefByID[cc.ID] = cc
		}
	}

	headers := normalizeHeaders(sheet.Rows[0])
	effectiveMapping := make(map[string]string)
	if len(explicitMapping) > 0 {
		for k, v := range explicitMapping {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k != "" && v != "" {
				effectiveMapping[k] = v
			}
		}
	} else {
		effectiveMapping = SuggestXLSXMapping(headers, customCols)
	}

	colIdxByField := resolveMappingColumns(headers, effectiveMapping)
	if _, hasTitle := colIdxByField["title"]; !hasTitle {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "MISSING_TITLE_MAPPING", "必须映射「任务标题」列后才能导入")
	}

	// Build lookup maps for matching existing tasks (by task ID or WBS code) and workspace members.
	existingPtrs := make([]*project.Task, len(agg.Tasks))
	for i := range agg.Tasks {
		t := agg.Tasks[i]
		existingPtrs[i] = &t
	}
	existingOrdered := project.SortTasksPreOrderWBS(existingPtrs)
	existingWBSCodes := project.ComputeWBSCodes(existingOrdered)
	existingByWBS := make(map[string]*project.Task, len(existingOrdered))
	existingByID := make(map[string]*project.Task, len(existingOrdered))
	for i, t := range existingOrdered {
		existingByWBS[existingWBSCodes[i]] = t
		existingByID[t.ID] = t
	}
	members, _ := s.loadWorkspaceMembers(ctx, rc.TenantID, agg.Project.WorkspaceID)
	memberLookup := buildMemberLookup(members)

	// Stage rows.
	dataRows := sheet.Rows[1:]
	if len(dataRows) > MaxImportRows {
		return nil, errs.New(CodeRowLimitExceeded, http.StatusUnprocessableEntity, "XLSX_ROW_LIMIT_EXCEEDED",
			fmt.Sprintf("Excel 导入单次最多支持 %d 行任务数据", MaxImportRows))
	}

	var staged []*stagedImportTask
	var warnings []string
	codeToIdx := make(map[string]int, len(dataRows))
	matchedIDSeen := make(map[string]int)
	ancStack := [5]int{-1, -1, -1, -1, -1}
	var synthCounters [6]int
	prevDepth := 0

	for rIdx, rec := range dataRows {
		rowNum := rIdx + 2 // 1-based Excel row number (header = row 1)
		getRaw := func(field string) string {
			cIdx, ok := colIdxByField[field]
			if !ok || cIdx < 0 || cIdx >= len(rec) {
				return ""
			}
			return rec[cIdx]
		}
		getTrim := func(field string) string {
			return strings.TrimSpace(UnescapeFormulaCell(getRaw(field)))
		}

		rawTitleCell := UnescapeFormulaCell(getRaw("title"))
		title := strings.TrimSpace(rawTitleCell)
		wbsRaw := getTrim("wbsCode")
		parentCodeRaw := getTrim("parentCode")
		taskIDOrCode := getTrim("taskIdOrCode")

		// Skip completely empty rows.
		if title == "" && wbsRaw == "" && taskIDOrCode == "" {
			continue
		}

		st := &stagedImportTask{
			rowNumber:       rowNum,
			wbsCode:         wbsRaw,
			parentStagedIdx: -1,
			title:           title,
			itemType:        project.ItemTypeTask,
			status:          project.StatusTodo,
			priority:        project.PriorityMedium,
			durHalfDays:     2,
			cStartSlot:      -1,
			allocationPct:   100,
		}

		if err := validateTitleLength(title); err != nil {
			st.conflictReason = err.Error()
		}

		// Determine hierarchy depth & parent index.
		if wbsRaw != "" {
			if _, dup := codeToIdx[wbsRaw]; dup {
				st.conflictReason = fmt.Sprintf("WBS 编号「%s」在表格中重复", wbsRaw)
			}
			if parentCodeRaw != "" {
				if pIdx, ok := codeToIdx[parentCodeRaw]; ok {
					st.parentStagedIdx = pIdx
					st.depth = staged[pIdx].depth + 1
				} else if st.conflictReason == "" {
					st.conflictReason = fmt.Sprintf("父级编号「%s」未出现在当前行之前", parentCodeRaw)
				}
			} else if segs, ok := parseDotWBS(wbsRaw); ok {
				st.depth = len(segs)
				if st.depth > 5 {
					st.conflictReason = "WBS 层级不能超过 5 层"
				} else if st.depth > 1 {
					// Prefer exact dotted parent prefix match, falling back to ancestor stack.
					parentPrefix := strings.Join(segs[:len(segs)-1], ".")
					if pIdx, exists := codeToIdx[parentPrefix]; exists {
						st.parentStagedIdx = pIdx
					} else if ancStack[st.depth-2] >= 0 {
						st.parentStagedIdx = ancStack[st.depth-2]
					} else if st.conflictReason == "" {
						st.conflictReason = fmt.Sprintf("WBS 编号「%s」缺少上级父节点「%s」", wbsRaw, parentPrefix)
					}
				}
			} else {
				// Non-numeric custom code without parentCode: infer depth from title indentation.
				st.depth = inferIndentDepth(rawTitleCell)
				if st.depth > 1 && ancStack[st.depth-2] >= 0 {
					st.parentStagedIdx = ancStack[st.depth-2]
				} else {
					st.depth = 1
				}
			}
		} else if parentCodeRaw != "" {
			if pIdx, ok := codeToIdx[parentCodeRaw]; ok {
				st.parentStagedIdx = pIdx
				st.depth = staged[pIdx].depth + 1
			} else if st.conflictReason == "" {
				st.conflictReason = fmt.Sprintf("父级编号「%s」未出现在当前行之前", parentCodeRaw)
			}
		} else {
			// Synthesize outline code from visual indentation.
			d := inferIndentDepth(rawTitleCell)
			if d > prevDepth+1 {
				d = prevDepth + 1
			}
			if d < 1 {
				d = 1
			}
			if d > 5 {
				d = 5
			}
			st.depth = d
			if d > 1 && ancStack[d-2] >= 0 {
				st.parentStagedIdx = ancStack[d-2]
			}
			if d > prevDepth {
				for k := prevDepth + 1; k <= d; k++ {
					synthCounters[k] = 0
				}
			} else if d < prevDepth {
				for k := d + 1; k <= 5; k++ {
					synthCounters[k] = 0
				}
			}
			synthCounters[d]++
			var sb strings.Builder
			for k := 1; k <= d; k++ {
				if k > 1 {
					sb.WriteByte('.')
				}
				sb.WriteString(strconv.Itoa(max(1, synthCounters[k])))
			}
			st.wbsCode = sb.String()
		}

		if st.depth > 5 && st.conflictReason == "" {
			st.conflictReason = "WBS 层级不能超过 5 层"
		}
		if st.depth < 1 {
			st.depth = 1
		}

		// Match existing task by taskIdOrCode or WBS code.
		if taskIDOrCode != "" {
			if ex, ok := existingByID[taskIDOrCode]; ok {
				st.matchedTask = ex
			} else if ex, ok := existingByWBS[taskIDOrCode]; ok {
				st.matchedTask = ex
			}
		}
		if st.matchedTask == nil && st.wbsCode != "" {
			if ex, ok := existingByWBS[st.wbsCode]; ok {
				st.matchedTask = ex
			}
		}
		if st.matchedTask != nil {
			if firstRow, seen := matchedIDSeen[st.matchedTask.ID]; seen && st.conflictReason == "" {
				st.conflictReason = fmt.Sprintf("与第 %d 行匹配到同一个已有任务（%s）", firstRow, st.matchedTask.ID)
			} else {
				matchedIDSeen[st.matchedTask.ID] = rowNum
			}
		}

		// Parse optional domain fields.
		if _, mapped := colIdxByField["itemType"]; mapped {
			if raw := getTrim("itemType"); raw != "" {
				if v, ok := parseItemType(raw); ok {
					st.itemType = v
					st.hasItemType = true
				} else if st.conflictReason == "" {
					st.conflictReason = fmt.Sprintf("非法的事项类型「%s」", raw)
				}
			}
		}
		if _, mapped := colIdxByField["status"]; mapped {
			if raw := getTrim("status"); raw != "" {
				if v, ok := parseStatus(raw); ok {
					st.status = v
					st.hasStatus = true
				} else if st.conflictReason == "" {
					st.conflictReason = fmt.Sprintf("非法的任务状态「%s」", raw)
				}
			}
		}
		if _, mapped := colIdxByField["priority"]; mapped {
			if raw := getTrim("priority"); raw != "" {
				if v, ok := parsePriority(raw); ok {
					st.priority = v
					st.hasPriority = true
				} else if st.conflictReason == "" {
					st.conflictReason = fmt.Sprintf("非法的优先级「%s」", raw)
				}
			}
		}
		if _, mapped := colIdxByField["assignee"]; mapped {
			if raw := getTrim("assignee"); raw != "" {
				if uid := resolveMemberID(raw, memberLookup); uid != nil {
					st.assigneeID = uid
					st.hasAssignee = true
				} else {
					warnings = append(warnings, fmt.Sprintf("第 %d 行负责人「%s」未匹配到当前工作空间成员，已忽略指派", rowNum, raw))
				}
			}
		}
		if _, mapped := colIdxByField["allocationPct"]; mapped {
			if raw := getTrim("allocationPct"); raw != "" {
				clean := strings.TrimSuffix(raw, "%")
				if f, pErr := strconv.ParseFloat(strings.TrimSpace(clean), 64); pErr == nil && !math.IsNaN(f) {
					pct := int(math.Round(f))
					if pct >= 10 && pct <= 200 {
						st.allocationPct = pct
						st.hasAllocation = true
					} else if st.conflictReason == "" {
						st.conflictReason = fmt.Sprintf("投入比例「%s」须在 10..200 之间", raw)
					}
				} else if st.conflictReason == "" {
					st.conflictReason = fmt.Sprintf("投入比例「%s」不是合法数字", raw)
				}
			}
		}
		if _, mapped := colIdxByField["durationDays"]; mapped {
			if raw := getTrim("durationDays"); raw != "" {
				hd, dErr := parseHalfDaysDuration(raw)
				if dErr != nil {
					if st.conflictReason == "" {
						st.conflictReason = dErr.Error()
					}
				} else {
					st.durHalfDays = hd
					st.hasDuration = true
				}
			}
		}
		if _, mapped := colIdxByField["startDate"]; mapped {
			if raw := getTrim("startDate"); raw != "" {
				slot, sErr := parseFlexibleDateToSlot(raw, wb.Date1904)
				if sErr != nil {
					if st.conflictReason == "" {
						st.conflictReason = fmt.Sprintf("计划开始日期「%s」格式不合法", raw)
					}
				} else {
					st.cStartSlot = slot
					st.hasCStart = true
				}
			}
		}
		if _, mapped := colIdxByField["actualStartDate"]; mapped {
			if raw := getTrim("actualStartDate"); raw != "" {
				slot, sErr := parseFlexibleDateToSlot(raw, wb.Date1904)
				if sErr != nil {
					if st.conflictReason == "" {
						st.conflictReason = fmt.Sprintf("实际开始日期「%s」格式不合法", raw)
					}
				} else if slot >= 0 {
					sCopy := slot
					st.actualStartSlot = &sCopy
					st.hasActualStart = true
				}
			}
		}
		if _, mapped := colIdxByField["actualEndDate"]; mapped {
			if raw := getTrim("actualEndDate"); raw != "" {
				slot, sErr := parseFlexibleDateToSlot(raw, wb.Date1904)
				if sErr != nil {
					if st.conflictReason == "" {
						st.conflictReason = fmt.Sprintf("实际完成日期「%s」格式不合法", raw)
					}
				} else if slot >= 0 {
					sCopy := slot
					st.actualEndSlot = &sCopy
					st.hasActualEnd = true
				}
			}
		}
		if st.actualStartSlot != nil && st.actualEndSlot != nil && *st.actualEndSlot < *st.actualStartSlot && st.conflictReason == "" {
			st.conflictReason = "实际完成日期不能早于实际开始日期"
		}
		if _, mapped := colIdxByField["progressPct"]; mapped {
			if raw := getTrim("progressPct"); raw != "" {
				clean := strings.TrimSuffix(raw, "%")
				if f, pErr := strconv.ParseFloat(strings.TrimSpace(clean), 64); pErr == nil && !math.IsNaN(f) {
					// Handle Excel percentage cells stored as 0..1 decimals (e.g. 0.5 -> 50%).
					pct := int(math.Round(f))
					if f > 0 && f < 1 && !strings.Contains(raw, "%") {
						pct = int(math.Round(f * 100))
					}
					if pct >= 0 && pct <= 100 {
						st.progressPct = pct
						st.hasProgress = true
					} else if st.conflictReason == "" {
						st.conflictReason = fmt.Sprintf("进度「%s」须在 0..100 之间", raw)
					}
				} else if st.conflictReason == "" {
					st.conflictReason = fmt.Sprintf("进度「%s」不是合法数字", raw)
				}
			}
		}
		if _, mapped := colIdxByField["predecessors"]; mapped {
			if raw := getTrim("predecessors"); raw != "" {
				preds, pErr := parsePredecessorsString(raw)
				if pErr != nil {
					if st.conflictReason == "" {
						st.conflictReason = pErr.Error()
					}
				} else {
					st.preds = preds
				}
			}
		}
		if _, mapped := colIdxByField["milestone"]; mapped {
			if raw := getTrim("milestone"); raw != "" {
				low := strings.ToLower(raw)
				switch low {
				case "否", "false", "0", "no", "-":
					// Not a milestone.
				case "是", "true", "1", "yes":
					st.isMilestoneFlag = true
					st.durHalfDays = 0
					st.hasDuration = true
					st.hasMilestone = true
				default:
					st.milestoneName = raw
					st.hasMilestone = true
				}
			}
		}

		// Parse mapped project WBS custom columns ("custom:<colId>").
		for field, cIdx := range colIdxByField {
			if !strings.HasPrefix(field, "custom:") || cIdx < 0 || cIdx >= len(rec) {
				continue
			}
			colID := strings.TrimPrefix(field, "custom:")
			cc, ok := customColDefByID[colID]
			if !ok {
				continue
			}
			val := strings.TrimSpace(UnescapeFormulaCell(rec[cIdx]))
			if val == "" {
				continue
			}
			// Reverse-map select option label back to option ID/value if matched.
			if cc.Type == "select" {
				for _, opt := range cc.Options {
					if strings.EqualFold(opt.Label, val) || opt.ID == val || opt.Value == val {
						if opt.ID != "" {
							val = opt.ID
						} else if opt.Value != "" {
							val = opt.Value
						}
						break
					}
				}
			}
			if st.customFields == nil {
				st.customFields = make(map[string]string)
			}
			st.customFields[colID] = val
		}

		// If this is a round-tripped task with explicit predecessors and matched existing task had no explicit
		// start constraint (-1), avoid turning the exported computed StartSlot into a pinned constraint.
		if len(st.preds) > 0 && st.matchedTask != nil && st.matchedTask.ConstraintStartSlot < 0 && st.hasCStart && st.cStartSlot == st.matchedTask.StartSlot {
			st.hasCStart = false
			st.cStartSlot = -1
		}

		myIdx := len(staged)
		if st.depth >= 1 && st.depth <= 5 {
			ancStack[st.depth-1] = myIdx
			for k := st.depth; k < 5; k++ {
				ancStack[k] = -1
			}
			prevDepth = st.depth
		}
		if st.wbsCode != "" {
			if _, exists := codeToIdx[st.wbsCode]; !exists {
				codeToIdx[st.wbsCode] = myIdx
			}
		}
		staged = append(staged, st)
	}

	contentHash := computeParamsHash(
		[]byte("xlsx"),
		rawBytes,
		[]byte(sheet.Name),
		canonicalMappingBytes(effectiveMapping),
	)

	plan := &importPlan{
		format:        "xlsx",
		confirmAction: "project.import_xlsx",
		contentHash:   contentHash,
		tasks:         staged,
		warnings:      warnings,
	}

	return s.planAndExecuteImport(ctx, rc, projectID, plan, dryRun, confirmToken)
}

// ============================================================================
// Pure-Stdlib OpenXML .xlsx Reader (archive/zip + encoding/xml)
// ============================================================================

// ParseXLSXWorkbook parses an OpenXML .xlsx ZIP byte slice with zip-bomb and row-limit protections.
func ParseXLSXWorkbook(raw []byte) (*ParsedXLSXWorkbook, error) {
	if len(raw) == 0 {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "EMPTY_FILE", "上传的 Excel 文件为空")
	}
	if len(raw) > MaxXLSXUploadBytes {
		return nil, errs.New(CodeFileTooLarge, http.StatusRequestEntityTooLarge, "XLSX_TOO_LARGE",
			fmt.Sprintf("Excel 文件大小超出 %d MiB 上限", MaxXLSXUploadBytes/(1024*1024)))
	}
	// Detect OLE2 legacy .xls / .mpp magic header and return a clear message.
	if len(raw) >= 8 && raw[0] == 0xD0 && raw[1] == 0xCF && raw[2] == 0x11 && raw[3] == 0xE0 {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "LEGACY_BINARY_FORMAT", "暂不支持旧版二进制 .xls 格式，请在 Excel/WPS 中另存为 .xlsx 后重新上传")
	}

	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "INVALID_ZIP_ARCHIVE", "无法解析 .xlsx 文件，请确认文件未损坏且为标准 Excel 格式").WithCause(err)
	}
	if len(zr.File) > MaxXLSXZipEntries {
		return nil, errs.New(CodeZipBombDetected, http.StatusRequestEntityTooLarge, "TOO_MANY_ZIP_ENTRIES", "压缩包内文件条目数超过安全上限")
	}

	entries := make(map[string]*zip.File, len(zr.File))
	entriesLower := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		if f.UncompressedSize64 > uint64(MaxXLSXUncompressedBytes) {
			return nil, errs.New(CodeZipBombDetected, http.StatusRequestEntityTooLarge, "ZIP_BOMB_DETECTED", "Excel 解压体积超出 32 MiB 安全上限")
		}
		clean := normalizeZipPath(f.Name)
		entries[clean] = f
		entriesLower[strings.ToLower(clean)] = f
	}

	remainingBudget := int64(MaxXLSXUncompressedBytes)
	lookupEntry := func(p string) *zip.File {
		norm := normalizeZipPath(p)
		if f, ok := entries[norm]; ok {
			return f
		}
		return entriesLower[strings.ToLower(norm)]
	}

	// 1. Parse xl/sharedStrings.xml if present.
	var sharedStrings []string
	if f := lookupEntry("xl/sharedStrings.xml"); f != nil {
		data, rErr := readZipEntryBounded(f, &remainingBudget)
		if rErr != nil {
			return nil, rErr
		}
		sharedStrings, err = parseSharedStringsXML(data)
		if err != nil {
			return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "INVALID_SHARED_STRINGS", "解析 Excel 共享字符串表失败").WithCause(err)
		}
	}

	// 2. Parse xl/styles.xml if present to identify date-formatted cell styles.
	dateStyles := make(map[int]bool)
	if f := lookupEntry("xl/styles.xml"); f != nil {
		data, rErr := readZipEntryBounded(f, &remainingBudget)
		if rErr != nil {
			return nil, rErr
		}
		dateStyles = parseDateStyleIndices(data)
	}

	// 3. Parse xl/workbook.xml & xl/_rels/workbook.xml.rels to discover sheet names and targets.
	type sheetRef struct {
		name   string
		target string
	}
	var sheetRefs []sheetRef
	date1904 := false

	relsMap := make(map[string]string)
	if f := lookupEntry("xl/_rels/workbook.xml.rels"); f != nil {
		data, rErr := readZipEntryBounded(f, &remainingBudget)
		if rErr != nil {
			return nil, rErr
		}
		relsMap = parseWorkbookRels(data)
	}

	if f := lookupEntry("xl/workbook.xml"); f != nil {
		data, rErr := readZipEntryBounded(f, &remainingBudget)
		if rErr != nil {
			return nil, rErr
		}
		var wbSheets []workbookSheetMeta
		wbSheets, date1904 = parseWorkbookMeta(data)
		for i, sh := range wbSheets {
			target := relsMap[sh.rID]
			if target == "" {
				target = fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1)
			} else if !strings.HasPrefix(target, "xl/") {
				target = normalizeZipPath(path.Join("xl", target))
			}
			sheetRefs = append(sheetRefs, sheetRef{name: sh.name, target: target})
		}
	}

	// Fallback if workbook.xml had no sheets: scan xl/worksheets/sheet*.xml in sorted order.
	if len(sheetRefs) == 0 {
		var keys []string
		for k := range entries {
			if strings.HasPrefix(strings.ToLower(k), "xl/worksheets/") && strings.HasSuffix(strings.ToLower(k), ".xml") {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for i, k := range keys {
			sheetRefs = append(sheetRefs, sheetRef{
				name:   fmt.Sprintf("Sheet%d", i+1),
				target: k,
			})
		}
	}
	if len(sheetRefs) == 0 {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "NO_WORKSHEETS_FOUND", "Excel 文件中未发现任何工作表")
	}

	// 4. Parse each worksheet XML.
	wb := &ParsedXLSXWorkbook{
		Date1904: date1904,
		Sheets:   make([]ParsedXLSXSheet, 0, len(sheetRefs)),
	}
	for _, sr := range sheetRefs {
		f := lookupEntry(sr.target)
		if f == nil {
			continue
		}
		data, rErr := readZipEntryBounded(f, &remainingBudget)
		if rErr != nil {
			return nil, rErr
		}
		rows, pErr := parseWorksheetRows(data, sharedStrings, dateStyles, date1904)
		if pErr != nil {
			return nil, pErr
		}
		wb.Sheets = append(wb.Sheets, ParsedXLSXSheet{
			Name: sr.name,
			Rows: rows,
		})
	}
	if len(wb.Sheets) == 0 {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "NO_WORKSHEETS_FOUND", "无法读取 Excel 工作表内容")
	}
	return wb, nil
}

func normalizeZipPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = path.Clean("/" + p)
	return strings.TrimPrefix(p, "/")
}

func readZipEntryBounded(f *zip.File, remaining *int64) ([]byte, error) {
	if *remaining <= 0 {
		return nil, errs.New(CodeZipBombDetected, http.StatusRequestEntityTooLarge, "ZIP_BOMB_DETECTED", "Excel 解压总大小超出 32 MiB 安全上限")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "ZIP_ENTRY_OPEN_ERROR", "读取 Excel 压缩条目失败").WithCause(err)
	}
	defer func() { _ = rc.Close() }()

	data, err := io.ReadAll(io.LimitReader(rc, *remaining+1))
	if err != nil {
		return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "ZIP_ENTRY_READ_ERROR", "解压 Excel 条目失败").WithCause(err)
	}
	if int64(len(data)) > *remaining {
		return nil, errs.New(CodeZipBombDetected, http.StatusRequestEntityTooLarge, "ZIP_BOMB_DETECTED", "Excel 解压总大小超出 32 MiB 安全上限")
	}
	*remaining -= int64(len(data))
	return data, nil
}

func parseSharedStringsXML(data []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var out []string
	var inSI, inT, inPhonetic bool
	var cur strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "rPh":
				inPhonetic = true
			case "t":
				if inSI && !inPhonetic {
					inT = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				out = append(out, cur.String())
				inSI = false
			case "rPh":
				inPhonetic = false
			case "t":
				inT = false
			}
		case xml.CharData:
			if inSI && inT && !inPhonetic {
				if cur.Len()+len(t) <= MaxCellBytes {
					cur.Write(t)
				}
			}
		}
	}
	return out, nil
}

func parseDateStyleIndices(data []byte) map[int]bool {
	dateStyles := make(map[int]bool)
	customDateFmts := make(map[int]bool)
	dec := xml.NewDecoder(bytes.NewReader(data))
	inCellXfs := false
	xfIdx := 0

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmt":
				var id int
				var code string
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "numFmtId":
						id, _ = strconv.Atoi(a.Value)
					case "formatCode":
						code = a.Value
					}
				}
				if id > 0 && looksLikeExcelDateFormat(code) {
					customDateFmts[id] = true
				}
			case "cellXfs":
				inCellXfs = true
				xfIdx = 0
			case "xf":
				if inCellXfs {
					var numFmtID int
					for _, a := range t.Attr {
						if a.Name.Local == "numFmtId" {
							numFmtID, _ = strconv.Atoi(a.Value)
						}
					}
					if isBuiltinExcelDateFmt(numFmtID) || customDateFmts[numFmtID] {
						dateStyles[xfIdx] = true
					}
					xfIdx++
				}
			}
		case xml.EndElement:
			if t.Name.Local == "cellXfs" {
				inCellXfs = false
			}
		}
	}
	return dateStyles
}

func isBuiltinExcelDateFmt(id int) bool {
	return (id >= 14 && id <= 22) || (id >= 27 && id <= 36) || (id >= 45 && id <= 47) || (id >= 50 && id <= 58) || (id >= 71 && id <= 81)
}

func looksLikeExcelDateFormat(code string) bool {
	// Strip quoted literals and [color/locale] tags before inspecting y/m/d date tokens.
	var sb strings.Builder
	inQuote := false
	inBracket := false
	for _, r := range code {
		if r == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if r == '[' {
			inBracket = true
			continue
		}
		if r == ']' {
			inBracket = false
			continue
		}
		if !inBracket {
			sb.WriteRune(unicode.ToLower(r))
		}
	}
	s := sb.String()
	hasY := strings.ContainsRune(s, 'y')
	hasD := strings.ContainsRune(s, 'd')
	hasM := strings.ContainsRune(s, 'm')
	return (hasY && hasM) || (hasM && hasD) || (hasY && hasD)
}

type workbookSheetMeta struct {
	name string
	rID  string
}

func parseWorkbookMeta(data []byte) ([]workbookSheetMeta, bool) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var sheets []workbookSheetMeta
	date1904 := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "workbookPr":
			for _, a := range se.Attr {
				if a.Name.Local == "date1904" && (a.Value == "1" || strings.EqualFold(a.Value, "true")) {
					date1904 = true
				}
			}
		case "sheet":
			var name, rid string
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "name":
					name = a.Value
				case "id":
					rid = a.Value
				}
			}
			if name != "" {
				sheets = append(sheets, workbookSheetMeta{name: name, rID: rid})
			}
		}
	}
	return sheets, date1904
}

func parseWorkbookRels(data []byte) map[string]string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	rels := make(map[string]string)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "Relationship" {
			continue
		}
		var id, target string
		for _, a := range se.Attr {
			switch a.Name.Local {
			case "Id":
				id = a.Value
			case "Target":
				target = a.Value
			}
		}
		if id != "" && target != "" {
			rels[id] = strings.TrimPrefix(target, "/")
		}
	}
	return rels
}

// maxParsedCols caps column index at ZZ (702) to guard against stray formatting cells at XFD (16384).
const maxParsedCols = 702

func parseWorksheetRows(data []byte, sharedStrings []string, dateStyles map[int]bool, date1904 bool) ([][]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var rows [][]string
	var curRow []string
	var inRow, inCell, inVal, inIS, inT bool
	var cellType string
	var cellStyle int
	var cellCol int
	var nextSeqCol int
	var textBuf strings.Builder

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "INVALID_WORKSHEET_XML", "解析 Excel 工作表 XML 失败").WithCause(err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				inRow = true
				curRow = curRow[:0]
				nextSeqCol = 0
			case "c":
				if !inRow {
					continue
				}
				inCell = true
				cellType = ""
				cellStyle = 0
				cellCol = nextSeqCol
				textBuf.Reset()
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "r":
						if idx, ok := cellRefToColIndex(a.Value); ok {
							cellCol = idx
						}
					case "t":
						cellType = a.Value
					case "s":
						cellStyle, _ = strconv.Atoi(a.Value)
					}
				}
				nextSeqCol = cellCol + 1
			case "v":
				if inCell {
					inVal = true
					textBuf.Reset()
				}
			case "is":
				if inCell {
					inIS = true
					textBuf.Reset()
				}
			case "t":
				if inCell && inIS {
					inT = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "is":
				inIS = false
			case "v":
				inVal = false
			case "c":
				if inCell {
					val := decodeCellValue(cellType, cellStyle, textBuf.String(), sharedStrings, dateStyles, date1904)
					if cellCol >= 0 && cellCol < maxParsedCols {
						if len(val) > MaxCellBytes {
							return nil, errs.New(CodeInvalidXLSX, http.StatusUnprocessableEntity, "CELL_TOO_LONG", "Excel 单个单元格内容超过 4096 字节上限")
						}
						if cellCol >= len(curRow) {
							grown := make([]string, cellCol+1)
							copy(grown, curRow)
							curRow = grown
						}
						curRow[cellCol] = val
					}
					inCell = false
				}
			case "row":
				if inRow {
					// Trim trailing empty cells.
					end := len(curRow)
					for end > 0 && curRow[end-1] == "" {
						end--
					}
					if end > 0 {
						rowCopy := make([]string, end)
						copy(rowCopy, curRow[:end])
						rows = append(rows, rowCopy)
						if len(rows) > MaxImportRows+1 {
							return nil, errs.New(CodeRowLimitExceeded, http.StatusUnprocessableEntity, "XLSX_ROW_LIMIT_EXCEEDED",
								fmt.Sprintf("Excel 导入单次最多支持 %d 行任务数据", MaxImportRows))
						}
					}
					inRow = false
				}
			}
		case xml.CharData:
			if inCell && (inVal || (inIS && inT)) {
				if textBuf.Len()+len(t) <= MaxCellBytes+64 {
					textBuf.Write(t)
				}
			}
		}
	}
	return rows, nil
}

func decodeCellValue(cellType string, styleIdx int, raw string, sharedStrings []string, dateStyles map[int]bool, date1904 bool) string {
	switch cellType {
	case "s":
		idx, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || idx < 0 || idx >= len(sharedStrings) {
			return ""
		}
		return sharedStrings[idx]
	case "inlineStr", "str", "e":
		return raw
	case "b":
		if strings.TrimSpace(raw) == "1" {
			return "true"
		}
		return "false"
	default:
		// Numeric (or un-typed) value; format as ISO date when cell style is a date format.
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return ""
		}
		if dateStyles[styleIdx] {
			if f, err := strconv.ParseFloat(trimmed, 64); err == nil && f >= 1 && f <= 2958465 {
				iso, half := excelSerialToISODate(f, date1904)
				if half == "PM" {
					return iso + " PM"
				}
				return iso
			}
		}
		return trimmed
	}
}

// cellRefToColIndex parses cell references like "A1", "Z25", "AA3", "ZZ100" into 0-based column index.
func cellRefToColIndex(ref string) (int, bool) {
	col := 0
	letters := 0
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		if c >= 'A' && c <= 'Z' {
			col = col*26 + int(c-'A'+1)
			letters++
		} else if c >= 'a' && c <= 'z' {
			col = col*26 + int(c-'a'+1)
			letters++
		} else {
			break
		}
	}
	if letters == 0 {
		return 0, false
	}
	return col - 1, true
}

func selectWorksheet(wb *ParsedXLSXWorkbook, requested string) (*ParsedXLSXSheet, []string) {
	names := make([]string, len(wb.Sheets))
	for i, s := range wb.Sheets {
		names[i] = s.Name
	}
	req := strings.TrimSpace(requested)
	if req != "" {
		for i := range wb.Sheets {
			if strings.EqualFold(wb.Sheets[i].Name, req) {
				return &wb.Sheets[i], names
			}
		}
	}
	// Prefer "任务计划" when present (round-trip with PhaseGrid's own export).
	for i := range wb.Sheets {
		if wb.Sheets[i].Name == "任务计划" && len(wb.Sheets[i].Rows) > 0 {
			return &wb.Sheets[i], names
		}
	}
	for i := range wb.Sheets {
		if len(wb.Sheets[i].Rows) > 0 {
			return &wb.Sheets[i], names
		}
	}
	if len(wb.Sheets) > 0 {
		return &wb.Sheets[0], names
	}
	return nil, names
}

func normalizeHeaders(raw []string) []string {
	out := make([]string, len(raw))
	for i, h := range raw {
		clean := strings.TrimSpace(UnescapeFormulaCell(strings.TrimPrefix(h, "\uFEFF")))
		if clean == "" {
			clean = fmt.Sprintf("列 %s", colIndexToLetters(i))
		}
		out[i] = clean
	}
	return out
}

// SuggestXLSXMapping auto-maps Excel column headers to PhaseGrid canonical import fields + project custom columns.
func SuggestXLSXMapping(headers []string, customCols []CustomColInfo) map[string]string {
	mapping := make(map[string]string)
	usedHeader := make(map[string]bool)

	aliases := map[string][]string{
		"wbsCode":         {"wbs编号", "wbs编码", "wbs", "wbs_code", "wbscode", "大纲编号", "大纲号", "层级编号", "序号", "编号", "outline", "outlinenumber"},
		"parentCode":      {"父级编号", "上级编号", "父任务编号", "父任务", "parent", "parent_code", "parentcode", "parentwbs"},
		"taskIdOrCode":    {"任务id", "task_id", "taskid", "id", "外部编号", "系统编号"},
		"title":           {"任务标题", "任务名称", "标题", "名称", "工作项", "事项名称", "title", "name", "task", "taskname", "task_title"},
		"itemType":        {"事项类型", "任务类型", "工作项类型", "类型", "item_type", "itemtype", "type"},
		"status":          {"状态", "任务状态", "当前状态", "status", "state"},
		"priority":        {"优先级", "重要程度", "priority", "prio"},
		"assignee":        {"负责人", "责任人", "执行人", "指派给", "owner", "assignee", "assignee_email", "assigneeemail", "resource"},
		"allocationPct":   {"投入比例(%)", "投入比例", "负载比例", "分配比例", "allocation", "allocation_pct", "allocationpct", "units"},
		"durationDays":    {"计划工期(天)", "工期(天)", "计划工期", "工期", "天数", "duration", "duration_days", "durationdays"},
		"startDate":       {"计划开始", "计划开始日期", "开始日期", "开始时间", "start", "start_date", "startdate", "plannedstart"},
		"actualStartDate": {"实际开始", "实际开始日期", "实际开始时间", "actual_start", "actualstart", "actualstartdate"},
		"actualEndDate":   {"实际完成", "实际结束", "实际完成日期", "实际结束日期", "actual_end", "actualend", "actualfinish", "actualenddate"},
		"progressPct":     {"进度(%)", "完成进度(%)", "进度", "完成进度", "完成度", "progress", "progress_pct", "progresspct", "percentcomplete"},
		"predecessors":    {"前置依赖", "前置任务", "前置", "依赖关系", "依赖", "predecessors", "predecessor", "deps", "dependencies"},
		"milestone":       {"里程碑", "所属里程碑", "是否里程碑", "milestone"},
	}

	normKey := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		replacer := strings.NewReplacer(" ", "", "\t", "", "（", "(", "）", ")", "-", "", "_", "")
		return replacer.Replace(s)
	}

	fieldOrder := []string{
		"title", "wbsCode", "parentCode", "taskIdOrCode", "itemType", "status", "priority",
		"assignee", "allocationPct", "durationDays", "startDate", "actualStartDate",
		"actualEndDate", "progressPct", "predecessors", "milestone",
	}

	for _, field := range fieldOrder {
		candAliases := aliases[field]
		normAliases := make(map[string]bool, len(candAliases))
		for _, a := range candAliases {
			normAliases[normKey(a)] = true
		}
		for _, h := range headers {
			if usedHeader[h] {
				continue
			}
			if normAliases[normKey(h)] {
				mapping[field] = h
				usedHeader[h] = true
				break
			}
		}
	}

	// Auto-map project custom columns by matching header title.
	for _, cc := range customCols {
		want := normKey(cc.Title)
		if want == "" {
			continue
		}
		for _, h := range headers {
			if usedHeader[h] {
				continue
			}
			if normKey(h) == want {
				mapping["custom:"+cc.ID] = h
				usedHeader[h] = true
				break
			}
		}
	}

	return mapping
}

func resolveMappingColumns(headers []string, mapping map[string]string) map[string]int {
	exactIdx := make(map[string]int, len(headers))
	lowerIdx := make(map[string]int, len(headers))
	for i, h := range headers {
		if _, ok := exactIdx[h]; !ok {
			exactIdx[h] = i
		}
		low := strings.ToLower(strings.TrimSpace(h))
		if _, ok := lowerIdx[low]; !ok {
			lowerIdx[low] = i
		}
	}

	out := make(map[string]int, len(mapping))
	for field, target := range mapping {
		target = strings.TrimSpace(target)
		if target == "" {
			continue
		}
		if idx, ok := exactIdx[target]; ok {
			out[field] = idx
			continue
		}
		if idx, ok := lowerIdx[strings.ToLower(target)]; ok {
			out[field] = idx
			continue
		}
		// Allow explicit 0-based numeric column index fallback.
		if idx, err := strconv.Atoi(target); err == nil && idx >= 0 && idx < len(headers) {
			out[field] = idx
		}
	}
	return out
}

func parseDotWBS(s string) ([]string, bool) {
	if s == "" {
		return nil, false
	}
	segs := strings.Split(s, ".")
	for _, seg := range segs {
		n, err := strconv.Atoi(seg)
		if err != nil || n <= 0 {
			return nil, false
		}
	}
	return segs, true
}

func inferIndentDepth(raw string) int {
	spaces := 0
	for _, r := range raw {
		if r == ' ' {
			spaces++
		} else if r == '\t' {
			spaces += 2
		} else {
			break
		}
	}
	depth := 1 + spaces/2
	if depth > 5 {
		depth = 5
	}
	return depth
}
