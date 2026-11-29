package embed

import (
	"sync"
	"sync/atomic"
	"time"
)

// spinFor is how long an idle worker busy-waits for the next parallel
// section before parking. A forward pass issues ~60 sections microseconds
// apart, and parking costs tens of µs per section, so workers spin between
// them; between embeddings (or after the last one) they park and use no CPU.
const spinFor = 5 * time.Millisecond

// job is one parallel section: f(i) for i in [0, n).
type job struct {
	f       func(int)
	n       int
	next    atomic.Int64
	pending atomic.Int64
}

// drain runs indices of j until none are left. Each job has its own
// counters, so a worker still finishing an old job never steals indices of a
// new one, and concurrent callers each complete their own job.
func (j *job) drain() {
	for {
		i := int(j.next.Add(1)) - 1
		if i >= j.n {
			return
		}
		j.f(i)
		j.pending.Add(-1)
	}
}

// pool is a fixed set of spin-then-park workers shared by all models.
type pool struct {
	cond     *sync.Cond
	cur      atomic.Pointer[job]
	mu       sync.Mutex
	workers  int
	sleeping int // guarded by mu
}

var (
	thePool  *pool
	poolOnce sync.Once
)

func sharedPool() *pool {
	poolOnce.Do(func() {
		p := &pool{workers: defaultWorkers()}
		p.cond = sync.NewCond(&p.mu)
		for range p.workers - 1 {
			go p.work()
		}
		thePool = p
	})
	return thePool
}

func (p *pool) work() {
	var seen *job
	for {
		j := p.wait(seen)
		seen = j
		j.drain()
	}
}

// wait returns the first job other than seen: spinning for spinFor, then parked.
func (p *pool) wait(seen *job) *job {
	start := time.Now()
	for i := 0; ; i++ {
		if j := p.cur.Load(); j != seen {
			return j
		}
		if i&1023 == 1023 && time.Since(start) > spinFor {
			break
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		if j := p.cur.Load(); j != seen {
			return j
		}
		p.sleeping++
		p.cond.Wait()
		p.sleeping--
	}
}

// parallel calls f(i) for i in [0, n) on the pool and returns when all are done.
func parallel(n int, f func(int)) {
	p := sharedPool()
	if p.workers <= 1 || n <= 1 {
		for i := range n {
			f(i)
		}
		return
	}
	j := &job{n: n, f: f}
	j.pending.Store(int64(n))
	p.cur.Store(j)
	p.mu.Lock()
	if p.sleeping > 0 {
		p.cond.Broadcast()
	}
	p.mu.Unlock()
	j.drain()
	for j.pending.Load() > 0 { //nolint:revive // busy-wait: the remaining chunks finish within microseconds
	}
}
