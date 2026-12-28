package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const captureTemp = ".capture.tmp-"

// InboxRemnants lists hidden recovery files skipped by the corpus walk.
func InboxRemnants(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, captureTemp) || (strings.HasPrefix(name, ".") && strings.Contains(name, ".md.claim-")) {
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
			removePublishedTemp(dir, src, info)
			continue
		}
		base, _, _ := strings.Cut(name[1:], ".md.claim-")
		if info.Size() == 0 || base == "" || strings.HasPrefix(base, ".") {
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

func removePublishedTemp(dir, src string, info os.FileInfo) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		published, err := e.Info()
		if err == nil && published.Mode().IsRegular() && os.SameFile(info, published) {
			_ = os.Remove(src)
			return
		}
	}
}
