package governance

import (
	"hash/fnv"
	"math"
	"sync"
	"time"
)

const (
	numLimiterShards   = 64
	maxEntriesPerShard = 2048 // Hard ceiling: 64 * 2048 = 131,072 active buckets (<= 12 MB)
	defaultFailWinMs   = 10 * 60 * 1000
)

type bucketEntry struct {
	key              string
	tokens           float64
	lastRefillMs     int64
	lastSeenMs       int64
	consecutiveFails int
	firstFailMs      int64
	lockedUntilMs    int64
	prev             int32 // Intrusive doubly-linked LRU indices in shard.pool
	next             int32
}

type rateShard struct {
	mu      sync.Mutex
	index   map[string]int32
	pool    []bucketEntry
	freeIdx []int32
	head    int32 // MRU
	tail    int32 // LRU
}

// ShardedLimiter implements the D08 §4.3 & §6.3 64-shard bounded in-memory token bucket + exponential auth backoff limiter.
type ShardedLimiter struct {
	shards  [numLimiterShards]rateShard
	nowFunc func() int64
}

// NewShardedLimiter creates a 64-shard bounded rate limiter.
func NewShardedLimiter(nowFunc func() int64) *ShardedLimiter {
	if nowFunc == nil {
		nowFunc = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	l := &ShardedLimiter{nowFunc: nowFunc}
	for i := range l.shards {
		l.shards[i].index = make(map[string]int32, 64)
		l.shards[i].head = -1
		l.shards[i].tail = -1
	}
	return l
}

func (l *ShardedLimiter) shardFor(key string) *rateShard {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return &l.shards[h.Sum64()&(numLimiterShards-1)]
}

func (sh *rateShard) detach(idx int32) {
	e := &sh.pool[idx]
	if e.prev >= 0 {
		sh.pool[e.prev].next = e.next
	} else if sh.head == idx {
		sh.head = e.next
	}
	if e.next >= 0 {
		sh.pool[e.next].prev = e.prev
	} else if sh.tail == idx {
		sh.tail = e.prev
	}
	e.prev = -1
	e.next = -1
}

func (sh *rateShard) pushFront(idx int32) {
	e := &sh.pool[idx]
	e.prev = -1
	e.next = sh.head
	if sh.head >= 0 {
		sh.pool[sh.head].prev = idx
	} else {
		sh.tail = idx
	}
	sh.head = idx
}

func (sh *rateShard) touch(idx int32, nowMs int64) {
	sh.pool[idx].lastSeenMs = nowMs
	if sh.head == idx {
		return
	}
	sh.detach(idx)
	sh.pushFront(idx)
}

func (sh *rateShard) getOrCreateLocked(key string, initialTokens float64, nowMs int64) *bucketEntry {
	if idx, ok := sh.index[key]; ok {
		sh.touch(idx, nowMs)
		return &sh.pool[idx]
	}

	var slot int32 = -1
	if len(sh.index) >= maxEntriesPerShard {
		// Evict from tail (LRU), protecting any entry currently in active backoff penalty!
		cur := sh.tail
		for cur >= 0 {
			cand := &sh.pool[cur]
			if cand.lockedUntilMs <= nowMs {
				slot = cur
				break
			}
			cur = cand.prev
		}
		if slot < 0 {
			// Extreme case: all 2048 entries in shard are actively locked; evict absolute tail.
			slot = sh.tail
		}
		oldKey := sh.pool[slot].key
		sh.detach(slot)
		delete(sh.index, oldKey)
	} else if nFree := len(sh.freeIdx); nFree > 0 {
		slot = sh.freeIdx[nFree-1]
		sh.freeIdx = sh.freeIdx[:nFree-1]
	} else {
		slot = int32(len(sh.pool))
		sh.pool = append(sh.pool, bucketEntry{prev: -1, next: -1})
	}

	sh.pool[slot] = bucketEntry{
		key:          key,
		tokens:       initialTokens,
		lastRefillMs: nowMs,
		lastSeenMs:   nowMs,
		firstFailMs:  nowMs,
		prev:         -1,
		next:         -1,
	}
	sh.index[key] = slot
	sh.pushFront(slot)
	return &sh.pool[slot]
}

// TotalActiveBuckets returns the sum of resident buckets across all 64 shards (always <= 131,072).
func (l *ShardedLimiter) TotalActiveBuckets() int {
	total := 0
	for i := range l.shards {
		sh := &l.shards[i]
		sh.mu.Lock()
		total += len(sh.index)
		sh.mu.Unlock()
	}
	return total
}

// AllowTokenBucket checks and consumes `cost` tokens from a continuous-refill token bucket.
func (l *ShardedLimiter) AllowTokenBucket(key string, ratePerMin float64, burst float64, cost float64) (bool, int) {
	nowMs := l.nowFunc()
	sh := l.shardFor(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	b := sh.getOrCreateLocked(key, burst, nowMs)
	if b.lockedUntilMs > nowMs {
		retrySec := int(math.Ceil(float64(b.lockedUntilMs-nowMs) / 1000.0))
		return false, max(1, retrySec)
	}

	refillPerMs := ratePerMin / 60000.0
	elapsedMs := max(int64(0), nowMs-b.lastRefillMs)
	b.tokens = math.Min(burst, b.tokens+float64(elapsedMs)*refillPerMs)
	b.lastRefillMs = nowMs

	if b.tokens >= cost {
		b.tokens -= cost
		return true, 0
	}
	deficit := cost - b.tokens
	waitSec := 1
	if ratePerMin > 0 {
		waitSec = int(math.Ceil(deficit / (ratePerMin / 60.0)))
	}
	return false, max(1, waitSec)
}

// CheckLocked checks whether `key` is currently locked by exponential auth backoff BEFORE invoking Argon2id.
func (l *ShardedLimiter) CheckLocked(key string) (locked bool, retryAfterSec int) {
	nowMs := l.nowFunc()
	sh := l.shardFor(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	idx, ok := sh.index[key]
	if !ok {
		return false, 0
	}
	b := &sh.pool[idx]
	if b.lockedUntilMs > nowMs {
		retrySec := int(math.Ceil(float64(b.lockedUntilMs-nowMs) / 1000.0))
		return true, max(1, retrySec)
	}
	return false, 0
}

// RecordAuthOutcome updates consecutive failure count and triggers exponential backoff at >= 5 failures.
func (l *ShardedLimiter) RecordAuthOutcome(key string, success bool, baseLockSec int) (justLocked bool, failCount int, lockedSec int) {
	if baseLockSec <= 0 {
		baseLockSec = 30
	}
	nowMs := l.nowFunc()
	sh := l.shardFor(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if success {
		if idx, ok := sh.index[key]; ok {
			sh.pool[idx].consecutiveFails = 0
			sh.pool[idx].lockedUntilMs = 0
		}
		return false, 0, 0
	}

	b := sh.getOrCreateLocked(key, 1.0, nowMs)
	if nowMs-b.firstFailMs > defaultFailWinMs && b.lockedUntilMs <= nowMs {
		b.consecutiveFails = 0
		b.firstFailMs = nowMs
	}
	b.consecutiveFails++
	if b.consecutiveFails >= 5 {
		shift := min(b.consecutiveFails-5, 6)
		sec := min(baseLockSec*(1<<shift), 1800)
		b.lockedUntilMs = nowMs + int64(sec)*1000
		return b.consecutiveFails == 5, b.consecutiveFails, sec
	}
	return false, b.consecutiveFails, 0
}
