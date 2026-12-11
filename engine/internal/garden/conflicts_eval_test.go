package garden

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// conflictFixture is testdata/conflicts.json: planted contradictions and
// topic-similar pairs that do not contradict, each pair in its own topic so
// pairs never meet each other.
type conflictFixture struct {
	Pairs []struct {
		Name          string   `json:"name"`
		Shape         string   `json:"shape"`
		Topic         string   `json:"topic"`
		Tags          []string `json:"tags"`
		Contradiction bool     `json:"contradiction"`
		A             fixShard `json:"a"`
		B             fixShard `json:"b"`
	} `json:"pairs"`
}

type fixShard struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Type    string `json:"type"`
	Body    string `json:"body"`
}

func (s fixShard) record(id, topic string, tags []string) *index.Record {
	domain, sub, _ := strings.Cut(topic, "/")
	return &index.Record{ID: id, Kind: kindShard, Domain: domain, Topic: sub, Type: s.Type, Status: "active", Title: s.Title, Summary: s.Summary, Body: s.Body, Tags: tags}
}

// TestConflictFixture is the planted-contradiction evaluation (pre-set
// targets: at least 90% of planted contradictions planned, at most 20% of
// the topic-similar non-contradictions).
func TestConflictFixture(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/conflicts.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx conflictFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	var pos, posHit, neg, negHit int
	for _, p := range fx.Pairs {
		func() {
			// A per-pair topic keeps pairs from meeting each other.
			topic := p.Topic + "-" + p.Name
			cfg := config.Default()
			r := &run{inst: &config.Instance{Config: cfg}, plan: &Plan{}, data: &corpusData{shards: []*index.Record{
				p.A.record(p.Name+"-a", topic, p.Tags), p.B.record(p.Name+"-b", topic, p.Tags),
			}}}
			if err := r.conflicts(); err != nil {
				t.Fatal(err)
			}
			planned := len(r.plan.Tasks) > 0
			if p.Contradiction {
				pos++
				if planned {
					posHit++
				} else {
					t.Logf("missed planted contradiction %s (%s)", p.Name, p.Shape)
				}
				return
			}
			neg++
			if planned {
				negHit++
				t.Logf("planned non-contradiction %s (%s): %v", p.Name, p.Shape, r.plan.Tasks[0].Evidence)
			}
		}()
	}
	t.Logf("planted contradictions planned: %d/%d; non-contradictions planned: %d/%d", posHit, pos, negHit, neg)
	if posHit*10 < pos*9 {
		t.Errorf("recall %d/%d is under the 90%% target", posHit, pos)
	}
	if negHit*5 > neg {
		t.Errorf("%d/%d non-contradictions planned, over the 20%% target", negHit, neg)
	}
}
