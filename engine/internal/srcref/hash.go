package srcref

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zeebo/xxh3"

	"github.com/zbmowrey/strata/engine/internal/doc"
)

// HashPrefix names the algorithm of a source's `hash` value: XXH3-64, as 16
// lowercase hex digits, over the cited file's claim content (see Body). It
// detects change; it is not a security digest.
const HashPrefix = "xxh3:"

var hashRE = regexp.MustCompile(`^xxh3:[0-9a-f]{16}$`)

// bodyExts are the markdown file names whose leading YAML frontmatter is
// metadata rather than claims.
var bodyExts = map[string]bool{".md": true, ".markdown": true, ".mdx": true}

// ValidHash reports whether s is a well-formed source hash.
func ValidHash(s string) bool { return hashRE.MatchString(s) }

// HashBytes returns the XXH3-64 hash of b in source-hash form.
func HashBytes(b []byte) string { return fmt.Sprintf("%s%016x", HashPrefix, xxh3.Hash(b)) }

// Body returns the part of a cited file that a claim can rest on. For a
// markdown file (by name: .md, .markdown, .mdx) that opens with a YAML
// frontmatter block it is the bytes after the block: tooling rewrites
// frontmatter (key order, verified_at, tags, a stamped source hash) without
// changing a claim, and such a rewrite is not drift. Any other file, and
// markdown without frontmatter, is taken whole.
func Body(name string, raw []byte) []byte {
	if !bodyExts[strings.ToLower(filepath.Ext(name))] {
		return raw
	}
	d, _ := doc.Parse(name, raw) // a YAML error still leaves the body split
	if d == nil || d.Frontmatter == nil {
		return raw
	}
	return d.Body()
}

// HashContent returns the source hash of a cited file named name whose
// content is raw: HashBytes of its Body.
func HashContent(name string, raw []byte) string { return HashBytes(Body(name, raw)) }

// HashFile returns the source hash (HashContent) of the file at path.
func HashFile(path string) (string, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: a path cited by a shard's own sources; read-only
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return HashContent(path, raw), nil
}

// HashFileBoth returns the source hash of the file at path and the hash of
// its raw bytes (equal unless Body drops a frontmatter block). Hashes
// recorded before v0.1.42 cover the raw bytes, so a source matches either.
func HashFileBoth(path string) (hash, full string, err error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: a path cited by a shard's own sources; read-only
	if err != nil {
		return "", "", fmt.Errorf("hash %s: %w", path, err)
	}
	return HashContent(path, raw), HashBytes(raw), nil
}
