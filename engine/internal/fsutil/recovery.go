package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	captureTemp = ".capture.tmp-"
	claimMarker = ".md.claim-"
)

// parseInboxClaim distinguishes recoverable claims from lookalikes lint must
// still report. CreateTemp writes a canonical decimal uint32 in place of '*'.
func parseInboxClaim(name string) (base string, candidate bool) {
	marker := strings.LastIndex(name, claimMarker)
	if marker < 0 || !strings.HasPrefix(name, ".") {
		return "", false
	}
	if marker <= 1 || name[1] == '.' {
		return "", true
	}
	suffix := name[marker+len(claimMarker):]
	nonce, err := strconv.ParseUint(suffix, 10, 32)
	if err != nil || strconv.FormatUint(nonce, 10) != suffix {
		return "", true
	}
	return name[1:marker], true
}

// InboxRemnants lists hidden recovery files skipped by the corpus walk.
func InboxRemnants(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		name := e.Name()
		_, claim := parseInboxClaim(name)
		if strings.HasPrefix(name, captureTemp) || claim {
			names = append(names, name)
		}
	}
	return names
}

// RecoverInbox runs only under the knowledge lock. Leave ambiguous or
// inaccessible files in place for lint. A claim may contain an editor's
// only copy, even when its previous name is already occupied.
func RecoverInbox(dir string) {
	for _, name := range InboxRemnants(dir) {
		src := filepath.Join(dir, name)
		info, err := os.Lstat(src)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if strings.HasPrefix(name, captureTemp) {
			removePublishedAlias(dir, src, info)
			continue
		}
		base, _ := parseInboxClaim(name)
		if base == "" || info.Size() == 0 || removePublishedAlias(dir, src, info) {
			continue
		}
		for n := 1; ; n++ {
			dst := base
			if n > 1 {
				dst += "-" + strconv.Itoa(n)
			}
			if err := Publish(src, filepath.Join(dir, dst+".md")); !errors.Is(err, os.ErrExist) {
				break
			}
		}
	}
}

// removePublishedAlias reports whether a visible inbox item already names
// this file. A failed unlink leaves the hidden name for lint and a later retry.
func removePublishedAlias(dir, src string, info os.FileInfo) bool {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		published, err := e.Info()
		if err == nil && published.Mode().IsRegular() && os.SameFile(info, published) {
			_ = os.Remove(src)
			return true
		}
	}
	return false
}
