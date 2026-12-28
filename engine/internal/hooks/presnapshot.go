package hooks

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// preSnapshot shares the expensive status walk only with callers already
// waiting when it starts. No TTL: even a very recent completed scan can
// predate the previous command's writes. Each caller has run its own guard
// and still gets its own pre/post pair.
func (h *handler) preSnapshot() ([]byte, error) {
	// Nested instances and non-Git directories keep the original path.
	if _, err := os.Stat(filepath.Join(h.inst.Root, ".git")); err != nil {
		return h.scanSnapshot()
	}
	// An alternate index or work tree can give a different answer for this root.
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS"} {
		if _, ok := os.LookupEnv(key); ok {
			return h.scanSnapshot()
		}
	}
	base := filepath.Join(h.inst.Root, SessionDir, ".pre-bash")
	seen, err := os.ReadFile(base + ".epoch") //nolint:gosec // G304: engine-owned path under SessionDir
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return h.scanSnapshot()
	}
	return h.batchSnapshot(base, seen)
}

func (h *handler) batchSnapshot(base string, seen []byte) ([]byte, error) {
	// After the leader publishes its epoch and before it writes data,
	// a new arrival cannot reuse that walk. Try once in case the leader
	// died, so the next caller can still repair the missing snapshot.
	wait := 2 * time.Second
	if len(seen) > 0 {
		if _, err := os.Stat(base + ".data"); errors.Is(err, os.ErrNotExist) {
			wait = 0
		}
	}
	lock, err := fsutil.LockWait(base+".lock", wait)
	if err != nil {
		return h.scanSnapshot()
	}
	defer func() { _ = lock.Unlock() }()

	// The epoch is sampled BEFORE waiting and changed BEFORE starting Git.
	// Arrivals during the walk must take a later snapshot.
	epoch, data := base+".epoch", base+".data"
	current, err := os.ReadFile(epoch) //nolint:gosec // G304: engine-owned path under SessionDir
	if err == nil && !bytes.Equal(seen, current) {
		if b, err := os.ReadFile(data); err == nil { //nolint:gosec // G304: engine-owned snapshot
			return b, nil
		}
	}

	// Allow sibling processes to finish starting. Unlink before changing
	// epoch so a crash or failed walk can never publish the previous result.
	time.Sleep(75 * time.Millisecond)
	if err := os.Remove(data); err != nil && !errors.Is(err, os.ErrNotExist) {
		return h.scanSnapshot()
	}
	if fsutil.WriteAtomic(epoch, []byte(rand.Text()), 0o600) != nil {
		return h.scanSnapshot()
	}
	b, err := h.scanSnapshot()
	if err == nil {
		// Failed publication costs a rescan. The prior generation is gone.
		_ = fsutil.WriteAtomic(data, b, 0o600)
	}
	return b, err
}

func (h *handler) scanSnapshot() ([]byte, error) {
	snap, err := snapshot(h.ctx, h.inst.Root)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("marshal pre-bash snapshot: %w", err)
	}
	return data, nil
}
