package diagnostics

import (
	"context"
	"hash/maphash"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// A single FIFO preserves per-thread ordering even across process replacements.
// A bounded global warning covers failures where no task row could be written.
type Queue struct {
	events chan Event
	mu     sync.Mutex
	gaps   map[[2]string]uint64
	// 已淘汰但未确认落库的键以固定大小位图保留，宁可误报也不静默漏报。
	older  [1024]uint64
	seed   maphash.Seed
	lost   atomic.Uint64
	store  Store
	notify func(string)
}

func NewQueue(store Store, notify func(string)) *Queue {
	q := &Queue{events: make(chan Event, 512), store: store, notify: notify}
	go q.run()
	return q
}

func (q *Queue) Submit(e Event) {
	select {
	case q.events <- e:
	default:
		q.drop(e)
	}
}

func (q *Queue) drop(e Event) {
	q.mu.Lock()
	defer q.mu.Unlock()
	version := q.lost.Add(1)
	if q.gaps == nil {
		q.gaps = make(map[[2]string]uint64)
		q.seed = maphash.MakeSeed()
	}
	key := [2]string{e.Thread, e.ID}
	if len(q.gaps) >= 512 && q.gaps[key] == 0 {
		oldest := key
		min := version
		for k, v := range q.gaps {
			if v < min {
				oldest, min = k, v
			}
		}
		delete(q.gaps, oldest)
		a, b := q.bits(oldest)
		q.older[a/64] |= 1 << (a % 64)
		q.older[b/64] |= 1 << (b % 64)
	}
	q.gaps[key] = version
}

func (q *Queue) bits(key [2]string) (uint16, uint16) {
	h := maphash.Comparable(q.seed, key)
	return uint16(h), uint16(h >> 16)
}

func (q *Queue) gap(key [2]string) (uint64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if v := q.gaps[key]; v != 0 || q.gaps == nil {
		return v, v != 0
	}
	a, b := q.bits(key)
	return 0, q.older[a/64]&(1<<(a%64)) != 0 && q.older[b/64]&(1<<(b%64)) != 0
}

func (q *Queue) hasGap(thread, id string) bool {
	_, ok := q.gap([2]string{thread, id})
	return ok
}

func (q *Queue) MarkGaps(turns []Turn) {
	for i := range turns {
		if q.hasGap(turns[i].Thread, turns[i].ID) {
			turns[i].Mark("dropped")
		}
	}
}

func (q *Queue) Lost() uint64 { return q.lost.Load() }

func (q *Queue) run() {
	var reported uint64
	var retryAfter time.Time
	failures := 0
	for e := range q.events {
		lost := q.Lost()
		if lost != reported {
			log.Printf("usage: dropped events=%d", lost)
			reported = lost
		}
		key := [2]string{e.Thread, e.ID}
		version, gap := q.gap(key)
		if gap {
			e.Gap = "dropped"
		}
		var err error
		attempts, timeout := 3, time.Second
		// 连续失败时只做一次短探测，避免每条积压事件都耗尽三次超时。
		if time.Now().Before(retryAfter) {
			attempts, timeout = 1, 100*time.Millisecond
		}
		for attempt := 0; attempt < attempts; attempt++ {
			if attempt > 0 {
				time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			err = q.store.SaveUsage(ctx, e)
			cancel()
			if err == nil {
				break
			}
		}
		if err != nil {
			q.drop(e)
			failures++
			if failures >= 2 {
				retryAfter = time.Now().Add(2 * time.Second)
			}
		} else {
			failures = 0
			retryAfter = time.Time{}
			if version != 0 {
				q.mu.Lock()
				// 写入期间可能又丢了同一轮的事件，只清理已确认的版本。
				if q.gaps[key] == version {
					delete(q.gaps, key)
				}
				q.mu.Unlock()
			}
		}
		q.notify(e.Task)
	}
}
