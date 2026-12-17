package triageplan

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// hardError is err when it has to stop Prepare: only the job's own context
// ending. Anything else from a hint source is dropped.
func hardError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

// maxSearchWords keeps the duplicate search to the words that most likely
// name the problem: a title's first distinctive words.
const maxSearchWords = 6

// searchStopwords are words that say nothing about which problem an issue
// is about: common English and the words every issue title uses. A search
// on "error" would match half of any tracker.
var searchStopwords = func() map[string]bool {
	out := map[string]bool{}
	for w := range strings.FieldsSeq(`the and for with from this that these those are was were been being has have had
		can cannot cant could would should will does doesn don didn isn wasn aren won shouldn couldn
		not when what why how which who where after before while into onto out about but all any some
		too very also only just its our your you they them there then than get gets got use using used
		bug bugs issue issues error errors problem problems fail fails failed failing failure
		broken work works working wrong unable possible please`) {
		out[w] = true
	}
	return out
}()

// searchWords are the words of an issue title worth searching for other
// issues with: lower case, split at anything but letters and digits, at
// least three characters, no stopwords, first seen first, each once.
func searchWords(title string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if utf8.RuneCountInString(w) < 3 || searchStopwords[w] || slices.Contains(out, w) {
			continue
		}
		out = append(out, w)
		if len(out) == maxSearchWords {
			break
		}
	}
	return out
}

// duplicateHints merges the duplicate candidates: search matches first, in
// the forge's order (best first), then the newest open issues, without the
// subject and without repeats. featurekit cuts the list from its end, so
// the oldest open issues go before any match.
func duplicateHints(subject int, matches, recent []forge.Issue) []featurekit.IssueRef {
	var out []featurekit.IssueRef
	seen := map[int]bool{subject: true}
	for _, list := range [][]forge.Issue{matches, recent} {
		for _, is := range list {
			if seen[is.Number] {
				continue
			}
			seen[is.Number] = true
			out = append(out, featurekit.IssueRef{Number: is.Number, Title: is.Title, Closed: is.State == forge.StateClosed})
		}
	}
	return out
}

// labelState is what the event window says about one label on one issue.
type labelState struct {
	issue int
	label string // the repository's spelling
	title string
	on    bool
	// byPerson is true when the last change was made by a person, not the
	// bot.
	byPerson bool
	// botAdded is true once the bot added the label in the window;
	// corrected once a person removed it after that.
	botAdded, corrected bool
	// seq is the position of the last change, oldest first.
	seq int
}

// labelHistory derives the triage examples and corrections from the
// newest label changes (events newest first, as the forge lists them).
// Only the net state in the window counts: a label a person added and
// later removed is no example, a label the bot set, a person removed and
// someone put back is no correction. Examples are issues with the eligible
// labels people gave them, ordered by their newest such change; corrections
// are eligible labels the bot added and a person removed, newest first.
// The subject itself is left out of both: its own labels are the question.
func labelHistory(events []forge.LabelEvent, subject int, self string, eligible map[string]forge.Label) ([]featurekit.LabelExample, []featurekit.LabelCorrection) {
	type key struct {
		issue int
		label string
	}
	states := map[key]*labelState{}
	titles := map[int]string{}
	for i, ev := range slices.Backward(events) {
		seq := len(events) - 1 - i
		k := key{ev.Issue, strings.ToLower(strings.TrimSpace(ev.Label))}
		lb, ok := eligible[k.label]
		if ev.Issue == subject || !ok {
			continue
		}
		if ev.Title != "" {
			titles[ev.Issue] = ev.Title
		}
		st := states[k]
		if st == nil {
			st = &labelState{issue: ev.Issue, label: lb.Name}
			states[k] = st
		}
		// A deleted account has no actor: neither the bot nor a person we
		// can learn from.
		bot := ev.Actor != "" && strings.EqualFold(ev.Actor, self)
		person := ev.Actor != "" && !bot
		st.on, st.byPerson, st.seq = ev.Added, person, seq
		switch {
		case ev.Added && bot:
			st.botAdded, st.corrected = true, false
		case !ev.Added && person && st.botAdded:
			st.corrected = true
		}
	}

	all := make([]*labelState, 0, len(states))
	for _, st := range states {
		st.title = titles[st.issue]
		all = append(all, st)
	}
	// Newest first; the sequence numbers are distinct, so the order is too.
	slices.SortFunc(all, func(a, b *labelState) int { return cmp.Compare(b.seq, a.seq) })

	examples := []featurekit.LabelExample{}
	at := map[int]int{} // issue -> index in examples
	corrections := []featurekit.LabelCorrection{}
	for _, st := range all {
		switch {
		case st.on && st.byPerson:
			i, ok := at[st.issue]
			if !ok {
				if len(examples) == featurekit.MaxTriageExamples {
					continue
				}
				i = len(examples)
				at[st.issue] = i
				examples = append(examples, featurekit.LabelExample{Number: st.issue, Title: st.title, Labels: []string{}})
			}
			examples[i].Labels = append(examples[i].Labels, st.label)
		case !st.on && st.corrected && len(corrections) < featurekit.MaxTriageCorrections:
			corrections = append(corrections, featurekit.LabelCorrection{Number: st.issue, Title: st.title, Label: st.label})
		}
	}
	return examples, corrections
}
