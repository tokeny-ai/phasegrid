package hlc

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
)

// MaxClockDriftMs caps tolerated forward clock skew at 60,000 ms (60s) per D01 §6.1.2 & D04 §4.1.1.
const MaxClockDriftMs int64 = 60_000

var (
	ErrClockDriftExceeded = errors.New("hlc: remote clock drift exceeds 60000ms")
	ErrInvalidFormat      = errors.New("hlc: invalid 23-byte timestamp format")
)

// Timestamp represents the Hybrid Logical Clock 3-tuple {WallTimeMs, Logical, NodeID}.
type Timestamp struct {
	WallTimeMs int64
	Logical    uint16
	NodeID     uint16
}

// String encodes Timestamp as a fixed 23-byte lexicographical ASCII string "%013d:%04x:%04x".
func (t Timestamp) String() string {
	var buf [23]byte
	ms := t.WallTimeMs
	if ms < 0 {
		ms = 0
	}
	for i := 12; i >= 0; i-- {
		buf[i] = byte('0' + (ms % 10))
		ms /= 10
	}
	buf[13] = ':'
	putHex4(buf[14:18], t.Logical)
	buf[18] = ':'
	putHex4(buf[19:23], t.NodeID)
	return string(buf[:])
}

func putHex4(dst []byte, v uint16) {
	const hexDigits = "0123456789abcdef"
	dst[0] = hexDigits[(v>>12)&0xF]
	dst[1] = hexDigits[(v>>8)&0xF]
	dst[2] = hexDigits[(v>>4)&0xF]
	dst[3] = hexDigits[v&0xF]
}

// Parse decodes a 23-byte "%013d:%04x:%04x" HLC string back into a Timestamp.
func Parse(s string) (Timestamp, error) {
	if len(s) != 23 || s[13] != ':' || s[18] != ':' {
		return Timestamp{}, fmt.Errorf("%w: %q", ErrInvalidFormat, s)
	}
	wallMs, err := strconv.ParseInt(s[0:13], 10, 64)
	if err != nil || wallMs < 0 {
		return Timestamp{}, fmt.Errorf("%w: wallTimeMs", ErrInvalidFormat)
	}
	logical, err := strconv.ParseUint(s[14:18], 16, 16)
	if err != nil {
		return Timestamp{}, fmt.Errorf("%w: logical", ErrInvalidFormat)
	}
	nodeID, err := strconv.ParseUint(s[19:23], 16, 16)
	if err != nil {
		return Timestamp{}, fmt.Errorf("%w: nodeID", ErrInvalidFormat)
	}
	return Timestamp{
		WallTimeMs: wallMs,
		Logical:    uint16(logical),
		NodeID:     uint16(nodeID),
	}, nil
}

// IsZero reports whether the Timestamp is uninitialized.
func (t Timestamp) IsZero() bool {
	return t.WallTimeMs == 0 && t.Logical == 0 && t.NodeID == 0
}

// Compare returns -1 if t < other, 0 if t == other, +1 if t > other.
func (t Timestamp) Compare(other Timestamp) int {
	if t.WallTimeMs != other.WallTimeMs {
		if t.WallTimeMs < other.WallTimeMs {
			return -1
		}
		return 1
	}
	if t.Logical != other.Logical {
		if t.Logical < other.Logical {
			return -1
		}
		return 1
	}
	if t.NodeID != other.NodeID {
		if t.NodeID < other.NodeID {
			return -1
		}
		return 1
	}
	return 0
}

// Clock maintains a monotonic thread-safe Hybrid Logical Clock for a single node/room.
type Clock struct {
	mu      sync.Mutex
	nodeID  uint16
	last    Timestamp
	nowFunc func() int64
}

// NewClock constructs a Clock with the given nodeID (defaults to 1 when nodeID == 0).
func NewClock(nodeID uint16) *Clock {
	if nodeID == 0 {
		nodeID = 1
	}
	return &Clock{
		nodeID: nodeID,
		nowFunc: func() int64 {
			return time.Now().UTC().UnixMilli()
		},
	}
}

// WallNowMs returns the current physical UTC wall clock millisecond timestamp.
func (c *Clock) WallNowMs() int64 {
	if c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now().UTC().UnixMilli()
}

// Now advances and returns the next strictly monotonic Timestamp.
func (c *Clock) Now() Timestamp {
	physMs := c.WallNowMs()
	c.mu.Lock()
	defer c.mu.Unlock()

	if physMs > c.last.WallTimeMs {
		c.last = Timestamp{WallTimeMs: physMs, Logical: 0, NodeID: c.nodeID}
	} else if c.last.Logical == 65535 {
		c.last = Timestamp{WallTimeMs: c.last.WallTimeMs + 1, Logical: 0, NodeID: c.nodeID}
	} else {
		c.last.Logical++
		c.last.NodeID = c.nodeID
	}
	return c.last
}

// ObserveClientTs advances the HLC incorporating an untrusted client timestamp,
// clamping clientTsMs to physMs if it exceeds physMs + MaxClockDriftMs.
func (c *Clock) ObserveClientTs(clientTsMs int64) Timestamp {
	physMs := c.WallNowMs()
	if clientTsMs-physMs > MaxClockDriftMs {
		clientTsMs = physMs
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	targetMs := max(physMs, clientTsMs)
	if targetMs > c.last.WallTimeMs {
		c.last = Timestamp{WallTimeMs: targetMs, Logical: 0, NodeID: c.nodeID}
	} else if c.last.Logical == 65535 {
		c.last = Timestamp{WallTimeMs: c.last.WallTimeMs + 1, Logical: 0, NodeID: c.nodeID}
	} else {
		c.last.Logical++
		c.last.NodeID = c.nodeID
	}
	return c.last
}

// Update merges a peer node's HLC Timestamp, returning ErrClockDriftExceeded if skew > 60,000 ms.
func (c *Clock) Update(remote Timestamp) (Timestamp, error) {
	physMs := c.WallNowMs()
	if remote.WallTimeMs-physMs > MaxClockDriftMs {
		return Timestamp{}, ErrClockDriftExceeded
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	maxWall := max(physMs, max(c.last.WallTimeMs, remote.WallTimeMs))
	var nextLogical uint16
	switch {
	case maxWall == c.last.WallTimeMs && maxWall == remote.WallTimeMs:
		hi := max(c.last.Logical, remote.Logical)
		if hi == 65535 {
			maxWall++
			nextLogical = 0
		} else {
			nextLogical = hi + 1
		}
	case maxWall == c.last.WallTimeMs:
		if c.last.Logical == 65535 {
			maxWall++
		} else {
			nextLogical = c.last.Logical + 1
		}
	case maxWall == remote.WallTimeMs:
		if remote.Logical == 65535 {
			maxWall++
		} else {
			nextLogical = remote.Logical + 1
		}
	}
	c.last = Timestamp{WallTimeMs: maxWall, Logical: nextLogical, NodeID: c.nodeID}
	return c.last, nil
}
