package approval

import (
	"crypto/rand"
	"encoding/binary"
	"sync"
	"time"
)

const (
	prefixPolicy  = "app"
	prefixRequest = "apr"
	prefixStep    = "aps"

	crockfordLower = "0123456789abcdefghjkmnpqrstvwxyz"
)

// idGenerator creates monotonic 100-bit Crockford-Base32 IDs matching PhaseGrid's 24-char format
// (`app_`, `apr_`, `aps_`) without modifying internal/platform/id.
type idGenerator struct {
	mu     sync.Mutex
	lastMs uint64
	rand52 uint64
}

var defaultIDGen = &idGenerator{}

func newID(prefix string) string {
	return defaultIDGen.next(prefix)
}

func (g *idGenerator) next(prefix string) string {
	nowMs := uint64(time.Now().UTC().UnixMilli())
	g.mu.Lock()
	if nowMs > g.lastMs {
		var buf [8]byte
		_, _ = rand.Read(buf[:])
		g.rand52 = binary.BigEndian.Uint64(buf[:]) & ((1 << 51) - 1)
		g.lastMs = nowMs
	} else {
		g.rand52++
		if g.rand52 >= (1 << 52) {
			var buf [8]byte
			_, _ = rand.Read(buf[:])
			g.rand52 = binary.BigEndian.Uint64(buf[:]) & ((1 << 51) - 1)
			g.lastMs++
		}
		nowMs = g.lastMs
	}
	ts48 := nowMs & ((1 << 48) - 1)
	r52 := g.rand52
	g.mu.Unlock()

	var out [24]byte
	copy(out[0:3], prefix)
	out[3] = '_'
	for i := 0; i < 9; i++ {
		shift := uint(43 - i*5)
		out[4+i] = crockfordLower[(ts48>>shift)&0x1F]
	}
	cross := ((ts48 & 0x07) << 2) | ((r52 >> 50) & 0x03)
	out[13] = crockfordLower[cross&0x1F]
	for i := 0; i < 10; i++ {
		shift := uint(45 - i*5)
		out[14+i] = crockfordLower[(r52>>shift)&0x1F]
	}
	return string(out[:])
}
