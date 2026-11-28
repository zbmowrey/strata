package corpus

// ShardRefKey is the frontmatter list by which a playbook, a project's
// project.md and a script manifest name the shards they rest on
// (docs/spec/04-scriptorium.md §3, 05-projects.md §3).
const ShardRefKey = "shards"

// Reach reports which links of a document make a shard reachable, as
// `link/orphan` (strata-lint) and the gardener's `fix-orphan` both count them
// (docs/spec/06-gates.md §2.2, D-016): wikilinks from shards, playbooks and
// project files, and the ShardRefKey list of playbooks, project.md files
// (role "project") and script manifests. Hubs, inbox items and questions
// reach nothing; other frontmatter references (supersedes, superseded_by,
// compatible_with, distinct_from) never count. Callers skip archived sources.
func Reach(kind Kind, role string) (wikilinks, shardRefs bool) {
	switch kind {
	case Shard:
		return true, false
	case Playbook:
		return true, true
	case Project:
		return true, role == "project"
	case Script:
		return false, true
	default:
		return false, false
	}
}
