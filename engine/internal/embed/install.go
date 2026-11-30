package embed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// File is one pinned model file.
type File struct {
	Name   string
	SHA256 string
	Size   int64
}

// Files are the pinned files of ModelID at Revision (sha256 verified on
// install). Total ≈ 133.7 MB, nearly all of it model.safetensors (fp32).
var Files = []File{
	{Name: "model.safetensors", Size: 133466304, SHA256: "3c9f31665447c8911517620762200d2245a2518d6e7208acc78cd9db317e21ad"},
	{Name: "config.json", Size: 743, SHA256: "094f8e891b932f2000c92cfc663bac4c62069f5d8af5b5278c4306aef3084750"},
	{Name: "vocab.txt", Size: 231508, SHA256: "07eced375cec144d27c900241f3e339478dec958f92fddbc551f295c992038a3"},
	{Name: "tokenizer_config.json", Size: 366, SHA256: "9261e7d79b44c8195c1cada2b453e55b00aeb81e907a6664974b4d7776172ab3"},
}

// BaseURL is where Files are downloaded from: <BaseURL>/<name>.
const BaseURL = "https://huggingface.co/" + Repo + "/resolve/" + Revision

// TotalSize is the byte size of Files.
func TotalSize(files []File) int64 {
	var n int64
	for _, f := range files {
		n += f.Size
	}
	return n
}

// DirEnv overrides the model directory (tests, unusual layouts).
const DirEnv = "STRATA_MODEL_DIR"

// DefaultDir is ${XDG_CACHE_HOME:-~/.cache}/strata/models/<ModelID>, or $STRATA_MODEL_DIR.
func DefaultDir() (string, error) {
	if d := os.Getenv(DirEnv); d != "" {
		return d, nil
	}
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("model dir: %w", err)
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "strata", "models", ModelID), nil
}

// Status describes an installation.
type Status struct {
	Dir       string   `json:"dir"`
	Model     string   `json:"model"`
	Missing   []string `json:"missing,omitempty"` // absent or wrong-sized files
	Bytes     int64    `json:"bytes"`
	Installed bool     `json:"installed"`
}

// Stat checks that every file is present with its pinned size (cheap: no
// hashing; Install verifies hashes).
func Stat(dir string, files []File) Status {
	st := Status{Dir: dir, Model: ModelID}
	for _, f := range files {
		fi, err := os.Stat(filepath.Join(dir, f.Name))
		if err != nil || fi.Size() != f.Size {
			st.Missing = append(st.Missing, f.Name)
			continue
		}
		st.Bytes += fi.Size()
	}
	st.Installed = len(st.Missing) == 0
	return st
}

// AnyPresent reports whether any of the files exists in dir, whatever its
// size: a partial or damaged install, as opposed to none at all.
func AnyPresent(dir string, files []File) bool {
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(dir, f.Name)); err == nil {
			return true
		}
	}
	return false
}

// Installer fetches and verifies the pinned files.
type Installer struct {
	Client  *http.Client // nil: http.DefaultClient
	Log     io.Writer    // progress lines (nil: none)
	Dir     string       // destination model directory
	From    string       // copy from this local directory instead of downloading
	BaseURL string       // "" = BaseURL
	Files   []File       // nil = Files
}

// Install makes Dir hold every file with its pinned sha256. Files already
// present and correct are kept (idempotent); each new file is written to a
// temporary name, verified, then renamed into place (atomic per file). It
// returns the names it fetched.
func (in *Installer) Install(ctx context.Context) ([]string, error) {
	files := in.Files
	if files == nil {
		files = Files
	}
	if err := os.MkdirAll(in.Dir, 0o750); err != nil {
		return nil, fmt.Errorf("model dir: %w", err)
	}
	var got []string
	for _, f := range files {
		dst := filepath.Join(in.Dir, f.Name)
		if verify(dst, f) == nil {
			continue
		}
		in.logf("%s (%s) ← %s\n", f.Name, HumanBytes(f.Size), in.source(f))
		if err := in.fetch(ctx, f, dst); err != nil {
			return got, err
		}
		got = append(got, f.Name)
	}
	return got, nil
}

func (in *Installer) source(f File) string {
	if in.From != "" {
		return filepath.Join(in.From, f.Name)
	}
	base := in.BaseURL
	if base == "" {
		base = BaseURL
	}
	return base + "/" + f.Name
}

func (in *Installer) logf(format string, args ...any) {
	if in.Log != nil {
		_, _ = fmt.Fprintf(in.Log, format, args...)
	}
}

// fetch streams one file into a temp file beside dst, verifies, renames.
func (in *Installer) fetch(ctx context.Context, f File, dst string) (err error) {
	src, err := in.open(ctx, f)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	tmp, err := os.CreateTemp(in.Dir, "."+f.Name+".partial-*")
	if err != nil {
		return fmt.Errorf("install %s: %w", f.Name, err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, f.Size+1))
	if err != nil {
		return fmt.Errorf("install %s: %w", f.Name, err)
	}
	if err := check(f, n, h.Sum(nil)); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("install %s: %w", f.Name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("install %s: %w", f.Name, err)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return fmt.Errorf("install %s: %w", f.Name, err)
	}
	return nil
}

// open returns the source stream for f.
func (in *Installer) open(ctx context.Context, f File) (io.ReadCloser, error) {
	if in.From != "" {
		r, err := os.Open(in.source(f))
		if err != nil {
			return nil, fmt.Errorf("install %s: %w", f.Name, err)
		}
		return r, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.source(f), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("install %s: %w", f.Name, err)
	}
	c := in.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req) //nolint:gosec // G107/G704: the URL is the pinned model location (or a test server)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", f.Name, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("download %s: HTTP %s", f.Name, resp.Status)
	}
	return resp.Body, nil
}

// verify hashes an installed file against its pin.
func verify(path string, f File) error {
	r, err := os.Open(path) //nolint:gosec // G304: a file in the model directory
	if err != nil {
		return fmt.Errorf("verify %s: %w", f.Name, err)
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, f.Size+1))
	if err != nil {
		return fmt.Errorf("verify %s: %w", f.Name, err)
	}
	return check(f, n, h.Sum(nil))
}

func check(f File, n int64, sum []byte) error {
	if n != f.Size {
		return fmt.Errorf("%s: size %d, want %d", f.Name, n, f.Size)
	}
	if got := hex.EncodeToString(sum); got != f.SHA256 {
		return fmt.Errorf("%s: sha256 %s, want %s (corrupt or tampered download)", f.Name, got, f.SHA256)
	}
	return nil
}

// Verify hashes every installed file (slow: reads ~134 MB).
func Verify(dir string, files []File) error {
	var errs []error
	for _, f := range files {
		if err := verify(filepath.Join(dir, f.Name), f); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Remove deletes the model directory. It refuses a directory that holds
// anything other than model files and install leftovers, so a mistaken
// $STRATA_MODEL_DIR cannot delete unrelated data.
func Remove(dir string, files []File) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("remove model: %w", err)
	}
	known := map[string]bool{}
	for _, f := range files {
		known[f.Name] = true
	}
	for _, e := range entries {
		if !known[e.Name()] && !isPartial(e.Name()) {
			return false, fmt.Errorf("remove model: %s holds %s, which is not a model file; remove it by hand", dir, e.Name())
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return false, fmt.Errorf("remove model: %w", err)
	}
	return true, nil
}

func isPartial(name string) bool {
	return strings.HasPrefix(name, ".") && strings.Contains(name, ".partial-")
}

// HumanBytes formats a byte count for messages.
func HumanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d B", n)
}
