package poller

import (
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// stateVersion is the poll_state format. A row with another version (or
// the schema default '{}', version 0) is treated as never polled.
const stateVersion = 1

// closedRetention is how long closed issues and pull requests stay in the
// state, so a reopen within it is told apart from an edit.
const closedRetention = 30 * 24 * time.Hour

// pollState is the poller's private document in repositories.poll_state.
// Times are unix milliseconds like the rest of the schema.
type pollState struct {
	Version int `json:"v"`
	// Baseline is when the repository was first polled. Items created
	// before it are history: they never produce "opened" events.
	Baseline int64         `json:"baseline"`
	Issues   issueStream   `json:"issues"`
	Pulls    pullStream    `json:"pulls"`
	Comments commentStream `json:"comments"`

	// raw is poll_state as loaded, so a poll that changed nothing does not
	// rewrite the document.
	raw string
}

type issueStream struct {
	Cursor int64             `json:"cursor"`
	ETag   string            `json:"etag,omitempty"`
	Seen   map[int]issueSeen `json:"seen,omitempty"`
	// Assignees is true once every entry of Seen either carries the
	// Assigned flag or is marked Legacy. A state saved before assignments
	// were tracked lacks it; markLegacy upgrades it in place.
	Assignees bool `json:"a,omitempty"`
}

type issueSeen struct {
	Updated int64 `json:"u"`
	Open    bool  `json:"o"`
	// Assigned is whether the bot (its login or handle) was among the
	// assignees.
	Assigned bool `json:"a,omitempty"`
	// Legacy marks an entry remembered before assignments were tracked:
	// its Assigned is unknown, so the next sighting only records it. The
	// entry loses the mark the first time it is written again.
	Legacy bool `json:"l,omitempty"`
}

// markLegacy upgrades a state saved before assignments were tracked. Its
// entries say nothing about the bot's assignment, and a false flag would
// read as "not assigned", so an issue the bot was assigned to long ago
// would fire on its next edit. Marking them (rather than bumping
// stateVersion, which would baseline the repository again and drop every
// event between the last poll and this one) keeps the cursors and costs
// one flag per entry until the issue changes or is pruned.
func (st *pollState) markLegacy() {
	if st.Issues.Assignees {
		return
	}
	for n, s := range st.Issues.Seen {
		s.Legacy = true
		st.Issues.Seen[n] = s
	}
	st.Issues.Assignees = true
}

type pullStream struct {
	Cursor int64            `json:"cursor"`
	ETag   string           `json:"etag,omitempty"`
	Seen   map[int]pullSeen `json:"seen,omitempty"`
}

type pullSeen struct {
	Updated   int64  `json:"u"`
	Open      bool   `json:"o"`
	Head      string `json:"h"`
	Draft     bool   `json:"d,omitempty"`
	Requested bool   `json:"r,omitempty"`
}

type commentStream struct {
	Cursor int64  `json:"cursor"`
	ETag   string `json:"etag,omitempty"`
	// LastID is the highest comment id looked at. Comment ids grow with
	// creation time, so anything at or below it is an edit, not new.
	LastID int64 `json:"last_id"`
}

// issueEvents diffs one listed issue against what the state remembers and
// returns the events it causes plus the state entry to keep. dup is true
// for the boundary item an inclusive cursor returns again. asked are the
// bot's login and handle, for EventIssueAssigned.
func issueEvents(st *pollState, repo forge.Repo, is forge.Issue, asked []string) (evs []forge.Event, seen issueSeen, dup bool) {
	open := is.State == forge.StateOpen
	seen = issueSeen{Updated: store.Millis(is.UpdatedAt), Open: open, Assigned: names(is.Assignees, asked)}
	prev, ok := st.Issues.Seen[is.Number]
	// A legacy entry differs from a fresh one by its marks alone; the
	// issue itself has not changed if its time and state have not.
	if ok && (prev == seen || prev.Legacy && prev.Updated == seen.Updated && prev.Open == seen.Open) {
		return nil, seen, true
	}
	if !ok && seen.Updated < st.Baseline {
		return nil, seen, false
	}
	var kind forge.EventKind
	isNew := store.Millis(is.CreatedAt) >= st.Baseline
	switch {
	case !ok && open && isNew:
		kind = forge.EventIssueOpened
	case !ok && open:
		kind = forge.EventIssueUpdated
	case !ok && isNew:
		// Opened and closed between two polls: nothing left to act on.
		return nil, seen, false
	case !ok:
		kind = forge.EventIssueClosed
	case prev.Open && !open:
		kind = forge.EventIssueClosed
	case !prev.Open && open:
		kind = forge.EventIssueReopened
	default:
		kind = forge.EventIssueUpdated
	}
	cp := is
	ev := func(k forge.EventKind) forge.Event {
		return forge.Event{Kind: k, Repo: repo, Subject: forge.IssueSubject(is.Number), Issue: &cp, At: is.UpdatedAt}
	}
	evs = []forge.Event{ev(kind)}
	// An open issue the state does not know was not touched since the
	// baseline (every later change puts it in Seen, and open issues are
	// never pruned), so finding the bot assigned now means it was assigned
	// in this change or before the repository was watched. Both count: the
	// first is the common way to hand an old issue to the bot, and
	// the second is an assignment nobody took back. A legacy entry only
	// records the flag, since its earlier value is unknown.
	if open && seen.Assigned && (!ok || !prev.Legacy && !prev.Assigned) {
		evs = append(evs, ev(forge.EventIssueAssigned))
	}
	return evs, seen, false
}

// requests reports whether p asks any of asked (the bot and its handle)
// for a review.
func requests(p forge.PullRequest, asked []string) bool {
	return names(p.RequestedReviewers, asked)
}

// names reports whether logins holds any of asked, ignoring case.
func names(logins, asked []string) bool {
	return slices.ContainsFunc(logins, func(l string) bool {
		return slices.ContainsFunc(asked, func(a string) bool { return a != "" && strings.EqualFold(l, a) })
	})
}

// pullEvents is issueEvents for pull requests. One change can cause
// several events (a push that also requests the bot's review).
func pullEvents(st *pollState, repo forge.Repo, p forge.PullRequest, asked []string) (evs []forge.Event, seen pullSeen, dup bool) {
	open := p.State == forge.StateOpen
	seen = pullSeen{Updated: store.Millis(p.UpdatedAt), Open: open, Head: p.HeadSHA, Draft: p.Draft, Requested: requests(p, asked)}
	prev, ok := st.Pulls.Seen[p.Number]
	if ok && prev == seen {
		return nil, seen, true
	}
	if !ok && seen.Updated < st.Baseline {
		return nil, seen, false
	}
	cp := p
	ev := func(k forge.EventKind) forge.Event {
		return forge.Event{Kind: k, Repo: repo, Subject: forge.PullSubject(p.Number), Pull: &cp, At: p.UpdatedAt}
	}
	isNew := store.Millis(p.CreatedAt) >= st.Baseline
	switch {
	case !ok && open:
		k := forge.EventPullUpdated
		if isNew {
			k = forge.EventPullOpened
		}
		evs = append(evs, ev(k))
		if seen.Requested {
			evs = append(evs, ev(forge.EventPullReviewRequested))
		}
	case !ok && isNew:
		// Opened and closed between two polls.
	case !ok, prev.Open && !open:
		evs = append(evs, ev(forge.EventPullClosed))
	case !prev.Open && open:
		evs = append(evs, ev(forge.EventPullReopened))
	default:
		if prev.Head != p.HeadSHA {
			e := ev(forge.EventPullHeadChanged)
			e.PreviousHeadSHA = prev.Head
			evs = append(evs, e)
		}
		if prev.Draft && !p.Draft {
			evs = append(evs, ev(forge.EventPullReadyForReview))
		}
		if seen.Requested && !prev.Requested {
			evs = append(evs, ev(forge.EventPullReviewRequested))
		}
		if len(evs) == 0 {
			evs = append(evs, ev(forge.EventPullUpdated))
		}
	}
	return evs, seen, false
}

// commentEvent returns the event for a new comment, or false for edits,
// history and the bot's own comments.
func commentEvent(st *pollState, repo forge.Repo, c forge.Comment, self string) (forge.Event, bool) {
	if c.ID <= st.Comments.LastID || store.Millis(c.CreatedAt) < st.Baseline {
		return forge.Event{}, false
	}
	// The bot's own comments (progress notes, results) must never trigger
	// it again, or one quoted command would loop.
	if self != "" && strings.EqualFold(c.Author.Login, self) {
		return forge.Event{}, false
	}
	cp := c
	return forge.Event{Kind: forge.EventCommentCreated, Repo: repo, Subject: c.Subject, Comment: &cp, At: c.CreatedAt}, true
}

// prune drops closed items nobody touched for closedRetention, which
// bounds the state by the open items plus recent history.
func (st *pollState) prune(now time.Time) {
	limit := store.Millis(now.Add(-closedRetention))
	for n, s := range st.Issues.Seen {
		if !s.Open && s.Updated < limit {
			delete(st.Issues.Seen, n)
		}
	}
	for n, s := range st.Pulls.Seen {
		if !s.Open && s.Updated < limit {
			delete(st.Pulls.Seen, n)
		}
	}
}
