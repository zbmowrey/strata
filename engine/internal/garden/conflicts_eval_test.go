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
// the topic-similar non-contradictions). The review- pairs are the 40 of know's
// ERG-1732, half of them synonyms or non-contradictions chosen to be hard; they are
// counted apart, against the rule's own figures when they were added.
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
	var planted, review conflictTally
	for _, p := range fx.Pairs {
		func() {
			n := &planted
			if strings.HasPrefix(p.Name, "review-") {
				n = &review
			}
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
				n.pos++
				if planned {
					n.posHit++
				} else {
					t.Logf("missed planted contradiction %s (%s)", p.Name, p.Shape)
				}
				return
			}
			n.neg++
			if planned {
				n.negHit++
				t.Logf("planned non-contradiction %s (%s): %v", p.Name, p.Shape, r.plan.Tasks[0].Evidence)
			}
		}()
	}
	t.Logf("planned: planted %+v, review %+v", planted, review)
	if planted.posHit*10 < planted.pos*9 {
		t.Errorf("recall %d/%d is under the 90%% target", planted.posHit, planted.pos)
	}
	if planted.negHit*5 > planted.neg {
		t.Errorf("%d/%d non-contradictions planned, over the 20%% target", planted.negHit, planted.neg)
	}
	if review.posHit < 10 || review.negHit > 6 {
		t.Errorf("review pairs: %d/%d contradictions (want at least 10), %d/%d non-contradictions (want at most 6)", review.posHit, review.pos, review.negHit, review.neg)
	}
}

// conflictTally counts the pairs of a fixture and those the garden plans.
type conflictTally struct{ pos, posHit, neg, negHit int }
