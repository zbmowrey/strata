package knowledge

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

// CaptureInput is a low-friction capture into the inbox.
type CaptureInput struct {
	Text    string
	Type    string
	Source  string // kind:ref
	Project string
	Shard   string // for --type correction: the shard being corrected
	Session string
	Tags    []string
}

// Capture writes _inbox/<YYYYMMDD-HHMMSS>-<slug>.md and returns its path.
// A correction naming a shard increments that shard's occurrences.
func (s *Store) Capture(in CaptureInput) (string, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return "", fail.New(fail.Usage, `strata capture "<what, why, evidence>"`, "nothing to capture")
	}
	if in.Type == "" {
		in.Type = "fact"
	}
	if !contains(schema.Types, in.Type) {
		return "", fail.New(fail.Usage, "types: "+strings.Join(schema.Types, ", "), "unknown type %q", in.Type)
	}
	sources, err := captureSources(in.Source)
	if err != nil {
		return "", err
	}
	lock, err := s.lockInbox()
	if err != nil {
		return "", err
	}
	defer func() { _ = lock.Unlock() }()
	target, err := s.correctionTarget(in)
	if err != nil {
		return "", err
	}
	project := in.Project
	if project == "" {
		project = "_adhoc"
	}
	now := s.now()
	var b strings.Builder
	b.WriteString("---\ntype: " + in.Type + "\ncaptured: " + now.Format("2006-01-02T15:04:05Z07:00") + "\n")
	b.WriteString("session: " + Value(in.Session) + "\nproject: " + Value(project) + "\n")
	if len(in.Tags) > 0 {
		b.WriteString("tags: " + Value(in.Tags) + "\n")
	}
	if in.Shard != "" {
		b.WriteString("shard: " + Value(in.Shard) + "\n")
	}
	b.WriteString("sources: " + sources + "\n---\n" + text + "\n")
	base := now.Format("20060102-150405") + "-" + Slugify(text, 40)
	rel, err := s.createInbox(base, []byte(b.String()))
	if err != nil {
		return "", err
	}
	if target != "" {
		if err := s.bumpOccurrences(target); err != nil {
			return rel, fmt.Errorf("capture saved at %s but updating occurrences failed: %w", rel, err)
		}
		_ = s.tel.Emit("correction", map[string]any{"shard_id": in.Shard})
	}
	_ = s.tel.Emit("capture", map[string]any{"kind": "inbox", "type": in.Type, "project": project})
	return rel, nil
}

func (s *Store) correctionTarget(in CaptureInput) (string, error) {
	if in.Shard == "" {
		return "", nil
	}
	if in.Type != "correction" {
		return "", fail.New(fail.Usage, "use --shard with --type correction", "--shard only applies to corrections")
	}
	if err := validID(in.Shard); err != nil {
		return "", err
	}
	f, err := s.findShard(in.Shard)
	return f.Rel, err
}

func (s *Store) createInbox(base string, data []byte) (string, error) {
	dir := path.Join(s.layout.Knowledge, "_inbox")
	// Publish a complete file without replacing an existing directory entry.
	// Reuse the same staged bytes across suffix retries.
	tmp, err := fsutil.Stage(s.abs(path.Join(dir, "capture")), data, 0o644)
	if err != nil {
		return "", fmt.Errorf("capture: %w", err)
	}
	defer func() {
		if tmp != "" {
			_ = os.Remove(tmp)
		}
	}()
	for i := 1; i < 1000; i++ {
		name := base
		if i > 1 {
			name += "-" + strconv.Itoa(i)
		}
		rel := path.Join(dir, name+".md")
		err := fsutil.Publish(tmp, s.abs(rel))
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("capture: %w", err)
		}
		tmp = ""
		return rel, nil
	}
	return "", fmt.Errorf("capture: too many captures named %s", base)
}

// captureSources renders --source kind:ref as a sources list.
func captureSources(src string) (string, error) {
	if src == "" {
		return "[]", nil
	}
	kind, ref, ok := strings.Cut(src, ":")
	if !ok || ref == "" || !contains(schema.SourceKind, kind) {
		return "", fail.New(fail.Usage, "use --source kind:ref with kind in "+strings.Join(schema.SourceKind, ", "), "bad --source %q", src)
	}
	return "[{ kind: " + kind + ", ref: " + Value(ref) + " }]", nil
}

// bumpOccurrences increments a shard's occurrences counter.
func (s *Store) bumpOccurrences(rel string) error {
	_, err := s.edit(rel, func(raw []byte) ([]byte, error) {
		m, err := metaOf(raw)
		if err != nil {
			return nil, err
		}
		n, _ := strconv.Atoi(m.String("occurrences"))
		return SetKey(raw, "occurrences", strconv.Itoa(n+1))
	})
	return err
}
