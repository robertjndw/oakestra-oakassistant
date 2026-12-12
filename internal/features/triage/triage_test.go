package triage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const bot = "oak-bot[bot]"

func setup(t *testing.T) (*forgetest.Fake, forge.Repository) {
	t.Helper()
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	f.SetPermission(repoA, "writer", forge.PermissionWrite)
	f.SetPermission(repoA, "triager", forge.PermissionTriage)
	f.SetLabels(repoA, forge.Label{Name: "bug", Description: "Something is broken"}, forge.Label{Name: "Area/Jobs"},
		forge.Label{Name: "wontfix"}, forge.Label{Name: "docs"})
	f.SetAssignable(repoA, "alice", "bob", "carol", bot)
	f.SetCodeowners(repoA, "* @carol\n/internal/jobs/ @bob\n")
	return f, forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA}
}

func TestIssueTriggers(t *testing.T) {
	tests := []struct {
		name   string
		author string
		kind   forge.EventKind
		pull   bool
		closed bool
		marker bool
		want   bool
	}{
		{"opened", "alice", forge.EventIssueOpened, false, false, false, true},
		{"reopened", "alice", forge.EventIssueReopened, false, false, false, true},
		{"reopened, triaged before", "alice", forge.EventIssueReopened, false, false, true, false},
		{"bot's own issue", bot, forge.EventIssueOpened, false, false, false, false},
		{"bot's own issue, any case", "OAK-BOT[bot]", forge.EventIssueOpened, false, false, false, false},
		{"pull request", "alice", forge.EventIssueOpened, true, false, false, false},
		{"closed", "alice", forge.EventIssueOpened, false, true, false, false},
		{"updated is ignored", "alice", forge.EventIssueUpdated, false, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			is := f.AddIssue(repoA, tt.author, "Crash", "boom")
			if tt.closed {
				is = f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
			}
			if tt.marker {
				if _, err := f.UpsertComment(t.Context(), repoA, forge.IssueSubject(is.Number), Marker, "old triage"); err != nil {
					t.Fatal(err)
				}
			}
			ev := forge.Event{Kind: tt.kind, Repo: repoA, Subject: forge.Subject{Number: is.Number, Pull: tt.pull}, Issue: &is}
			got, err := New().Triggers(t.Context(), f, repo, ev, features.ModeSuggest, nil)
			if err != nil {
				t.Fatal(err)
			}
			if (len(got) == 1) != tt.want {
				t.Fatalf("triggers = %+v, want trigger %v", got, tt.want)
			}
			// Opened and every reopen share one key, so reopening an issue
			// repeatedly before triage lands dedupes onto one job.
			if tt.want && (got[0].Key != KeyAutomatic || got[0].Manual || got[0].Subject != forge.IssueSubject(is.Number)) {
				t.Errorf("trigger = %+v", got[0])
			}
		})
	}
}

// TestBackfillCandidates: every open issue but the bot's own, newest
// first, under the automatic key, so a backfilled issue and its automatic
// triage dedupe onto one job.
func TestBackfillCandidates(t *testing.T) {
	f, repo := setup(t)
	old := f.AddIssue(repoA, "alice", "Old crash", "")
	f.UpdateIssue(repoA, old.Number, func(i *forge.Issue) { i.Labels = []string{"bug"} })
	f.AddIssue(repoA, bot, "Bot's own", "")
	closed := f.AddIssue(repoA, "bob", "Done", "")
	f.UpdateIssue(repoA, closed.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	fresh := f.AddIssue(repoA, "carol", "New idea", "")

	got, truncated, err := New().BackfillCandidates(t.Context(), f, repo)
	if err != nil || truncated {
		t.Fatalf("BackfillCandidates = %v, %v", truncated, err)
	}
	if len(got) != 2 || got[0].Trigger.Subject.Number != fresh.Number || got[1].Trigger.Subject.Number != old.Number {
		t.Fatalf("candidates = %+v", got)
	}
	c := got[1]
	if c.Trigger.Key != KeyAutomatic || c.Trigger.Subject.Pull || c.Author != "alice" || len(c.Labels) != 1 || c.Trigger.Title != "Old crash" {
		t.Errorf("candidate = %+v", c)
	}
}

func TestTriageCommand(t *testing.T) {
	tests := []struct {
		name     string
		author   string
		body     string
		onPull   bool
		closed   bool
		want     bool
		reaction bool
	}{
		{"writer", "writer", "/oak triage", false, false, true, true},
		{"writer, issue triaged before", "writer", "/oak triage please", false, false, true, true},
		{"triage permission is not enough", "triager", "/oak triage", false, false, false, false},
		{"stranger", "mallory", "/oak triage", false, false, false, false},
		{"bot", bot, "/oak triage", false, false, false, false},
		{"other command", "writer", "/oak enrich", false, false, false, false},
		{"quoted", "writer", "> /oak triage", false, false, false, false},
		{"on a pull request", "writer", "/oak triage", true, false, false, false},
		{"closed issue", "writer", "/oak triage", false, true, false, false},
		{"mention of the handle", "writer", "@OakAssistant triage", false, false, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			f.SetHandle("OakAssistant")
			s := forge.IssueSubject(f.AddIssue(repoA, "alice", "Crash", "").Number)
			if _, err := f.UpsertComment(t.Context(), repoA, s, Marker, "old triage"); err != nil {
				t.Fatal(err)
			}
			if tt.onPull {
				s = forge.PullSubject(f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}}).Number)
			}
			if tt.closed {
				f.UpdateIssue(repoA, s.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
			}
			c := f.AddComment(repoA, s, tt.author, tt.body)
			ev := forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: s, Comment: &c}
			got, err := New().Triggers(t.Context(), f, repo, ev, features.ModeSuggest, nil)
			if err != nil {
				t.Fatal(err)
			}
			if (len(got) == 1) != tt.want {
				t.Fatalf("triggers = %+v, want trigger %v", got, tt.want)
			}
			if tt.want && (!got[0].Manual || got[0].Key != ev.TriggerID()) {
				t.Errorf("trigger = %+v", got[0])
			}
			if n := len(f.Reactions(repoA)); (n == 1) != tt.reaction {
				t.Errorf("reactions = %d", n)
			}
		})
	}
}

func TestPrepare(t *testing.T) {
	f, repo := setup(t)
	f.SetDefaultBranch(repoA, forge.Branch{Name: "main", SHA: "cafe"})
	other := f.AddIssue(repoA, "dave", "Old crash", "")
	is := f.AddIssue(repoA, "alice", "Crash in jobs", "panic in run.go")
	f.AddComment(repoA, forge.IssueSubject(is.Number), "bob", "seen it too")
	if _, err := f.UpsertComment(t.Context(), repoA, forge.IssueSubject(is.Number), Marker, "old triage"); err != nil {
		t.Fatal(err)
	}
	job := features.Job{ID: "j1", Feature: features.IssueTriage, Mode: features.ModeApply, Subject: forge.IssueSubject(is.Number),
		Options: json.RawMessage(`{"label_denylist":["WONTFIX"],"max_labels":2}`)}
	p, err := New().Prepare(t.Context(), f, repo, job)
	if err != nil {
		t.Fatal(err)
	}
	if p.ToolSet != jobapi.ToolSetReadOnly || p.Refs.HeadSHA != "cafe" || p.Refs.HeadRef != "main" ||
		p.Subject.Kind != jobapi.SubjectIssue || p.Subject.Title != "Crash in jobs" {
		t.Fatalf("prepared = %+v", p)
	}
	if len(p.Comments) != 1 || p.Comments[0].Author != "bob" {
		t.Errorf("comments = %+v (the bot's own must be left out)", p.Comments)
	}
	var in featurekit.TriageInputs
	if err := json.Unmarshal(p.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range in.Labels {
		names = append(names, l.Name)
	}
	if !slices.Equal(names, []string{"bug", "Area/Jobs", "docs"}) || in.Labels[0].Description == "" || in.MaxLabels != 2 {
		t.Errorf("labels = %+v max %d", in.Labels, in.MaxLabels)
	}
	if !slices.Equal(in.Assignable, []string{"alice", "bob", "carol"}) || !strings.Contains(in.Codeowners, "@bob") {
		t.Errorf("assignable = %v codeowners %q", in.Assignable, in.Codeowners)
	}
	if len(in.RecentIssues) != 1 || in.RecentIssues[0].Number != other.Number {
		t.Errorf("recent issues = %+v (the issue itself must be left out)", in.RecentIssues)
	}

	f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	if _, err := New().Prepare(t.Context(), f, repo, job); !isSkip(err) {
		t.Errorf("closed issue: %v, want a skip", err)
	}
	job.DryRun = true
	if _, err := New().Prepare(t.Context(), f, repo, job); err != nil {
		t.Errorf("dry run on a closed issue: %v", err)
	}
}

func isSkip(err error) bool {
	var s *features.SkipError
	return errors.As(err, &s)
}

// result is a triage result that tries everything the publisher must
// refuse: unknown labels, unassignable users, a mention, a fake marker.
func result(confidence float64) string {
	r := featurekit.TriageResult{
		Type: featurekit.TypeBug, Confidence: confidence,
		Summary: "Crash in the job runner; @alice and @org/team should look. <!-- oakassistant:bug_enrichment -->",
		Labels:  []string{"BUG", "area/jobs", "made-up", "wontfix", "docs"},
		Duplicates: []featurekit.TriageDuplicate{
			{Number: 1, Reason: "same panic"}, {Number: 999, Reason: "invented"},
		},
		SuspectedArea: []string{"internal/jobs/run.go", "../etc/passwd"},
		AssigneeCandidates: []featurekit.AssigneeCandidate{
			{Login: "alice", Reason: featurekit.ReasonRecentAuthor, Detail: "changed run.go last week, ping @alice"},
			{Login: "mallory", Reason: featurekit.ReasonOther},
			{Login: "@BOB", Reason: featurekit.ReasonAreaExpert},
		},
		MissingInformation: []string{"The exact version"},
	}
	raw, _ := json.Marshal(r)
	return string(raw)
}

func publishSetup(t *testing.T) (*forgetest.Fake, forge.Repository, forge.Issue) {
	t.Helper()
	f, repo := setup(t)
	f.AddIssue(repoA, "dave", "Old crash", "") // #1, a duplicate candidate
	is := f.AddIssue(repoA, "erin", "Crash", "boom")
	return f, repo, is
}

func job(is forge.Issue, mode features.Mode, opts string) features.Job {
	return features.Job{ID: "j1", Feature: features.IssueTriage, Mode: mode, Subject: forge.IssueSubject(is.Number),
		Options: json.RawMessage(opts)}
}

func TestPublishSanitizes(t *testing.T) {
	f, repo, is := publishSetup(t)
	p, err := New().Publish(t.Context(), f, repo, job(is, features.ModeSuggest, `{"label_denylist":["wontfix"],"max_labels":2}`),
		json.RawMessage(result(0.9)), false)
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(p.Notes, "\n")
	for _, want := range []string{`"made-up": the repository has no such label`, `"wontfix": the repository's label allow or deny list`,
		`"docs": at most 2 labels`, `#999`, `"../etc/passwd"`, `"mallory": not assignable`} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
	body := p.Body
	// Labels in the repository's spelling, logins as code spans.
	for _, want := range []string{"`bug`, `Area/Jobs`", "#1: same panic", "`internal/jobs/run.go`", "- [ ] The exact version",
		"`bob` (code owner: owns internal/jobs/run.go)", "`alice` (recent author", "Suggestions only"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "mallory") || strings.Contains(body, "#999") || strings.Contains(body, "made-up") {
		t.Errorf("dropped items reached the body:\n%s", body)
	}
	// No mention survives outside code: "@alice" becomes "@\u200balice".
	for _, m := range []string{"@alice", "@org/team", "@bob", "@BOB"} {
		if strings.Contains(body, m) {
			t.Errorf("body notifies %s:\n%s", m, body)
		}
	}
	if strings.Contains(body, "<!-- oakassistant") {
		t.Errorf("body carries a marker another feature would match:\n%s", body)
	}
	// Ranking: bob is a code owner of the suspected path and was named,
	// carol owns everything but only by the catch-all rule, which loses to
	// /internal/jobs/; alice comes in the model's order.
	if !strings.Contains(body, "- `bob`") || strings.Index(body, "`bob`") > strings.Index(body, "`alice` (") {
		t.Errorf("bob must rank first:\n%s", body)
	}
	if len(p.FollowUps) != 1 || p.FollowUps[0].Feature != features.BugEnrichment || p.FollowUps[0].Key != features.KeyBugReport {
		t.Errorf("follow-ups = %+v", p.FollowUps)
	}

	// suggest changes nothing but the comment.
	for _, m := range []string{"AddLabels", "SetAssignees", "RemoveLabel"} {
		if n := f.Calls(m); n != 0 {
			t.Errorf("suggest called %s %d times", m, n)
		}
	}
	got, _ := f.GetIssue(t.Context(), repoA, is.Number)
	if len(got.Labels) != 0 || len(got.Assignees) != 0 {
		t.Errorf("issue changed in suggest mode: %+v", got)
	}
	cs := f.Comments(repoA, forge.IssueSubject(is.Number))
	if len(cs) != 1 || cs[0].Author.Login != bot || !forge.HasMarker(cs[0].Body, Marker) || !p.Posted || p.URL == "" {
		t.Fatalf("comments = %+v preview %+v", cs, p)
	}

	// A rerun edits the comment in place.
	if _, err := New().Publish(t.Context(), f, repo, job(is, features.ModeSuggest, `{}`), json.RawMessage(result(0.5)), false); err != nil {
		t.Fatal(err)
	}
	cs = f.Comments(repoA, forge.IssueSubject(is.Number))
	if len(cs) != 1 || !strings.Contains(cs[0].Body, "confidence 50%") {
		t.Fatalf("after a rerun: %d comments: %+v", len(cs), cs)
	}
}

func TestPublishApply(t *testing.T) {
	tests := []struct {
		name          string
		confidence    float64
		opts          string
		assigned      []string
		wantLabels    []string
		wantAssignees []string
		note          string
	}{
		{"above threshold", 0.9, `{}`, nil, []string{"bug", "Area/Jobs", "wontfix"}, []string{"bob"}, `"docs": at most 3 labels`},
		{"below threshold", 0.6, `{}`, nil, nil, nil, "below the threshold of 70%"},
		{"own threshold", 0.6, `{"min_confidence":0.5}`, nil, []string{"bug", "Area/Jobs", "wontfix"}, []string{"bob"}, ""},
		{"assign off", 0.9, `{"assign":false}`, nil, []string{"bug", "Area/Jobs", "wontfix"}, nil, ""},
		{"assigned already", 0.9, `{}`, []string{"zed"}, []string{"bug", "Area/Jobs", "wontfix"}, []string{"zed"}, "assigned already"},
		{"denylist", 0.9, `{"label_denylist":["wontfix"]}`, nil, []string{"bug", "Area/Jobs", "docs"}, []string{"bob"}, ""},
		{"allowlist", 0.9, `{"label_allowlist":["docs"]}`, nil, []string{"docs"}, []string{"bob"}, ""},
		{"no labels", 0.9, `{"max_labels":0}`, nil, nil, []string{"bob"}, "at most 0 labels"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			if tt.assigned != nil {
				f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = tt.assigned })
			}
			p, err := New().Publish(t.Context(), f, repo, job(is, features.ModeApply, tt.opts), json.RawMessage(result(tt.confidence)), false)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if !slices.Equal(got.Labels, nonNil(tt.wantLabels)) || !slices.Equal(p.Labels, tt.wantLabels) {
				t.Errorf("labels = %v (preview %v), want %v", got.Labels, p.Labels, tt.wantLabels)
			}
			wantSet := tt.wantAssignees
			if tt.assigned != nil {
				wantSet = nil
			}
			if !slices.Equal(got.Assignees, nonNil(tt.wantAssignees)) || !slices.Equal(p.Assignees, wantSet) {
				t.Errorf("assignees = %v (preview %v), want %v", got.Assignees, p.Assignees, tt.wantAssignees)
			}
			if len(p.Assignees) > 1 {
				t.Errorf("more than one assignee: %v", p.Assignees)
			}
			if tt.note != "" && !strings.Contains(strings.Join(p.Notes, "\n")+p.Body, tt.note) {
				t.Errorf("notes %q and body lack %q", p.Notes, tt.note)
			}
			if n := len(f.Comments(repoA, forge.IssueSubject(is.Number))); n != 1 {
				t.Errorf("comments = %d", n)
			}
		})
	}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func TestPublishDryRunWritesNothing(t *testing.T) {
	f, repo, is := publishSetup(t)
	p, err := New().Publish(t.Context(), f, repo, job(is, features.ModeApply, `{}`), json.RawMessage(result(0.95)), true)
	if err != nil {
		t.Fatal(err)
	}
	if p.Posted || !slices.Equal(p.Labels, []string{"bug", "Area/Jobs", "wontfix"}) || !slices.Equal(p.Assignees, []string{"bob"}) ||
		!strings.Contains(p.Body, "OakAssistant triage") {
		t.Fatalf("preview = %+v", p)
	}
	for _, m := range []string{"UpsertComment", "AddLabels", "SetAssignees"} {
		if n := f.Calls(m); n != 0 {
			t.Errorf("dry run called %s", m)
		}
	}
}

func TestPublishRejects(t *testing.T) {
	f, repo, is := publishSetup(t)
	for _, raw := range []string{`{"type":"bug"}x`, `{"type":"bug","extra":1}`} {
		if _, err := New().Publish(t.Context(), f, repo, job(is, features.ModeSuggest, `{}`), json.RawMessage(raw), false); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	pj := job(is, features.ModeSuggest, `{}`)
	pj.Subject = forge.PullSubject(is.Number)
	if _, err := New().Publish(t.Context(), f, repo, pj, json.RawMessage(result(0.9)), false); err == nil {
		t.Error("published on a pull request")
	}
}

func TestValidateOptions(t *testing.T) {
	tests := []struct {
		opts string
		ok   bool
	}{
		{`{}`, true},
		{DefaultOptions, true},
		{`{"label_allowlist":["bug","docs"],"max_labels":10,"assign":false,"min_confidence":0}`, true},
		{`{"label_allowlist":["bug"],"label_denylist":["docs"]}`, false},
		{`{"max_labels":11}`, false},
		{`{"max_labels":-1}`, false},
		{`{"min_confidence":1.5}`, false},
		{`{"assign":"yes"}`, false},
		{`{"issue_type":false}`, true},
		{`{"issue_type":"Bug"}`, false},
		{`{"label_denylist":[""]}`, false},
		{`{"label_denylist":["a\nb"]}`, false},
		{`{"labels":["bug"]}`, false},
		{`{"depth":"fast"}`, true},
		{`{"depth":"thorough"}`, true},
		{`{"depth":"deep"}`, false},
		{`{"depth":1}`, false},
		{`{"label_instructions":{}}`, true},
		{`{"label_instructions":{"bug":"Something that used to work is broken.\n\tNot for typos."}}`, true},
		{`{"label_instructions":{"bug":"` + strings.Repeat("ü", featurekit.MaxLabelInstructions) + `"}}`, true},
		{`{"label_instructions":{"bug":"` + strings.Repeat("a", featurekit.MaxLabelInstructions+1) + `"}}`, false},
		{`{"label_instructions":{"bug":"  "}}`, false},
		{`{"label_instructions":{"bug":"a\u0000b"}}`, false},
		{`{"label_instructions":{"bug":"a\rb"}}`, false},
		{`{"label_instructions":{"":"rule"}}`, false},
		{`{"label_instructions":{"a\nb":"rule"}}`, false},
		{`{"label_instructions":{"` + strings.Repeat("x", featurekit.MaxLabelLen+1) + `":"rule"}}`, false},
		{`{"label_instructions":["bug"]}`, false},
		{`{"label_instructions":{"bug":1}}`, false},
		{`{"needs_info_label":"needs-info"}`, true},
		{`{"needs_info_label":""}`, true},
		{`{"needs_info_label":" "}`, false},
		{`{"needs_info_label":"a\tb"}`, false},
		{`{"needs_info_label":true}`, false},
		{`{"comment":"always"}`, true},
		{`{"comment":"when_needed"}`, true},
		{`{"comment":"never"}`, true},
		{`{"comment":""}`, true},
		{`{"comment":"Never"}`, false},
		{`{"comment":false}`, false},
	}
	for _, tt := range tests {
		err := New().ValidateOptions(json.RawMessage(tt.opts))
		if (err == nil) != tt.ok {
			t.Errorf("ValidateOptions(%s) = %v, want ok %v", tt.opts, err, tt.ok)
		}
	}
}

func TestValidateOptionsInstructionCount(t *testing.T) {
	m := map[string]string{}
	for i := range 101 {
		m["label"+strconv.Itoa(i)] = "rule"
	}
	raw, _ := json.Marshal(map[string]any{"label_instructions": m})
	if err := New().ValidateOptions(raw); err == nil {
		t.Error("accepted 101 label instructions")
	}
	delete(m, "label0")
	raw, _ = json.Marshal(map[string]any{"label_instructions": m})
	if err := New().ValidateOptions(raw); err != nil {
		t.Errorf("100 label instructions: %v", err)
	}
}

func TestDefaultOptions(t *testing.T) {
	var got map[string]any
	if err := json.Unmarshal(New().Info().DefaultOptions, &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"label_allowlist", "label_denylist", "max_labels", "assign", "issue_type", "min_confidence", "depth",
		"label_instructions", "needs_info_label", "comment"} {
		if _, ok := got[k]; !ok {
			t.Errorf("default options lack %q", k)
		}
	}
	if len(got) != 10 {
		t.Errorf("default options = %v", got)
	}
}

func TestRank(t *testing.T) {
	co := forge.ParseCodeowners("* @carol\n/api/ @dan @erin\n")
	users := []forge.User{{Login: "Alice"}, {Login: "carol"}, {Login: "dan"}, {Login: "erin"}, {Login: bot}}
	cands := []featurekit.AssigneeCandidate{
		{Login: "alice", Reason: featurekit.ReasonRecentAuthor},
		{Login: "erin", Reason: featurekit.ReasonAreaExpert},
		{Login: "ghost", Reason: featurekit.ReasonOther},
		{Login: bot, Reason: featurekit.ReasonOther},
	}
	ranked, dropped := Rank(cands, []string{"api/v1.go", "main.go"}, co, users, bot)
	var logins []string
	for _, c := range ranked {
		logins = append(logins, c.Login+":"+c.Reason)
	}
	// erin: named and owner; dan: owner of the first path; carol: owner of
	// the second; Alice: named, in the forge's spelling.
	want := []string{"erin:codeowner", "dan:codeowner", "carol:codeowner", "Alice:recent_author"}
	if !slices.Equal(logins, want) {
		t.Errorf("ranked = %v, want %v", logins, want)
	}
	if !slices.Equal(dropped, []string{"ghost", bot}) {
		t.Errorf("dropped = %v", dropped)
	}
	again, _ := Rank(cands, []string{"api/v1.go", "main.go"}, co, users, bot)
	if !slices.Equal(again, ranked) {
		t.Error("ranking is not deterministic")
	}
}

func TestPrepareDepth(t *testing.T) {
	tests := []struct {
		name, opts, comment string
		want                string
		threshold           float64
	}{
		{"default is fast", `{}`, "", featurekit.DepthFast, 0.7},
		{"repository thorough", `{"depth":"thorough","min_confidence":0.8}`, "", featurekit.DepthThorough, 0.8},
		{"plain command keeps the repository's depth", `{}`, "/oak triage", featurekit.DepthFast, 0.7},
		{"thorough command", `{}`, "/oak triage thorough", featurekit.DepthThorough, 0.7},
		{"thorough command, any case and punctuation", `{"depth":"fast"}`, "/oak triage Thorough!", featurekit.DepthThorough, 0.7},
		{"other words are not thorough", `{}`, "/oak triage please", featurekit.DepthFast, 0.7},
		{"quoted thorough is not a command", `{}`, "> /oak triage thorough", featurekit.DepthFast, 0.7},
		{"thorough through the handle", `{}`, "@OakAssistant, triage thorough", featurekit.DepthThorough, 0.7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo := setup(t)
			f.SetHandle("OakAssistant")
			f.SetDefaultBranch(repoA, forge.Branch{Name: "main", SHA: "cafe"})
			is := f.AddIssue(repoA, "alice", "Crash", "boom")
			job := features.Job{ID: "j1", Feature: features.IssueTriage, Mode: features.ModeSuggest,
				Subject: forge.IssueSubject(is.Number), Options: json.RawMessage(tt.opts)}
			if tt.comment != "" {
				c := f.AddComment(repoA, forge.IssueSubject(is.Number), "writer", tt.comment)
				job.Event = forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: forge.IssueSubject(is.Number), Comment: &c}
			}
			p, err := New().Prepare(t.Context(), f, repo, job)
			if err != nil {
				t.Fatal(err)
			}
			var in featurekit.TriageInputs
			if err := json.Unmarshal(p.Inputs, &in); err != nil {
				t.Fatal(err)
			}
			if in.Depth != tt.want || in.MinConfidence == nil || *in.MinConfidence != tt.threshold {
				t.Errorf("depth %q threshold %v, want %q %v", in.Depth, in.MinConfidence, tt.want, tt.threshold)
			}
		})
	}
}

// A plain and a thorough command on the same issue are two jobs: each
// comment is its own dedupe key.
func TestThoroughCommandIsItsOwnJob(t *testing.T) {
	f, repo := setup(t)
	s := forge.IssueSubject(f.AddIssue(repoA, "alice", "Crash", "").Number)
	var keys []string
	for _, body := range []string{"/oak triage", "/oak triage thorough"} {
		c := f.AddComment(repoA, s, "writer", body)
		got, err := New().Triggers(t.Context(), f, repo, forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: s, Comment: &c},
			features.ModeSuggest, nil)
		if err != nil || len(got) != 1 {
			t.Fatalf("%q: %+v %v", body, got, err)
		}
		keys = append(keys, got[0].Key)
	}
	if keys[0] == keys[1] {
		t.Errorf("both commands got the key %q", keys[0])
	}
}

func TestPublishFastTriage(t *testing.T) {
	f, repo, is := publishSetup(t)
	res := featurekit.TriageResult{Type: featurekit.TypeBug, Confidence: 0.92, Summary: "Looks like a bug (92%). Labels: bug.",
		Labels: []string{"bug"}, Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{},
		AssigneeCandidates: []featurekit.AssigneeCandidate{}, MissingInformation: []string{},
		Decisions: &featurekit.Decisions{Model: "judge", Depth: featurekit.DepthFast, Threshold: 0.7}}
	raw, _ := json.Marshal(res)
	p, err := New().Publish(t.Context(), f, repo, job(is, features.ModeApply, `{}`), raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Body, "Quick triage by a decision model. Comment `/oak triage thorough` for a look at the code.") ||
		strings.Contains(p.Body, "Suspected area") || strings.Contains(p.Body, "Who could look") || strings.Contains(p.Body, "Looks like") ||
		!slices.Equal(p.Labels, []string{"bug"}) || len(p.Assignees) != 0 || len(p.FollowUps) != 1 {
		t.Errorf("preview = %+v", p)
	}
	res.Decisions.Depth = featurekit.DepthThorough
	raw, _ = json.Marshal(res)
	tr := New()
	tr.Trigger = "/bot"
	if p, _ := tr.Publish(t.Context(), f, repo, job(is, features.ModeApply, `{}`), raw, true); strings.Contains(p.Body, "Quick triage") ||
		!strings.Contains(p.Body, "Looks like a bug") {
		t.Errorf("a thorough triage says it was quick or lost its summary: %s", p.Body)
	}
	res.Decisions.Depth = featurekit.DepthFast
	raw, _ = json.Marshal(res)
	if p, _ := tr.Publish(t.Context(), f, repo, job(is, features.ModeApply, `{}`), raw, true); !strings.Contains(p.Body, "`/bot triage thorough`") {
		t.Errorf("the footer ignores the trigger: %s", p.Body)
	}
}

// TestPublishApplyDecidedLabels covers apply mode when the decision model
// chose the labels: a type probability below min_confidence must not hold
// back labels that each passed it, but it still keeps the assignee off and
// keeps labels the model rated below the threshold.
func TestPublishApplyDecidedLabels(t *testing.T) {
	tests := []struct {
		name       string
		decided    map[string]float64
		confidence float64
		wantLabels []string
		wantAssign []string
		body       string
	}{
		{"type below threshold", map[string]float64{"bug": 0.91, "docs": 0.2}, 0.55, []string{"bug"}, nil,
			"set only the labels the decision model rated at least that likely"},
		{"label below threshold", map[string]float64{"bug": 0.6}, 0.55, nil, nil, "set no labels and assigned nobody"},
		{"no decisions", nil, 0.55, nil, nil, "set no labels and assigned nobody"},
		{"confident", map[string]float64{"bug": 0.91}, 0.9, []string{"bug"}, []string{"alice"}, "**Labels:** `bug`"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			res := featurekit.TriageResult{Type: featurekit.TypeBug, Confidence: tt.confidence, Summary: "s",
				Labels: []string{"bug"}, Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{},
				AssigneeCandidates: []featurekit.AssigneeCandidate{{Login: "alice", Reason: featurekit.ReasonOther}},
				MissingInformation: []string{}}
			if tt.decided != nil {
				res.Decisions = &featurekit.Decisions{Model: "judge", Depth: featurekit.DepthFast, Threshold: 0.7, Labels: tt.decided}
			}
			raw, _ := json.Marshal(res)
			p, err := New().Publish(t.Context(), f, repo, job(is, features.ModeApply, `{}`), raw, false)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if !slices.Equal(got.Labels, nonNil(tt.wantLabels)) || !slices.Equal(p.Labels, tt.wantLabels) {
				t.Errorf("labels = %v (preview %v), want %v", got.Labels, p.Labels, tt.wantLabels)
			}
			if !slices.Equal(got.Assignees, nonNil(tt.wantAssign)) {
				t.Errorf("assignees = %v, want %v", got.Assignees, tt.wantAssign)
			}
			if !strings.Contains(p.Body, tt.body) {
				t.Errorf("body lacks %q:\n%s", tt.body, p.Body)
			}
		})
	}
}

func TestPublishIssueType(t *testing.T) {
	std := []forge.IssueType{{Name: "Task"}, {Name: "Bug"}, {Name: "Feature"}}
	tests := []struct {
		name       string
		mode       features.Mode
		opts       string
		types      []forge.IssueType
		typ        string
		confidence float64
		existing   string
		want       string
		note       string
	}{
		{"bug", features.ModeApply, `{}`, std, featurekit.TypeBug, 0.9, "", "Bug", ""},
		{"chore is a task", features.ModeApply, `{}`, std, featurekit.TypeChore, 0.9, "", "Task", ""},
		{"custom names", features.ModeApply, `{}`, []forge.IssueType{{Name: "enhancement"}}, featurekit.TypeFeature, 0.9, "", "enhancement", ""},
		{"nothing fits", features.ModeApply, `{}`, std, featurekit.TypeQuestion, 0.9, "", "", `triage type "question"`},
		{"no types", features.ModeApply, `{}`, nil, featurekit.TypeBug, 0.9, "", "", ""},
		{"kept", features.ModeApply, `{}`, std, featurekit.TypeBug, 0.9, "Feature", "Feature", `type "Feature" already`},
		{"same already", features.ModeApply, `{}`, std, featurekit.TypeBug, 0.9, "Bug", "Bug", ""},
		{"below threshold", features.ModeApply, `{}`, std, featurekit.TypeBug, 0.5, "", "", ""},
		{"option off", features.ModeApply, `{"issue_type":false}`, std, featurekit.TypeBug, 0.9, "", "", ""},
		{"suggest", features.ModeSuggest, `{}`, std, featurekit.TypeBug, 0.9, "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			f.SetIssueTypes(repoA, tt.types...)
			if tt.existing != "" {
				f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Type = tt.existing })
			}
			var res featurekit.TriageResult
			_ = json.Unmarshal([]byte(result(tt.confidence)), &res)
			res.Type = tt.typ
			raw, _ := json.Marshal(res)
			p, err := New().Publish(t.Context(), f, repo, job(is, tt.mode, tt.opts), raw, false)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if got.Type != tt.want {
				t.Errorf("issue type = %q, want %q", got.Type, tt.want)
			}
			set := tt.want != "" && tt.existing == ""
			if (p.IssueType != "") != set || (set && !strings.Contains(p.Body, "issue type set to `"+tt.want+"`")) {
				t.Errorf("preview type %q, body:\n%s", p.IssueType, p.Body)
			}
			if tt.note != "" && !strings.Contains(strings.Join(p.Notes, "\n"), tt.note) {
				t.Errorf("notes %q lack %q", p.Notes, tt.note)
			}
			if tt.mode == features.ModeSuggest || tt.opts != `{}` {
				if n := f.Calls("ListIssueTypes"); n != 0 {
					t.Errorf("ListIssueTypes called %d times", n)
				}
			}
		})
	}
}

// TestPublishIssueTypeRefused: when the forge refuses the type, the job
// notes it, the comment does not mention it, and labels are still set.
func TestPublishIssueTypeRefused(t *testing.T) {
	f, repo, is := publishSetup(t)
	f.SetIssueTypes(repoA, forge.IssueType{Name: "Bug"})
	f.FailNext("SetIssueType", forge.ErrForbidden)
	p, err := New().Publish(t.Context(), f, repo, job(is, features.ModeApply, `{}`), json.RawMessage(result(0.9)), false)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetIssue(t.Context(), repoA, is.Number)
	if got.Type != "" || p.IssueType != "" || strings.Contains(p.Body, "issue type set") || len(got.Labels) == 0 ||
		!strings.Contains(strings.Join(p.Notes, "\n"), `did not accept the issue type "Bug"`) {
		t.Errorf("issue %+v preview %+v", got, p)
	}
}

func prepareInputs(t *testing.T, f *forgetest.Fake, repo forge.Repository, is forge.Issue, opts string) featurekit.TriageInputs {
	t.Helper()
	p, err := New().Prepare(t.Context(), f, repo, job(is, features.ModeSuggest, opts))
	if err != nil {
		t.Fatal(err)
	}
	var in featurekit.TriageInputs
	if err := json.Unmarshal(p.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	return in
}

func TestPrepareLabelInstructions(t *testing.T) {
	f, repo := setup(t)
	is := f.AddIssue(repoA, "alice", "Crash", "boom")
	in := prepareInputs(t, f, repo, is, `{"label_instructions":{" AREA/jobs ":" When the job runner is involved. ","ghost":"no such label"},`+
		`"label_denylist":["docs"]}`)
	got := map[string]string{}
	for _, l := range in.Labels {
		got[l.Name] = l.Instructions
	}
	if got["Area/Jobs"] != "When the job runner is involved." || got["bug"] != "" || len(got) != 3 {
		t.Errorf("labels = %+v", in.Labels)
	}
}

func TestPrepareDuplicateSearch(t *testing.T) {
	f, repo := setup(t)
	old := f.AddIssue(repoA, "dave", "Old crash", "")
	closed := f.AddIssue(repoA, "dave", "Scheduler deadlock on restart", "")
	f.UpdateIssue(repoA, closed.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	other := f.AddIssue(repoA, "dave", "Deadlock in the UI", "")
	is := f.AddIssue(repoA, "alice", "Scheduler deadlock when a node restarts", "")

	in := prepareInputs(t, f, repo, is, `{}`)
	want := []featurekit.IssueRef{{Number: closed.Number, Title: closed.Title, Closed: true}, {Number: other.Number, Title: other.Title},
		{Number: old.Number, Title: old.Title}}
	if !slices.Equal(in.RecentIssues, want) {
		t.Errorf("recent issues = %+v, want %+v", in.RecentIssues, want)
	}

	// The search and the label history are hints: their failures cost
	// nothing but the hints, unless the job's context ended.
	f.FailNext("SearchIssues", errors.New("search is rate limited"))
	f.FailNext("ListLabelEvents", forge.ErrForbidden)
	in = prepareInputs(t, f, repo, is, `{}`)
	if want := []featurekit.IssueRef{{Number: other.Number, Title: other.Title}, {Number: old.Number, Title: old.Title}}; !slices.Equal(in.RecentIssues, want) {
		t.Errorf("without the search: %+v, want %+v", in.RecentIssues, want)
	}
	for _, m := range []string{"SearchIssues", "ListLabelEvents"} {
		f.FailNext(m, context.DeadlineExceeded)
		if _, err := New().Prepare(t.Context(), f, repo, job(is, features.ModeSuggest, `{}`)); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s timed out: %v", m, err)
		}
	}
}

func TestPrepareLabelHistory(t *testing.T) {
	f, repo := setup(t)
	labeled := f.AddIssue(repoA, "dave", "Docs typo", "")
	f.AddLabelAs(repoA, labeled.Number, "carol", "docs")
	f.AddLabelAs(repoA, labeled.Number, "carol", "wontfix") // denied below
	corrected := f.AddIssue(repoA, "dave", "Slow page", "")
	if err := f.AddLabels(t.Context(), repoA, forge.IssueSubject(corrected.Number), []string{"bug", "Area/Jobs"}); err != nil {
		t.Fatal(err)
	}
	f.RemoveLabelAs(repoA, corrected.Number, "carol", "bug")
	f.RemoveLabelAs(repoA, corrected.Number, "carol", "Area/Jobs")
	f.AddLabelAs(repoA, corrected.Number, "carol", "Area/Jobs") // put back: neither an example of a fix nor a correction
	pr := f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
	if err := f.AddLabels(t.Context(), repoA, forge.PullSubject(pr.Number), []string{"docs"}); err != nil {
		t.Fatal(err)
	}
	is := f.AddIssue(repoA, "alice", "Crash", "")
	f.AddLabelAs(repoA, is.Number, "carol", "bug")

	in := prepareInputs(t, f, repo, is, `{"label_denylist":["wontfix"]}`)
	wantEx := []featurekit.LabelExample{{Number: corrected.Number, Title: "Slow page", Labels: []string{"Area/Jobs"}},
		{Number: labeled.Number, Title: "Docs typo", Labels: []string{"docs"}}}
	if !slices.EqualFunc(in.Examples, wantEx, func(a, b featurekit.LabelExample) bool {
		return a.Number == b.Number && a.Title == b.Title && slices.Equal(a.Labels, b.Labels)
	}) {
		t.Errorf("examples = %+v, want %+v", in.Examples, wantEx)
	}
	if want := []featurekit.LabelCorrection{{Number: corrected.Number, Title: "Slow page", Label: "bug"}}; !slices.Equal(in.Corrections, want) {
		t.Errorf("corrections = %+v, want %+v", in.Corrections, want)
	}
}

func TestPublishDuplicates(t *testing.T) {
	f, repo, is := publishSetup(t) // #1 open, #2 the subject
	closed := f.AddIssue(repoA, "dave", "Crash on start", "")
	f.UpdateIssue(repoA, closed.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	pr := f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
	var res featurekit.TriageResult
	_ = json.Unmarshal([]byte(result(0.9)), &res)
	res.Duplicates = []featurekit.TriageDuplicate{{Number: closed.Number, Reason: "fixed already"}, {Number: pr.Number, Reason: "a pull"},
		{Number: is.Number, Reason: "itself"}, {Number: 999, Reason: "invented"}, {Number: 1, Reason: "same panic"}, {Number: 1, Reason: "again"}}
	raw, _ := json.Marshal(res)
	p, err := New().Publish(t.Context(), f, repo, job(is, features.ModeSuggest, `{}`), raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "**Possible duplicates:**\n- #3 (closed): fixed already\n- #1: same panic\n\n"; !strings.Contains(p.Body, want) {
		t.Errorf("body lacks %q:\n%s", want, p.Body)
	}
	notes := strings.Join(p.Notes, "\n")
	for _, want := range []string{"#4: the repository has no such issue", "#2: it is the issue itself", "#999: the repository has no such issue"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}

	// A lookup that fails for another reason fails the publish, so it is
	// retried rather than dropping a real duplicate.
	f.FailNext("GetIssue", nil) // the subject
	f.FailNext("GetIssue", errors.New("forge is down"))
	if _, err := New().Publish(t.Context(), f, repo, job(is, features.ModeSuggest, `{}`), raw, true); err == nil {
		t.Error("a failed duplicate lookup was ignored")
	}
}

func TestPublishNeedsInfo(t *testing.T) {
	const line = "Labeled `needs-info` until the report is complete."
	tests := []struct {
		name       string
		mode       features.Mode
		opts       string
		typ        string
		confidence float64
		labels     []string
		missing    []string
		decided    map[string]float64
		repoLacks  bool
		onIssue    bool
		want       []string
		line       bool
		note       string
	}{
		{"set", features.ModeApply, `{"needs_info_label":"Needs-Info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			false, false, []string{"bug", "needs-info"}, true, ""},
		{"option off", features.ModeApply, `{}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			false, false, []string{"bug"}, false, ""},
		{"suggest", features.ModeSuggest, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			false, false, nil, false, ""},
		{"not a bug", features.ModeApply, `{"needs_info_label":"needs-info"}`, featurekit.TypeFeature, 0.9, []string{"docs"}, []string{"Version"}, nil,
			false, false, []string{"docs"}, false, ""},
		{"nothing missing", features.ModeApply, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{" "}, nil,
			false, false, []string{"bug"}, false, ""},
		{"not confident", features.ModeApply, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.5, []string{"bug"}, []string{"Version"}, nil,
			false, false, nil, false, ""},
		{"not confident, missing decided", features.ModeApply, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.5, []string{"bug"},
			[]string{"Version"}, map[string]float64{"Version": 0.8}, false, false, []string{"needs-info"}, true, ""},
		{"not confident, missing unlikely", features.ModeApply, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.5, []string{"bug"},
			[]string{"Version"}, map[string]float64{"Version": 0.6}, false, false, nil, false, ""},
		{"repository lacks it", features.ModeApply, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			true, false, []string{"bug"}, false, `"needs-info" is not a label of the repository`},
		{"past max_labels and the denylist", features.ModeApply, `{"needs_info_label":"needs-info","max_labels":1,"label_denylist":["needs-info"]}`,
			featurekit.TypeBug, 0.9, []string{"bug", "docs"}, []string{"Version"}, nil, false, false, []string{"bug", "needs-info"}, true, ""},
		{"on the issue already", features.ModeApply, `{"needs_info_label":"needs-info"}`, featurekit.TypeBug, 0.9, []string{"bug"}, []string{"Version"}, nil,
			false, true, []string{"bug"}, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			if !tt.repoLacks {
				f.SetLabels(repoA, forge.Label{Name: "bug"}, forge.Label{Name: "docs"}, forge.Label{Name: "needs-info"})
			}
			if tt.onIssue {
				f.AddLabelAs(repoA, is.Number, "carol", "needs-info")
			}
			res := featurekit.TriageResult{Type: tt.typ, Confidence: tt.confidence, Summary: "s", Labels: tt.labels,
				Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{}, AssigneeCandidates: []featurekit.AssigneeCandidate{},
				MissingInformation: tt.missing}
			if tt.decided != nil {
				res.Decisions = &featurekit.Decisions{Model: "judge", Depth: featurekit.DepthThorough, Threshold: 0.7, Missing: tt.decided}
			}
			raw, _ := json.Marshal(res)
			p, err := New().Publish(t.Context(), f, repo, job(is, tt.mode, tt.opts), raw, false)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(p.Labels, tt.want) {
				t.Errorf("labels = %v, want %v", p.Labels, tt.want)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if tt.mode == features.ModeApply && !tt.onIssue && !slices.Equal(got.Labels, nonNil(tt.want)) {
				t.Errorf("issue labels = %v, want %v", got.Labels, tt.want)
			}
			if strings.Contains(p.Body, line) != tt.line {
				t.Errorf("body has the needs-info line: %v, want %v:\n%s", !tt.line, tt.line, p.Body)
			}
			if tt.note != "" && !strings.Contains(strings.Join(p.Notes, "\n"), tt.note) {
				t.Errorf("notes %q lack %q", p.Notes, tt.note)
			}
			if f.Calls("RemoveLabel") != 0 {
				t.Error("a label was removed")
			}
		})
	}
}

func TestPublishCommentOption(t *testing.T) {
	type variant int
	const (
		labelsOnly variant = iota
		duplicates
		missing
		held
		nothing
	)
	tests := []struct {
		name    string
		mode    features.Mode
		comment string
		variant variant
		dryRun  bool
		// existing is an earlier triage comment on the issue.
		existing bool
		// posted is the preview's Posted: anything written to the forge.
		posted bool
		labels []string
		// note explains a skipped comment; "" when the comment is posted.
		note string
	}{
		{"always, labels only", features.ModeApply, "always", labelsOnly, false, false, true, []string{"bug"}, ""},
		{"default, labels only", features.ModeApply, "", labelsOnly, false, false, true, []string{"bug"}, ""},
		{"when_needed, labels only", features.ModeApply, "when_needed", labelsOnly, false, false, true, []string{"bug"},
			"comment option is when_needed"},
		{"never, labels only", features.ModeApply, "never", labelsOnly, false, false, true, []string{"bug"},
			"The repository's comment option is never; no comment was posted."},
		{"when_needed, duplicates", features.ModeApply, "when_needed", duplicates, false, false, true, []string{"bug"}, ""},
		{"never, duplicates", features.ModeApply, "never", duplicates, false, false, true, []string{"bug"}, "is never"},
		{"when_needed, missing information", features.ModeApply, "when_needed", missing, false, false, true, []string{"bug"}, ""},
		{"when_needed, labels held back", features.ModeApply, "when_needed", held, false, false, true, nil, ""},
		{"never, labels held back", features.ModeApply, "never", held, false, false, false, nil, "is never"},
		{"when_needed, nothing applied", features.ModeApply, "when_needed", nothing, false, false, true, nil, ""},
		{"never, nothing applied", features.ModeApply, "never", nothing, false, false, false, nil, "is never"},
		{"suggest ignores never", features.ModeSuggest, "never", labelsOnly, false, false, true, nil, ""},
		{"suggest ignores when_needed", features.ModeSuggest, "when_needed", labelsOnly, false, false, true, nil, ""},
		{"dry run, when_needed", features.ModeApply, "when_needed", labelsOnly, true, false, false, []string{"bug"}, "is when_needed"},
		{"dry run, always", features.ModeApply, "always", labelsOnly, true, false, false, []string{"bug"}, ""},
		{"never keeps an earlier comment", features.ModeApply, "never", labelsOnly, false, true, true, []string{"bug"}, "is never"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, repo, is := publishSetup(t)
			s := forge.IssueSubject(is.Number)
			if tt.existing {
				f.AddComment(repoA, s, bot, forge.MarkerText(Marker)+"\nold triage")
			}
			res := featurekit.TriageResult{Type: featurekit.TypeBug, Confidence: 0.9, Summary: "s", Labels: []string{"bug"},
				Duplicates: []featurekit.TriageDuplicate{}, SuspectedArea: []string{}, AssigneeCandidates: []featurekit.AssigneeCandidate{},
				MissingInformation: []string{}}
			switch tt.variant {
			case duplicates:
				res.Duplicates = []featurekit.TriageDuplicate{{Number: 1, Reason: "same panic"}}
			case missing:
				res.MissingInformation = []string{"The exact version"}
			case held:
				res.Confidence = 0.5
			case nothing:
				f.AddLabelAs(repoA, is.Number, "carol", "bug")
			case labelsOnly:
			}
			raw, _ := json.Marshal(res)
			opts := `{}`
			if tt.comment != "" {
				opts = `{"comment":"` + tt.comment + `"}`
			}
			p, err := New().Publish(t.Context(), f, repo, job(is, tt.mode, opts), raw, tt.dryRun)
			if err != nil {
				t.Fatal(err)
			}
			skipped := tt.note != ""
			if p.NoComment != skipped || p.Posted != tt.posted {
				t.Errorf("no_comment %v posted %v, want %v and %v", p.NoComment, p.Posted, skipped, tt.posted)
			}
			// The body is rendered either way, so the preview shows what
			// the comment would have said.
			if !strings.Contains(p.Body, "OakAssistant triage") {
				t.Errorf("body = %q", p.Body)
			}
			if !slices.Equal(p.Labels, tt.labels) {
				t.Errorf("preview labels = %v, want %v", p.Labels, tt.labels)
			}
			notes := strings.Join(p.Notes, "\n")
			if tt.note != "" && !strings.Contains(notes, tt.note) {
				t.Errorf("notes %q lack %q", p.Notes, tt.note)
			}
			if !skipped && strings.Contains(notes, "comment option") {
				t.Errorf("notes mention the comment option: %q", p.Notes)
			}
			if len(p.FollowUps) != 1 {
				t.Errorf("follow-ups = %+v", p.FollowUps)
			}
			if tt.dryRun {
				for _, m := range []string{"UpsertComment", "AddLabels", "SetAssignees", "SetIssueType"} {
					if n := f.Calls(m); n != 0 {
						t.Errorf("dry run called %s", m)
					}
				}
				return
			}
			if n := f.Calls("UpsertComment"); (n == 1) == skipped {
				t.Errorf("UpsertComment called %d times, want the comment skipped %v", n, skipped)
			}
			cs := f.Comments(repoA, s)
			switch {
			case tt.existing:
				if len(cs) != 1 || !strings.HasSuffix(cs[0].Body, "\nold triage") {
					t.Errorf("the earlier comment changed: %+v", cs)
				}
			case !skipped && (len(cs) != 1 || p.URL == ""):
				t.Errorf("comments = %+v url %q", cs, p.URL)
			case skipped && (len(cs) != 0 || p.URL != ""):
				t.Errorf("comments = %+v url %q", cs, p.URL)
			}
			got, _ := f.GetIssue(t.Context(), repoA, is.Number)
			if tt.mode == features.ModeApply && tt.variant != nothing && !slices.Equal(got.Labels, nonNil(tt.labels)) {
				t.Errorf("issue labels = %v, want %v", got.Labels, tt.labels)
			}
		})
	}
}
