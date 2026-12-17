package e2e

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/integrations"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/schedule"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers/webhook"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// itemLessDef decodes a workflow without an item, which names no
// repositories of its own.
func itemLessDef(t *testing.T, y string) *workflow.Definition {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// runOf returns the one run of a workflow without an item.
func (f *flow) runOf(wf engine.Workflow) engine.Run {
	f.t.Helper()
	list, err := f.eng.ListRuns(f.t.Context(), engine.RunFilter{WorkflowID: wf.ID})
	if err != nil {
		f.t.Fatal(err)
	}
	if len(list) != 1 {
		f.t.Fatalf("%d runs of %s, want 1", len(list), wf.Name)
	}
	return list[0]
}

const alertsFlow = `name: Alerts
triggers: [{id: alerts, event: webhook.received}]
steps:
  - id: sum
    uses: agent
    with:
      workspace: none
      prompt: 'Summarize the alert {{ event.body.alert }} for the on-call team.'
      output: {answer: string}
`

// TestFlowSignedWebhookToBareAgent calls a workflow's webhook with a body
// signed with its secret; the run's agent works without a workspace (no
// checkout, no clone token, no tools) and the run ends done. A repeated
// delivery starts nothing.
func TestFlowSignedWebhookToBareAgent(t *testing.T) {
	f := newDocsFlow(t, flowOpts{})
	f.files = map[string]string{}
	f.finish = `{"answer":"The disk is full."}`
	wf := f.save(itemLessDef(t, alertsFlow))
	secret := "a-webhook-secret-for-the-test"
	if err := f.eng.SetTriggerSecret(t.Context(), wf.ID, "alerts", secret); err != nil {
		t.Fatal(err)
	}
	infos, err := f.eng.TriggerInfos(t.Context(), wf.ID)
	if err != nil || len(infos) != 1 || infos[0].Path == "" || !infos[0].HasSecret {
		t.Fatalf("triggers = %+v, %v", infos, err)
	}
	mux := http.NewServeMux()
	mux.Handle(webhook.PathPrefix+"{id}", webhook.NewHandler(f.eng.TriggerHost(), nil, nil))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	body := `{"alert":"disk full on node-3"}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	send := func() int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+infos[0].Path, strings.NewReader(body))
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		req.Header.Set("X-GitHub-Delivery", "d-1")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := send(); code != http.StatusAccepted {
		t.Fatalf("webhook answered %d", code)
	}
	f.settle()
	r := f.wantRun(f.runOf(wf), engine.StateDone)
	if !r.ItemLess || r.RepositoryID != "" {
		t.Errorf("run %+v", r)
	}
	if out, _ := f.step(r, "sum").Outputs["output"].(map[string]any); out["answer"] != "The disk is full." {
		t.Errorf("outputs %v", out)
	}
	js := f.jobs()
	if len(js) != 1 || js[0].RepositoryID != "" || js[0].CheckoutRepositoryID != "" {
		t.Fatalf("jobs %+v", js)
	}
	prompts := f.llm.Requests()
	if len(prompts) == 0 {
		t.Fatal("the model was not asked")
	}
	first := prompts[0].Decoded()
	if !strings.Contains(first[0].Content, "no repository or checkout") || strings.Contains(outsideFences(first[1].Content), "disk full on node-3") ||
		!strings.Contains(first[1].Content, "disk full on node-3") {
		t.Errorf("prompt:\n%s\n---\n%s", first[0].Content, first[1].Content)
	}
	if tools := prompts[0].ToolNames(); len(tools) != 1 || tools[0] != "finish" {
		t.Errorf("tools offered: %v", tools)
	}
	if code := send(); code != http.StatusAccepted {
		t.Fatalf("repeat answered %d", code)
	}
	f.settle()
	f.runOf(wf)
	if w := writes(f.fake); len(w) != 0 {
		t.Errorf("writes to oak/app: %v", w)
	}
	f.noSecrets()
}

const tidyFlow = `name: Weekly docs tidy
triggers: [{id: weekly, event: schedule.due, with: {cron: '0 6 * * 1', timezone: Europe/Berlin}}]
steps:
  - id: write
    uses: agent
    with:
      repository: docs:oak/docs
      tools: edit
      prompt: 'Tidy up the docs; the run is due {{ event.scheduled_at }}.'
      output: {title: string, summary: string}
  - id: pr
    uses: forge.open_pull
    with:
      repository: docs:oak/docs
      changes: '{{ steps.write.changes }}'
      title: '{{ steps.write.output.title }}'
      body: '{{ steps.write.output.summary }}'
      request_review: false
`

// TestFlowScheduleEditsANamedRepository fires a schedule; its agent edits a
// checkout of the repository it names and forge.open_pull commits the
// change to a claimed branch there. A second tick for the same due time
// starts nothing.
func TestFlowScheduleEditsANamedRepository(t *testing.T) {
	f := newDocsFlow(t, flowOpts{})
	wf := f.save(itemLessDef(t, tidyFlow))
	r := schedule.NewRunner(f.eng.TriggerHost(), nil)
	r.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	for range 2 {
		if err := r.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	f.settle()
	run := f.wantRun(f.runOf(wf), engine.StateDone)
	if run.WorkflowID != wf.ID || !run.ItemLess {
		t.Fatalf("run %+v", run)
	}
	pulls := f.docs.OpenedPulls(repoDocs)
	if len(pulls) != 1 || !strings.HasPrefix(pulls[0].HeadRef, "oakassistant/run-") || pulls[0].Title != "Document retries" {
		t.Fatalf("docs pull requests %+v", pulls)
	}
	commits := f.docs.Commits(repoDocs)
	if len(commits) != 1 || commits[0].Parent != f.docsBase || commits[0].Branch != pulls[0].HeadRef {
		t.Fatalf("docs commits %+v", commits)
	}
	js := f.jobs()
	if len(js) != 1 || js[0].RepositoryID != f.docsRepo.ID || js[0].CheckoutRepositoryID != f.docsRepo.ID {
		t.Fatalf("jobs %+v", js)
	}
	if w := writes(f.fake); len(w) != 0 {
		t.Errorf("writes to oak/app: %v", w)
	}
	if w := writes(f.docs); len(w) != 2 || w["CommitFiles"] != 1 || w["OpenPull"] != 1 {
		t.Errorf("writes to oak/docs: %v", w)
	}
	f.noSecrets()
}

const alertIssueFlow = `name: Alert to issue
triggers: [{id: alerts, event: webhook.received}]
steps:
  - id: assess
    uses: agent
    with:
      workspace: none
      prompt: 'Does the alert {{ event.body.alert }} need a person?'
      output: {actionable: boolean, title: string}
  - id: route
    branch:
      cases:
        - name: act
          if: {field: steps.assess.output.actionable, is: true}
          steps:
            - id: issue
              uses: forge.create_issue
              with:
                repository: docs:oak/docs
                title: '{{ steps.assess.output.title }}'
                body: 'Alert: {{ event.body.alert }}'
            - id: tell
              uses: notify.send
              with:
                integration: team-chat
                text: 'New issue {{ steps.issue.url }}'
      else:
        - id: quiet
          uses: notify.send
          with:
            integration: team-chat
            text: Nothing to do.
`

// TestFlowWebhookBranchToIssueAndChat runs webhook, a bare agent, a branch
// on its answer, an issue in a named repository and a message to a chat
// service (a Mattermost-style incoming webhook served by the test). The
// issue's text is defused and the message goes out once.
func TestFlowWebhookBranchToIssueAndChat(t *testing.T) {
	var mu sync.Mutex
	var messages []string
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		messages = append(messages, m.Text)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(chat.Close)

	f := newDocsFlow(t, flowOpts{})
	f.files = map[string]string{}
	f.finish = `{"actionable":true,"title":"Disk full on node-3, @alice"}`
	if _, err := integrations.NewStore(f.db, f.box).Create(t.Context(), integrations.Input{Name: "team-chat", Kind: integrations.KindMattermost,
		Secret: integrations.Secret(chat.URL + "/hooks/abc"), AllowPrivateNetwork: true}); err != nil {
		t.Fatal(err)
	}
	wf := f.save(itemLessDef(t, alertIssueFlow))
	if err := f.eng.SetTriggerSecret(t.Context(), wf.ID, "alerts", "a-webhook-secret-for-the-test"); err != nil {
		t.Fatal(err)
	}
	infos, err := f.eng.TriggerInfos(t.Context(), wf.ID)
	if err != nil || len(infos) != 1 {
		t.Fatalf("triggers = %+v, %v", infos, err)
	}
	mux := http.NewServeMux()
	mux.Handle(webhook.PathPrefix+"{id}", webhook.NewHandler(f.eng.TriggerHost(), nil, nil))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	body := `{"alert":"disk full on node-3"}`
	mac := hmac.New(sha256.New, []byte("a-webhook-secret-for-the-test"))
	mac.Write([]byte(body))
	req, _ := http.NewRequest(http.MethodPost, srv.URL+infos[0].Path, strings.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("webhook answered %d", resp.StatusCode)
	}
	f.settle()
	r := f.wantRun(f.runOf(wf), engine.StateDone)
	if s := f.step(r, "route"); s.Outcome != "act" {
		t.Errorf("route outcome %q", s.Outcome)
	}
	is, err := f.docs.GetIssue(t.Context(), repoDocs, 1)
	if err != nil {
		t.Fatalf("no issue in oak/docs: %v", err)
	}
	if _, err := f.docs.GetIssue(t.Context(), repoDocs, 2); err == nil {
		t.Error("a second issue in oak/docs")
	}
	if strings.Contains(is.Title, "@alice") || !strings.Contains(is.Body, "disk full on node-3") {
		t.Errorf("issue %q / %q", is.Title, is.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(messages) != 1 || !strings.Contains(messages[0], is.URL) {
		t.Errorf("messages %q, want one naming %s", messages, is.URL)
	}
	if w := writes(f.fake); len(w) != 0 {
		t.Errorf("writes to oak/app: %v", w)
	}
	f.noSecrets()
}
