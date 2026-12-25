package cli

import (
	"os"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/search"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

// tel returns the telemetry writer for inst (events never fail a command).
func (a *app) tel(inst *config.Instance) *telemetry.Writer {
	return telemetry.New(inst, a.now)
}

// topIDs is how many listed ids a search event keeps as top_ids; the rest
// (up to telemetry.MoreIDsMax) go to more_ids, so a show of any listed hit
// can be joined to the search with its rank.
const topIDs = 5

// QIDEnv names the search a show belongs to when --q is not given.
const QIDEnv = "STRATA_QID"

// emitSearch records a search event (docs/spec/01-architecture.md §8) and
// sets res.QID, the query id the listing prints ("" with telemetry off).
func (a *app) emitSearch(inst *config.Instance, raw string, q search.Query, res *search.Result) {
	top := make([]string, 0, topIDs)
	more := []string{}
	for i, h := range res.Hits {
		switch {
		case i < topIDs:
			top = append(top, h.ID)
		case i < topIDs+telemetry.MoreIDsMax:
			more = append(more, h.ID)
		}
	}
	filters := make([]string, 0, len(q.Filters))
	for _, f := range q.Filters {
		filters = append(filters, f.Key+":"+f.Value)
	}
	tel := a.tel(inst)
	if tel.Enabled() {
		res.QID = telemetry.QID(a.now(), raw)
	}
	fields := map[string]any{"filters": filters, "n_results": res.Total, "top_ids": top, "zero": len(res.Hits) == 0, "ms": res.MS, "qid": res.QID}
	if len(more) > 0 {
		fields["more_ids"] = more
	}
	if len(res.Also) > 0 {
		fields["n_also"] = len(res.Also)
	}
	if len(res.Groups) > 0 {
		stores := make([]string, 0, len(res.Groups))
		for _, g := range res.Groups {
			stores = append(stores, g.Name)
		}
		fields["modules"] = stores
	}
	if inst.Config.Telemetry.StoreQueries {
		fields["query"] = raw
		if len(res.Also) > 0 {
			fields["also"] = res.Also
		}
	}
	_ = tel.Emit("search", fields)
	_ = telemetry.RememberSearch(inst, tel.Session(), a.now(), res.QID, top, more)
}

// emitShow records a show event, joined to the search that listed each id:
// the one named by --q or STRATA_QID, else the session's latest search that
// listed it (telemetry.Join).
func (a *app) emitShow(inst *config.Instance, res *search.ShowResult, qid string) {
	ids := make([]string, 0, len(res.Docs))
	n := 0
	for _, d := range res.Docs {
		if !d.Linked {
			ids = append(ids, d.ID)
		}
		n += len(d.Content)
	}
	missing := make([]string, 0, len(res.Missing))
	for _, m := range res.Missing {
		missing = append(missing, m.ID)
	}
	tel := a.tel(inst)
	fields := map[string]any{"ids": ids, "missing": missing, "bytes": n}
	how := telemetry.HowFlag
	if qid == "" {
		qid, how = os.Getenv(QIDEnv), telemetry.HowEnv
	}
	if from := telemetry.Join(inst, tel.Session(), ids, qid, how, a.now()); len(from) > 0 {
		fields["from"] = from
	}
	_ = tel.Emit("show", fields)
}
