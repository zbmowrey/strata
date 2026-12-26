package srcref

import "sync"

// memo computes a value once per key; callers that ask at the same time wait
// for the first. The zero value is ready to use.
type memo[T any] struct {
	vals map[string]func() T
	mu   sync.Mutex
}

func (m *memo[T]) get(key string, compute func() T) T {
	m.mu.Lock()
	f, ok := m.vals[key]
	if !ok {
		if m.vals == nil {
			m.vals = map[string]func() T{}
		}
		f = sync.OnceValue(compute)
		m.vals[key] = f
	}
	m.mu.Unlock()
	return f()
}
