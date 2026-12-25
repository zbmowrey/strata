package knowledge

import (
	"os"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/fail"
)

// Frontmatter keys of an answer the owner typed (docs/spec/02 §8.2).
const (
	KeyAnsweredBy = "answered_by"
	KeyAllowsEdit = "allows_edit"
	// ByOwner is the answered_by value only AnswerAsOwner writes.
	ByOwner = "owner"
)

const (
	statusOpen     = "open"
	statusAnswered = "answered"
)

// agentEnv are variables coding agents set for the commands they start.
var agentEnv = []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID", "CODEX_THREAD_ID", "CODEX_SANDBOX"}

// AgentSession names the variable that shows this process was started by a
// coding agent ("" if none).
func AgentSession() string {
	for _, k := range agentEnv {
		if os.Getenv(k) != "" {
			return k
		}
	}
	return ""
}

// AnswerAsOwner records the owner's own words as the answer to an open
// question, below any text already there. With allow, agents may change the documents the question names
// under blocking until it is applied. The caller has checked that a person
// is typing.
func (s *Store) AnswerAsOwner(id, answer string, allow bool) (string, error) {
	rel := s.questionPath(id)
	q, err := s.loadQuestion(rel)
	if err != nil {
		return "", fail.Wrap(fail.Partial, "list questions with `strata questions list`", err)
	}
	if q.Status != statusOpen {
		return "", fail.New(fail.Usage, "ask a new question", "question %s is %s, not open", id, q.Status)
	}
	if answer = strings.TrimSpace(answer); answer == "" {
		return "", fail.New(fail.Usage, "type an answer", "empty answer")
	}
	allows := "false"
	if allow {
		allows = "true"
	}
	if _, err := s.edit(rel, func(b []byte) ([]byte, error) {
		d, _ := doc.Parse(rel, b)
		h, ok := d.Section("Answer")
		if !ok {
			return nil, fail.New(fail.Usage, "add an `## Answer` section to "+rel, "question %s has no Answer section", id)
		}
		text := strings.TrimSpace(answerText(d) + "\n\n" + answer) // text already there stays
		next := slices.Concat(d.Raw[:h.Start], []byte("## Answer\n"+text+"\n"), d.Raw[h.End:])
		return setKeys(next, [2]string{keyStatus, statusAnswered}, [2]string{"answered", s.today()},
			[2]string{KeyAnsweredBy, ByOwner}, [2]string{KeyAllowsEdit, allows})
	}); err != nil {
		return "", err
	}
	return rel, nil
}

// OwnerAllows returns the id of a question the owner answered with leave to
// change a document it names under blocking, by any of names (an id or an
// instance-relative path). Applying the question ends the leave.
func (s *Store) OwnerAllows(names ...string) (string, bool, error) {
	qs, err := s.Questions(true)
	if err != nil {
		return "", false, err
	}
	for _, q := range qs {
		if q.Status == statusAnswered && q.AnsweredBy == ByOwner && q.AllowsEdit &&
			slices.ContainsFunc(names, func(n string) bool { return n != "" && slices.Contains(q.Blocking, n) }) {
			return q.ID, true, nil
		}
	}
	return "", false, nil
}
