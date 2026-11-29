package garden

import (
	"time"

	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

// Shard statuses the retirement analyses read.
const (
	statusDraft      = "draft"
	statusDeprecated = "deprecated"
	statusSuperseded = "superseded"
)

// retire raises the retirement tasks (docs/spec/14 §6, D-037): shards past
// their expires date and long-superseded shards are archived — user-stated
// ones too, since archiving is reversible and the digest lists them — and
// drafts and deprecations left for more than aging_days become questions.
func (r *run) retire() error {
	g := r.inst.Config.Garden
	for _, rec := range r.data.recs {
		if rec.Kind != kindShard || rec.Status == "archived" {
			continue
		}
		ev := map[string]any{evPath: rec.Src, "status": rec.Status, "trust": rec.Trust}
		if exp, ok := rec.Meta[schema.KeyExpires].(string); ok && rec.Status != statusSuperseded && expired(exp, r.today) {
			ev["expires"] = exp
			r.add(newTask(ArchiveExpired, Low, archiveAction(rec, "its claim lapsed on "+exp), []string{rec.ID}, ev))
			continue
		}
		switch rec.Status {
		case statusSuperseded:
			if since, ok := r.olderThan(rec.Updated, g.SupersededGraceDays); ok {
				ev["since"], ev["grace_days"], ev["superseded_by"] = since, g.SupersededGraceDays, rec.Meta["superseded_by"]
				r.add(newTask(ArchiveSuperseded, Low, archiveAction(rec, "superseded since "+since), []string{rec.ID}, ev))
			}
		case statusDraft, statusDeprecated:
			if since, ok := r.olderThan(rec.Updated, g.AgingDays); ok {
				ev["since"], ev["aging_days"] = since, g.AgingDays
				typ, action := AgingDraft, "ask the owner: finish the draft (status active), or archive it"
				if rec.Status == statusDeprecated {
					typ, action = AgingDeprecated, "ask the owner: archive it, or supersede it with its replacement (`strata supersede`)"
				}
				r.add(newTask(typ, Question, action, []string{rec.ID}, ev))
			}
		default:
		}
	}
	return nil
}

func archiveAction(rec *index.Record, why string) string {
	action := "`strata archive " + rec.ID + "` (" + why + "; never delete)"
	if rec.Trust == trustUserStated {
		action += "; user-stated: archive it anyway and list it in the digest (D-037)"
	}
	return action
}

// expired reports whether an expires date (YYYY-MM-DD) lies before today.
func expired(expires string, today time.Time) bool {
	t, err := time.Parse(time.DateOnly, dateOnly(expires))
	return err == nil && dayOf(today).After(t)
}

// olderThan reports whether date lies more than days before today; an
// undated or unparsable value is never old enough (retirement acts only on
// evidence).
func (r *run) olderThan(date string, days int) (string, bool) {
	since := dateOnly(date)
	t, err := time.Parse(time.DateOnly, since)
	if err != nil {
		return "", false
	}
	return since, dayOf(r.today).After(t.AddDate(0, 0, days))
}
