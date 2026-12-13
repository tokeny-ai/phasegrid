package project

import (
	"errors"
	"fmt"
)

const (
	// Base62Alphabet is strictly ordered by ASCII code point ('0'..'9' < 'A'..'Z' < 'a'..'z'),
	// matching SQLite & PostgreSQL `COLLATE "C"` byte comparison 100%.
	Base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

	// MaxSortKeySoftLimit triggers local sibling/column rebalancing when exceeded (DB physical CHECK limit is 64).
	MaxSortKeySoftLimit = 32
)

var (
	ErrInvalidSortKeyChar     = errors.New("project: sort key contains non-Base62 character")
	ErrSortKeyTrailingZero    = errors.New("project: sort key must not end with '0'")
	ErrInvalidSortKeyBoundary = errors.New("project: prev sort key must be strictly less than next sort key")
)

var base62Decode [256]int8

func init() {
	for i := range base62Decode {
		base62Decode[i] = -1
	}
	for idx := 0; idx < len(Base62Alphabet); idx++ {
		base62Decode[Base62Alphabet[idx]] = int8(idx)
	}
}

func indexOfBase62(b byte) (int, error) {
	v := base62Decode[b]
	if v < 0 {
		return 0, fmt.Errorf("%w: %q", ErrInvalidSortKeyChar, b)
	}
	return int(v), nil
}

func validateSortKeyNoTrailingZero(k string) error {
	if k == "" {
		return nil
	}
	for i := 0; i < len(k); i++ {
		if base62Decode[k[i]] < 0 {
			return fmt.Errorf("%w: %q", ErrInvalidSortKeyChar, k)
		}
	}
	if k[len(k)-1] == '0' {
		return fmt.Errorf("%w: %q", ErrSortKeyTrailingZero, k)
	}
	return nil
}

// GenerateKeyBetween generates a lexicographical Base62 key satisfying prev < key < next under COLLATE "C",
// never ending in '0', and using linear +1 stepping on tail appends (next == "") so 900+ tail inserts stay <= 32 chars (D02 §6.1.2).
func GenerateKeyBetween(prev, next string) (string, error) {
	if err := validateSortKeyNoTrailingZero(prev); err != nil {
		return "", err
	}
	if err := validateSortKeyNoTrailingZero(next); err != nil {
		return "", err
	}
	if prev != "" && next != "" && prev >= next {
		return "", fmt.Errorf("%w: %q >= %q", ErrInvalidSortKeyBoundary, prev, next)
	}
	if prev == "" && next == "" {
		return "V", nil // Midpoint index 31
	}
	if next == "" {
		return stepKeyLinear(prev), nil
	}

	var buf []byte
	for i := 0; ; i++ {
		prevDigit := 0
		if i < len(prev) {
			prevDigit = int(base62Decode[prev[i]])
		}
		nextDigit := 62 // Virtual upper sentinel
		if i < len(next) {
			nextDigit = int(base62Decode[next[i]])
		}

		if prevDigit == nextDigit {
			buf = append(buf, Base62Alphabet[prevDigit])
			continue
		}
		if nextDigit-prevDigit > 1 {
			mid := (prevDigit + nextDigit) / 2
			buf = append(buf, Base62Alphabet[mid])
			return string(buf), nil
		}
		// Adjacent digits (nextDigit - prevDigit == 1): lock prevDigit so prefix is strictly < next, then step suffix.
		buf = append(buf, Base62Alphabet[prevDigit])
		if i+1 < len(prev) {
			return string(buf) + stepKeyLinear(prev[i+1:]), nil
		}
		buf = append(buf, 'V')
		return string(buf), nil
	}
}

func stepKeyLinear(k string) string {
	lastIdx := int(base62Decode[k[len(k)-1]])
	if lastIdx < 61 { // < 'z': in-place +1 step ('1'..'z', never '0')
		return k[:len(k)-1] + string(Base62Alphabet[lastIdx+1])
	}
	return k + "V" // == 'z': carry by appending midpoint 'V'
}

// GenerateBulkUniformKeys pre-allocates `count` evenly spaced 2- or 3-character Base62 keys
// with guaranteed non-'0' trailing characters for templates, CSV imports, and local rebalancing (D02 §6.1.2).
func GenerateBulkUniformKeys(count int) []string {
	if count <= 0 {
		return nil
	}
	if count <= 50 {
		// Evenly space across 1-character non-'0' Base62 keys ('1'..'z', indices 1..61), matching D02 §5.2.2 ("a", "b").
		keys := make([]string, count)
		lastIdx := 0
		for idx := 0; idx < count; idx++ {
			pos := 1 + ((idx+1)*60)/(count+1)
			if pos <= lastIdx {
				pos = lastIdx + 1
			}
			if pos > 61 {
				pos = 61
			}
			lastIdx = pos
			keys[idx] = string(Base62Alphabet[pos])
		}
		return keys
	}
	if count <= 3700 {
		// 3-char keys rooted under midpoint 'V' ("V01".."Vzz"): <= 3 chars (C-01), never ends in '0',
		// and shares 2-char prefix "V<bucket>" across 61 consecutive keys for optimal Deflate LZ77 locality!
		keys := make([]string, count)
		base := 31 * 62 * 62 // 'V00'
		val := 0
		for idx := 0; idx < count; idx++ {
			val++
			if val%62 == 0 {
				val++
			}
			keys[idx] = encodeFixedBase62(base+val, 3)
		}
		return keys
	}
	width, space := 3, 62*62*62 // 238,328 slots (covers 20,000 EE limit)
	if count >= space/2 {
		width, space = 4, 62*62*62*62
	}
	step := space / (count + 1)
	if step < 1 {
		step = 1
	}
	keys := make([]string, count)
	lastVal := 0
	for idx := 0; idx < count; idx++ {
		val := step * (idx + 1)
		if val <= lastVal {
			val = lastVal + 1
		}
		if val%62 == 0 {
			val++ // Skip exact multiples of 62 so trailing char is never '0'
		}
		lastVal = val
		keys[idx] = encodeFixedBase62(val, width)
	}
	return keys
}

func encodeFixedBase62(val int, width int) string {
	buf := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		buf[i] = Base62Alphabet[val%62]
		val /= 62
	}
	return string(buf)
}

// SiblingKeyPatch records a sort_key update emitted by RebalanceSiblings.
type SiblingKeyPatch struct {
	TaskID     string `json:"taskId"`
	NewSortKey string `json:"newSortKey"`
}

// KanbanKeyPatch records a kanban_sort_key update emitted by RebalanceKanbanColumn.
type KanbanKeyPatch struct {
	TaskID       string `json:"taskId"`
	NewKanbanKey string `json:"newKanbanKey"`
}

// RebalanceSiblings reassigns uniform 2-3 char keys across direct siblings of a single parent when a key exceeds 32 chars.
func RebalanceSiblings(siblings []*Task) []SiblingKeyPatch {
	uniform := GenerateBulkUniformKeys(len(siblings))
	patches := make([]SiblingKeyPatch, 0, len(siblings))
	for idx, t := range siblings {
		if t.SortKey != uniform[idx] {
			t.SortKey = uniform[idx]
			patches = append(patches, SiblingKeyPatch{
				TaskID:     t.ID,
				NewSortKey: uniform[idx],
			})
		}
	}
	return patches
}

// RebalanceKanbanColumn reassigns uniform 2-3 char keys across tasks in a single (project_id, status) column.
func RebalanceKanbanColumn(columnTasks []*Task) []KanbanKeyPatch {
	uniform := GenerateBulkUniformKeys(len(columnTasks))
	patches := make([]KanbanKeyPatch, 0, len(columnTasks))
	for idx, t := range columnTasks {
		if t.KanbanSortKey != uniform[idx] {
			t.KanbanSortKey = uniform[idx]
			patches = append(patches, KanbanKeyPatch{
				TaskID:       t.ID,
				NewKanbanKey: uniform[idx],
			})
		}
	}
	return patches
}
