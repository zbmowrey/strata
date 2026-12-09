package srcref

import (
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/zeebo/xxh3"
)

// HashPrefix names the algorithm of a source's `hash` value: XXH3-64 over
// the file's raw bytes, as 16 lowercase hex digits. It detects change; it
// is not a security digest.
const HashPrefix = "xxh3:"

var hashRE = regexp.MustCompile(`^xxh3:[0-9a-f]{16}$`)

// ValidHash reports whether s is a well-formed source hash.
func ValidHash(s string) bool { return hashRE.MatchString(s) }

// HashBytes returns the source hash of b.
func HashBytes(b []byte) string { return fmt.Sprintf("%s%016x", HashPrefix, xxh3.Hash(b)) }

// HashFile returns the source hash of the file at path.
func HashFile(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a path cited by a shard's own sources; read-only
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	h := xxh3.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return fmt.Sprintf("%s%016x", HashPrefix, h.Sum64()), nil
}
