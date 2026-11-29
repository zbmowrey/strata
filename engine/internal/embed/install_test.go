package embed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func pin(name, content string) File {
	s := sha256.Sum256([]byte(content))
	return File{Name: name, Size: int64(len(content)), SHA256: hex.EncodeToString(s[:])}
}

var testFiles = map[string]string{"a.bin": "weights-weights", "b.txt": "vocab"}

func testPins() []File {
	return []File{pin("a.bin", testFiles["a.bin"]), pin("b.txt", testFiles["b.txt"])}
}

func TestInstallDownloadsVerifiesAndIsIdempotent(t *testing.T) {
	t.Parallel()
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		body, ok := testFiles[strings.TrimPrefix(r.URL.Path, "/rev/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "models", "m")
	var log bytes.Buffer
	in := &Installer{Dir: dir, BaseURL: srv.URL + "/rev", Files: testPins(), Log: &log, Client: srv.Client()}
	got, err := in.Install(context.Background())
	if err != nil || !slices.Equal(got, []string{"a.bin", "b.txt"}) {
		t.Fatalf("install: %v %v", got, err)
	}
	if !strings.Contains(log.String(), "a.bin (15 B) ← "+srv.URL+"/rev/a.bin") {
		t.Fatalf("log: %q", log.String())
	}
	if st := Stat(dir, testPins()); !st.Installed || st.Bytes != 20 || st.Model != ModelID {
		t.Fatalf("stat: %+v", st)
	}
	if err := Verify(dir, testPins()); err != nil {
		t.Fatal(err)
	}
	got, err = in.Install(context.Background())
	if err != nil || len(got) != 0 || hits != 2 {
		t.Fatalf("second install fetched %v (hits %d, %v)", got, hits, err)
	}
	// A corrupted file is replaced on the next install.
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("VOCAB"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Verify(dir, testPins()) == nil {
		t.Fatal("corruption not detected")
	}
	if got, err = in.Install(context.Background()); err != nil || !slices.Equal(got, []string{"b.txt"}) {
		t.Fatalf("repair: %v %v", got, err)
	}
}

func TestInstallRejectsBadDownloads(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "a.bin") {
			_, _ = w.Write([]byte("tampered-weight"))
			return
		}
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()
	dir := t.TempDir()
	in := &Installer{Dir: dir, BaseURL: srv.URL, Files: testPins()[:1], Client: srv.Client()}
	if _, err := in.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("tampered file: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left files behind: %v", entries)
	}
	in.Files = testPins()[1:]
	if _, err := in.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("404: %v", err)
	}
	in.Files = []File{{Name: "a.bin", Size: 3, SHA256: "x"}}
	if _, err := in.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatalf("oversized: %v", err)
	}
	in.BaseURL = "http://127.0.0.1:1"
	if _, err := in.Install(context.Background()); err == nil {
		t.Fatal("unreachable server accepted")
	}
}

func TestInstallFromLocalDir(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	for n, c := range testFiles {
		if err := os.WriteFile(filepath.Join(src, n), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "m")
	in := &Installer{Dir: dir, From: src, Files: testPins()}
	if got, err := in.Install(context.Background()); err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	in.From = t.TempDir()
	in.Files = append(testPins(), pin("c.txt", "x"))
	if _, err := in.Install(context.Background()); err == nil {
		t.Fatal("missing source file accepted")
	}
}

func TestRemove(t *testing.T) {
	t.Parallel()
	if ok, err := Remove(filepath.Join(t.TempDir(), "none"), testPins()); ok || err != nil {
		t.Fatalf("absent: %v %v", ok, err)
	}
	dir := t.TempDir()
	for _, n := range []string{"a.bin", ".b.txt.partial-123"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := Remove(dir, testPins()); !ok || err != nil {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("dir kept")
	}
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "thesis.docx"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(dir, testPins()); err == nil {
		t.Fatal("removed a directory with foreign files")
	}
}

func TestDefaultDirAndPins(t *testing.T) { //nolint:paralleltest // sets environment variables
	t.Setenv(DirEnv, "")
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	if d, _ := DefaultDir(); d != filepath.Join(cache, "strata", "models", ModelID) {
		t.Fatal(d)
	}
	t.Setenv(DirEnv, "/m")
	if d, _ := DefaultDir(); d != "/m" {
		t.Fatal(d)
	}
	if TotalSize(Files) != 133698921 || !strings.Contains(BaseURL, Revision) {
		t.Fatalf("pins changed: %d %s", TotalSize(Files), BaseURL)
	}
	for _, c := range []struct {
		n    int64
		want string
	}{{12, "12 B"}, {2048, "2.0 KB"}, {133698921, "133.7 MB"}} {
		if got := HumanBytes(c.n); got != c.want {
			t.Errorf("HumanBytes(%d) = %s", c.n, got)
		}
	}
}
