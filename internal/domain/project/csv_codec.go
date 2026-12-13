package project

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
)

// MaxCSVImportBytes enforces the strict 4 MiB (4,194,304 Bytes) streaming ceiling (R7 & SEC-04).
const MaxCSVImportBytes = 4 * 1024 * 1024

// ImportResult is returned by ImportCSVStream for both dryRun=true previews and committed imports.
type ImportResult struct {
	DryRun               bool     `json:"dryRun"`
	ImportedTaskCount    int      `json:"importedTaskCount"`
	ImportedDepCount     int      `json:"importedDepCount"`
	NewRev               int64    `json:"newRev,omitempty"`
	ProjectStartSlot     int      `json:"projectStartSlot"`
	ProjectEndSlot       int      `json:"projectEndSlot"`
	CriticalTaskCount    int      `json:"criticalTaskCount"`
	CriticalTaskPreview  []string `json:"criticalTaskPreview,omitempty"`
	ConfirmParamsHashHex string   `json:"paramsHash,omitempty"`
}

// SanitizeCSVCell defends against OWASP CSV Formula Injection (DDE / Excel formula execution)
// by prepending a single quote "'" whenever the first byte or first non-space byte is in {=, +, -, @, \t, \r, \n, |} (D02 §6.5.1).
func SanitizeCSVCell(raw string) string {
	if raw == "" {
		return ""
	}
	if isFormulaTriggerByte(raw[0]) {
		return "'" + raw
	}
	trimmed := strings.TrimLeft(raw, " ")
	if len(trimmed) > 0 && isFormulaTriggerByte(trimmed[0]) {
		return "'" + raw
	}
	return raw
}

func isFormulaTriggerByte(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r', '\n', '|':
		return true
	default:
		return false
	}
}

func marshalCompactAny(v any) ([]byte, error) {
	return json.Marshal(v)
}

func unmarshalCompactAny(data []byte, dst any) error {
	return json.Unmarshal(data, dst)
}

func asInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	default:
		return 0
	}
}

// ComputeWBSCodes assigns hierarchical outline codes ("1", "1.1", "1.1.2") to pre-order sorted tasks.
func ComputeWBSCodes(orderedTasks []*Task) []string {
	codes := make([]string, len(orderedTasks))
	var counters [6]int
	prevDepth := 0
	for i, t := range orderedTasks {
		d := clampDepth(t.WBSDepth)
		if d > prevDepth {
			for k := prevDepth + 1; k <= d; k++ {
				counters[k] = 0
			}
		} else if d < prevDepth {
			for k := d + 1; k <= 5; k++ {
				counters[k] = 0
			}
		}
		counters[d]++
		prevDepth = d

		var sb strings.Builder
		for k := 1; k <= d; k++ {
			if k > 1 {
				sb.WriteByte('.')
			}
			sb.WriteString(strconv.Itoa(counters[k]))
		}
		codes[i] = sb.String()
	}
	return codes
}

func clampDepth(d int) int {
	if d < 1 {
		return 1
	}
	if d > 5 {
		return 5
	}
	return d
}

func formatHalfDaysAsDays(halfDays int) string {
	if halfDays <= 0 {
		return "0"
	}
	if halfDays%2 == 0 {
		return strconv.Itoa(halfDays / 2)
	}
	return strconv.Itoa(halfDays/2) + ".5"
}

func parseHalfDaysFromDaysString(raw string, rowNum int) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 2, nil // Default 1 working day = 2 half-days
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, "d"), "D")
	s = strings.TrimSpace(s)

	neg := false
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	} else if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	if neg {
		return 0, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "NEGATIVE_DURATION", "工期不能为负数").
			WithDetail("rowNumber", rowNum)
	}

	parts := strings.Split(s, ".")
	if len(parts) == 1 {
		whole, err := strconv.Atoi(parts[0])
		if err != nil || whole < 0 || whole > 730 {
			return 0, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_DURATION_DAYS", "工期天数不合法").
				WithDetail("rowNumber", rowNum)
		}
		return whole * 2, nil
	}
	if len(parts) == 2 {
		whole := 0
		if parts[0] != "" {
			var err error
			whole, err = strconv.Atoi(parts[0])
			if err != nil || whole < 0 || whole > 730 {
				return 0, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_DURATION_DAYS", "工期天数不合法").
					WithDetail("rowNumber", rowNum)
			}
		}
		switch parts[1] {
		case "0", "00":
			return whole * 2, nil
		case "5", "50":
			if whole*2+1 > 1460 {
				return 0, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_DURATION_DAYS", "工期超出上限").
					WithDetail("rowNumber", rowNum)
			}
			return whole*2 + 1, nil
		default:
			return 0, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "NON_HALF_DAY_GRANULARITY", "工期仅允许 0.5 天的整数倍").
				WithDetail("rowNumber", rowNum)
		}
	}
	return 0, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "NON_HALF_DAY_GRANULARITY", "工期格式不合法").
		WithDetail("rowNumber", rowNum)
}

var predExprRegex = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)*)(FS|SS|FF|SF)?([+-][0-9]+(?:\.[0-9]+)?[dD]?)?$`)

type parsedPredSpec struct {
	predWBS     string
	depType     cpm.DepType
	lagHalfDays int
}

func parsePredecessorsCell(raw string, rowNum int) ([]parsedPredSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	// Strip leading OWASP escape quote if round-tripping an escaped cell.
	s = strings.TrimPrefix(s, "'")
	tokens := strings.FieldsFunc(s, func(r rune) bool {
		return r == ';' || r == ','
	})
	specs := make([]parsedPredSpec, 0, len(tokens))
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		m := predExprRegex.FindStringSubmatch(strings.ToUpper(tok))
		if m == nil {
			return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_PREDECESSOR_EXPR", "前置依赖表达式语法错误").
				WithDetail("rowNumber", rowNum).
				WithDetail("expr", tok)
		}
		wbs := m[1]
		dt := cpm.DepFS
		if m[2] != "" {
			dt = cpm.DepType(m[2])
		}
		lag := 0
		if m[3] != "" {
			lagStr := m[3]
			sign := 1
			if lagStr[0] == '-' {
				sign = -1
			}
			halfMag, err := parseHalfDaysFromDaysString(lagStr[1:], rowNum)
			if err != nil {
				return nil, err
			}
			lag = sign * halfMag
		}
		specs = append(specs, parsedPredSpec{
			predWBS:     wbs,
			depType:     dt,
			lagHalfDays: lag,
		})
	}
	return specs, nil
}

func formatPredecessorsCell(taskID string, deps []cpm.DependencyEdge, wbsByTaskID map[string]string) string {
	var parts []string
	for _, d := range deps {
		if d.SuccTaskID != taskID {
			continue
		}
		predWBS := wbsByTaskID[d.PredTaskID]
		if predWBS == "" {
			continue
		}
		var sb strings.Builder
		sb.WriteString(predWBS)
		sb.WriteString(string(d.Type))
		if d.LagHalfDays > 0 {
			sb.WriteByte('+')
			sb.WriteString(formatHalfDaysAsDays(d.LagHalfDays))
			sb.WriteByte('d')
		} else if d.LagHalfDays < 0 {
			sb.WriteByte('-')
			sb.WriteString(formatHalfDaysAsDays(-d.LagHalfDays))
			sb.WriteByte('d')
		}
		parts = append(parts, sb.String())
	}
	return strings.Join(parts, ";")
}

func formatDeliverableLinksCSV(links []DeliverableLink) string {
	if len(links) == 0 {
		return ""
	}
	parts := make([]string, 0, len(links))
	for _, lk := range links {
		cleanLabel := strings.ReplaceAll(strings.ReplaceAll(lk.Label, "|", "-"), ";", ",")
		parts = append(parts, cleanLabel+"|"+lk.URL)
	}
	return strings.Join(parts, ";")
}

func parseDeliverableLinksCSV(raw string, rowNum int) ([]DeliverableLink, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	s = strings.TrimPrefix(s, "'")
	items := strings.Split(s, ";")
	links := make([]DeliverableLink, 0, len(items))
	for idx, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		var label, linkURL string
		if bar := strings.IndexByte(item, '|'); bar > 0 {
			label = strings.TrimSpace(item[:bar])
			linkURL = strings.TrimSpace(item[bar+1:])
		} else {
			label = fmt.Sprintf("交付物 %d", idx+1)
			linkURL = item
		}
		links = append(links, DeliverableLink{Label: label, URL: linkURL})
	}
	if err := ValidateDeliverableLinks(links); err != nil {
		if appErr, ok := err.(*errs.AppError); ok {
			return nil, appErr.WithDetail("rowNumber", rowNum)
		}
		return nil, err
	}
	return links, nil
}

// readBoundedUTF8CSV reads up to MaxCSVImportBytes from r, rejecting > 4 MiB with 413 and non-UTF8 with 422.
func readBoundedUTF8CSV(r io.Reader) ([]byte, error) {
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	total := 0
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			total += n
			if total > MaxCSVImportBytes {
				return nil, errs.New(CodeCSVTooLarge, http.StatusRequestEntityTooLarge, "CSV_EXCEEDS_4MB_LIMIT", "导入 CSV 文件大小超出 4 MiB 上限")
			}
			buf.Write(chunk[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "CSV_READ_ERROR", "读取 CSV 数据流失败").WithCause(err)
		}
	}
	data := buf.Bytes()
	// Strip UTF-8 BOM if present.
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return nil, errs.New(CodeCSVInvalidEncoding, http.StatusUnprocessableEntity, "NON_UTF8_BYTE_SEQUENCE", "CSV 文件必须使用合法 UTF-8 编码")
	}
	return data, nil
}

func writeUTF8BOMCSVHeader(w io.Writer, includeInternalNote bool) (*csv.Writer, error) {
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return nil, err
	}
	cw := csv.NewWriter(w)
	headers := []string{
		"wbs_code", "title", "status", "priority", "duration_days",
		"start_date", "predecessors", "assignee_email", "deliverable_urls", "milestone",
	}
	if includeInternalNote {
		headers = append(headers, "internal_note")
	}
	if err := cw.Write(headers); err != nil {
		return nil, err
	}
	return cw, nil
}
