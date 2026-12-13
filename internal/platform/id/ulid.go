package id

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"
)

const crockfordLower = "0123456789abcdefghjkmnpqrstvwxyz"

// Frozen 14 entity prefixes per PHG-DOC-03 §4.1.
const (
	PrefixTenant    = "tnt"
	PrefixUser      = "usr"
	PrefixWorkspace = "wsp"
	PrefixProject   = "prj"
	PrefixCalendar  = "cal"
	PrefixMilestone = "mls"
	PrefixTask      = "tsk"
	PrefixDep       = "dep"
	PrefixBaseline  = "bsl"
	PrefixShareLink = "shr"
	PrefixAPIKey    = "key"
	PrefixTemplate  = "tpl"
	PrefixProposal  = "prp"
	PrefixAuditLog  = "aud"
)

var (
	ErrInvalidPrefix    = errors.New("id: invalid 3-letter entity prefix")
	ErrInvalidIDFormat  = errors.New("id: malformed 100-bit PhaseGrid ID")
	ErrEntropyExhausted = errors.New("id: 52-bit monotonic entropy exhausted within 1ms")
)

// ValidIDRegex strictly matches all 14 frozen prefixes + 20 lowercase Crockford-Base32 chars.
var ValidIDRegex = regexp.MustCompile(`^(tnt|usr|wsp|prj|cal|mls|tsk|dep|bsl|shr|key|tpl|prp|aud)_[0-9a-hjkmnp-tv-z]{20}$`)

var crockfordDecode [256]int8

func init() {
	for i := range crockfordDecode {
		crockfordDecode[i] = -1
	}
	for idx := 0; idx < len(crockfordLower); idx++ {
		crockfordDecode[crockfordLower[idx]] = int8(idx)
	}
}

// IsValidPrefix checks whether p is one of the 14 registered 3-letter prefixes.
func IsValidPrefix(p string) bool {
	switch p {
	case PrefixTenant, PrefixUser, PrefixWorkspace, PrefixProject,
		PrefixCalendar, PrefixMilestone, PrefixTask, PrefixDep,
		PrefixBaseline, PrefixShareLink, PrefixAPIKey, PrefixTemplate,
		PrefixProposal, PrefixAuditLog:
		return true
	default:
		return false
	}
}

// IsValid checks whether rawID conforms to the global 24-char 100-bit ID contract.
func IsValid(rawID string) bool {
	if len(rawID) != 24 || rawID[3] != '_' || !IsValidPrefix(rawID[0:3]) {
		return false
	}
	for i := 4; i < 24; i++ {
		if crockfordDecode[rawID[i]] < 0 {
			return false
		}
	}
	return true
}

// IsValidWithPrefix checks whether rawID is valid and starts with expectedPrefix.
func IsValidWithPrefix(rawID, expectedPrefix string) bool {
	return IsValid(rawID) && rawID[0:3] == expectedPrefix
}

// Generator produces 100-bit (48-bit UTC ms + 52-bit monotonic CSPRNG) IDs.
type Generator struct {
	mu      sync.Mutex
	lastMs  uint64
	rand52  uint64
	nowFunc func() uint64
}

// NewGenerator creates an isolated monotonic 100-bit ID generator.
func NewGenerator() *Generator {
	return &Generator{
		nowFunc: func() uint64 {
			return uint64(time.Now().UTC().UnixMilli())
		},
	}
}

// DefaultGenerator is the process-wide thread-safe ID generator.
var DefaultGenerator = NewGenerator()

// New generates a new ID using DefaultGenerator.
func New(prefix string) (string, error) {
	return DefaultGenerator.New(prefix)
}

// MustNew generates a new ID using DefaultGenerator and panics only on invalid prefix or OS CSPRNG failure.
func MustNew(prefix string) string {
	v, err := DefaultGenerator.New(prefix)
	if err != nil {
		panic(err)
	}
	return v
}

// New generates `<prefix>_<20 lowercase Crockford-Base32 chars>` per D01 §6.1.1.
func (g *Generator) New(prefix string) (string, error) {
	if !IsValidPrefix(prefix) {
		return "", fmt.Errorf("%w: %q", ErrInvalidPrefix, prefix)
	}
	nowFn := g.nowFunc
	if nowFn == nil {
		nowFn = func() uint64 { return uint64(time.Now().UTC().UnixMilli()) }
	}
	return g.newAtMs(prefix, nowFn())
}

// MustNew generates `<prefix>_<20 chars>` or panics on error.
func (g *Generator) MustNew(prefix string) string {
	v, err := g.New(prefix)
	if err != nil {
		panic(err)
	}
	return v
}

func (g *Generator) newAtMs(prefix string, nowMs uint64) (string, error) {
	g.mu.Lock()
	if nowMs > g.lastMs {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			g.mu.Unlock()
			return "", err
		}
		// Clear bit 51 so at least 2^51 monotonic increments remain in the same millisecond.
		g.rand52 = binary.BigEndian.Uint64(buf[:]) & ((1 << 51) - 1)
		g.lastMs = nowMs
	} else if g.lastMs-nowMs <= 2000 {
		// Tolerate <= 2000ms NTP clock rollback or same-millisecond bursts while preserving strict monotonicity.
		g.rand52++
		if g.rand52 >= (1 << 52) {
			g.mu.Unlock()
			return "", ErrEntropyExhausted
		}
		nowMs = g.lastMs
	} else {
		// > 2000ms backward clock jump: re-seed 51-bit CSPRNG entropy at new baseline.
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			g.mu.Unlock()
			return "", err
		}
		g.rand52 = binary.BigEndian.Uint64(buf[:]) & ((1 << 51) - 1)
		g.lastMs = nowMs
	}
	ts48 := nowMs & ((1 << 48) - 1)
	r52 := g.rand52
	g.mu.Unlock()

	return encode100Bits(prefix, ts48, r52), nil
}

func encode100Bits(prefix string, ts48, r52 uint64) string {
	var out [24]byte
	copy(out[0:3], prefix)
	out[3] = '_'

	// First 9 chars from top 45 bits of ts48 (bits 47..3).
	for i := 0; i < 9; i++ {
		shift := uint(43 - i*5)
		out[4+i] = crockfordLower[(ts48>>shift)&0x1F]
	}
	// 10th char bridges low 3 bits of ts48 and top 2 bits of r52 (bits 51..50).
	crossIdx := ((ts48 & 0x07) << 2) | ((r52 >> 50) & 0x03)
	out[13] = crockfordLower[crossIdx&0x1F]
	// Remaining 10 chars from low 50 bits of r52 (bits 49..0).
	for i := 0; i < 10; i++ {
		shift := uint(45 - i*5)
		out[14+i] = crockfordLower[(r52>>shift)&0x1F]
	}
	return string(out[:])
}

// Pack16Bytes losslessly packs the 100-bit payload of `<prefix>_<20_base32>` into a 16-byte Big-Endian buffer
// with the top 28 bits zeroed, matching D04 §5.2 & D07 §5.2 48B WebSocket transient binary frames.
func Pack16Bytes(rawID string) ([16]byte, error) {
	var out [16]byte
	if !IsValid(rawID) {
		return out, ErrInvalidIDFormat
	}

	var ts48 uint64
	for i := 0; i < 9; i++ {
		val := uint64(crockfordDecode[rawID[4+i]])
		ts48 = (ts48 << 5) | val
	}
	cross := uint64(crockfordDecode[rawID[13]])
	ts48 = (ts48 << 3) | (cross >> 2)

	r52 := (cross & 0x03) << 50
	for i := 0; i < 10; i++ {
		val := uint64(crockfordDecode[rawID[14+i]])
		r52 |= val << uint(45-i*5)
	}

	// 128-bit BE layout: [127..100] = 0 (28 bits), [99..52] = ts48 (48 bits), [51..0] = r52 (52 bits)
	hi64 := (ts48 >> 12) & ((1 << 36) - 1)
	lo64 := ((ts48 & 0xFFF) << 52) | (r52 & ((1 << 52) - 1))
	binary.BigEndian.PutUint64(out[0:8], hi64)
	binary.BigEndian.PutUint64(out[8:16], lo64)
	return out, nil
}

// Unpack16Bytes losslessly reconstructs `<prefix>_<20_base32>` from a 16-byte Big-Endian buffer.
func Unpack16Bytes(prefix string, raw [16]byte) string {
	hi64 := binary.BigEndian.Uint64(raw[0:8]) & ((1 << 36) - 1)
	lo64 := binary.BigEndian.Uint64(raw[8:16])
	ts48 := (hi64 << 12) | (lo64 >> 52)
	r52 := lo64 & ((1 << 52) - 1)
	return encode100Bits(prefix, ts48, r52)
}

// ExtractTimestampMs returns the 48-bit UTC millisecond timestamp encoded in rawID.
func ExtractTimestampMs(rawID string) (int64, error) {
	packed, err := Pack16Bytes(rawID)
	if err != nil {
		return 0, err
	}
	hi64 := binary.BigEndian.Uint64(packed[0:8]) & ((1 << 36) - 1)
	lo64 := binary.BigEndian.Uint64(packed[8:16])
	ts48 := (hi64 << 12) | (lo64 >> 52)
	return int64(ts48), nil
}
