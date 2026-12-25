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
	case Hub, Inbox, Question:
		// These reach nothing.
	}
	return false, false
}

// SoleShardExempt reports whether `link/orphan` and `fix-orphan` exempt a
// live public shard because it is the only one in its tier: liveShards counts
// the tier's live (active or draft, unarchived) public shards, the shard
// itself included. With no other shard to link from, a fresh instance's first
// shard could never be reachable (docs/spec/14-write-time-knowledge.md §2,
// note 44). The exemption ends when a second shard exists.
func SoleShardExempt(liveShards int) bool { return liveShards <= 1 }
