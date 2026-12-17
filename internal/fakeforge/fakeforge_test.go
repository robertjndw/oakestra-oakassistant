package fakeforge

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/github"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/runner"
)

var repo = forge.Repo{Owner: "acme", Name: "calc"}

type env struct {
	t   *testing.T
	srv *Server
	url string
	gh  *github.Client
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	srv, err := New(t.Context(), Options{Owner: repo.Owner, Name: repo.Name, Model: "demo-model", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	gh, err := github.New(forge.Connection{ID: "c1", BaseURL: ts.URL + APIPath, Config: map[string]string{"app_id": strconv.Itoa(AppID)}},
		srv.PrivateKeyPEM(), forge.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, srv: srv, url: ts.URL, gh: gh}
}

// control calls the control API and decodes its answer into out.
func (e *env) control(method, path string, body, out any, want int) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(e.t.Context(), method, e.url+FakePath+path, r)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		e.t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, resp.StatusCode, want, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatal(err)
		}
	}
}

func allOK(t *testing.T, what string, checks []forge.Check) {
	t.Helper()
	for _, c := range checks {
		if !c.OK {
			t.Errorf("%s: check %s failed: %s", what, c.ID, c.Message)
		}
	}
}

// TestAppManifestFlow walks the App manifest flow as a browser and the
// server would: post the form, follow nothing, convert the code.
func TestAppManifestFlow(t *testing.T) {
	e := newEnv(t)
	reg, err := github.AppManifest(e.url+APIPath, "acme", "", false, "http://dash.example/setup", "state-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, reg.URL, strings.NewReader(url.Values{"manifest": {reg.Manifest}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := browser.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.StatusCode != http.StatusFound || back.Host != "dash.example" || back.Path != "/setup" ||
		back.Query().Get("state") != "state-0123456789abcdef" || back.Query().Get("code") == "" {
		t.Fatalf("answer = %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	app, err := github.ConvertManifest(t.Context(), nil, e.url+APIPath, back.Query().Get("code"))
	if err != nil {
		t.Fatal(err)
	}
	if app.AppID != strconv.Itoa(AppID) || app.Slug != AppSlug || !bytes.Equal(app.PrivateKey, bytes.TrimSpace(e.srv.PrivateKeyPEM())) {
		t.Fatalf("app = %s %s", app.AppID, app.Slug)
	}
	if _, err := github.ConvertManifest(t.Context(), nil, e.url+APIPath, back.Query().Get("code")); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("second conversion err = %v", err)
	}
}

// TestGitHubClientAndCheckout drives the fake with the real GitHub client
// and the runner's checkout: the App signs in, the repository is readable
// with narrowed tokens, a pull request opened through the control API
// shows up with its files, and its head is fetched over HTTP with the
// clone credentials the client mints.
func TestGitHubClientAndCheckout(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	checks, err := e.gh.VerifyConnection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allOK(t, "connection", checks)
	// GraphQL is served beside the /api/v3 base, where the client looks.
	if types, err := e.gh.ListIssueTypes(ctx, repo); err != nil || len(types) != len(seedIssueTypes) {
		t.Errorf("issue types = %v, %v", types, err)
	}
	if checks, err = e.gh.VerifyRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	allOK(t, "repository", checks)
	d, err := e.gh.Discover(ctx)
	if err != nil || len(d.Repositories) != 1 || d.Repositories[0].Repo != repo {
		t.Fatalf("discover = %+v, %v", d, err)
	}
	owners, err := e.gh.Codeowners(ctx, repo)
	if err != nil || !strings.Contains(owners, "*.go @"+Codeowner) {
		t.Errorf("codeowners = %q, %v", owners, err)
	}
	br, err := e.gh.DefaultBranch(ctx, repo)
	if err != nil || br.Name != "main" || len(br.SHA) != 40 {
		t.Fatalf("default branch = %+v, %v", br, err)
	}

	var opened struct {
		Number  int    `json:"number"`
		HeadSHA string `json:"head_sha"`
	}
	e.control(http.MethodPost, "/pulls", map[string]string{"title": "Add a function", "user": "erin"}, &opened, http.StatusCreated)
	pr, err := e.gh.GetPull(ctx, repo, opened.Number)
	if err != nil || pr.HeadSHA != opened.HeadSHA || pr.BaseSHA != br.SHA || pr.IsFork || pr.BaseRef != "main" {
		t.Fatalf("pull = %+v, %v", pr, err)
	}
	diff, err := e.gh.GetPullDiff(ctx, repo, opened.Number)
	if err != nil || len(diff.Files) != 1 || diff.Files[0].Path != "calc.go" || diff.Files[0].Additions != 5 ||
		!strings.HasPrefix(diff.Files[0].Patch, "@@ ") {
		t.Fatalf("diff = %+v, %v", diff, err)
	}

	creds, err := e.gh.CloneCredentials(ctx, repo, true)
	if err != nil {
		t.Fatal(err)
	}
	if creds.URL != e.url+"/acme/calc.git" {
		t.Errorf("clone URL %s", creds.URL)
	}
	dir := filepath.Join(t.TempDir(), "repo")
	spec := jobapi.Repo{FullName: repo.FullName(), CloneURL: creds.URL, CloneUsername: creds.Username, CloneToken: creds.Token,
		HeadSHA: pr.HeadSHA, BaseSHA: pr.BaseSHA, BaseRef: "main"}
	if err := runner.Checkout(ctx, spec, dir); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(dir, "calc.go"))
	if err != nil || !strings.Contains(string(src), "func Times1(") {
		t.Fatalf("checkout calc.go = %q, %v", src, err)
	}

	bad := spec
	bad.CloneToken = "ghs_wrong"
	if err := runner.Checkout(ctx, bad, filepath.Join(t.TempDir(), "bad")); err == nil {
		t.Error("a clone with a wrong token worked")
	}
	// A token without contents read is refused too, as on GitHub.
	noContents := e.mintToken(t, perms{"issues": "read"})
	bad.CloneToken = noContents
	if err := runner.Checkout(ctx, bad, filepath.Join(t.TempDir(), "bad2")); err == nil {
		t.Error("a clone with an issues-only token worked")
	}

	var pushed struct {
		HeadSHA string `json:"head_sha"`
	}
	e.control(http.MethodPost, "/pulls/"+strconv.Itoa(opened.Number)+"/commits", nil, &pushed, http.StatusCreated)
	pr, err = e.gh.GetPull(ctx, repo, opened.Number)
	if err != nil || pr.HeadSHA != pushed.HeadSHA || pushed.HeadSHA == opened.HeadSHA {
		t.Fatalf("pull after push = %+v, %v", pr, err)
	}
	spec.HeadSHA = pr.HeadSHA
	dir2 := filepath.Join(t.TempDir(), "repo2")
	if err := runner.Checkout(ctx, spec, dir2); err != nil {
		t.Fatal(err)
	}
}

type perms map[string]string

// mintToken mints an installation token narrowed to the repository and
// p, signing the App JWT itself so the narrowing is exactly p.
func (e *env) mintToken(t *testing.T, p perms) string {
	t.Helper()
	block, _ := pem.Decode(e.srv.PrivateKeyPEM())
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	now := time.Now()
	claims, _ := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(5 * time.Minute).Unix(), "iss": strconv.Itoa(AppID)})
	signing := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"repositories": []string{repo.Name}, "permissions": p})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, e.url+APIPath+"/app/installations/1/access_tokens", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+signing+"."+enc.EncodeToString(sig))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Token == "" {
		t.Fatalf("mint: HTTP %d, %v", resp.StatusCode, err)
	}
	return out.Token
}

// TestModelServer runs the endpoint self-checks and each feature's agent
// loop against the scripted model, over a real checkout.
func TestModelServer(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	cfg := llm.Config{BaseURL: e.url + ModelPath, APIKey: e.srv.ModelKey(), Model: "demo-model"}
	for _, c := range llm.VerifyConfig(ctx, cfg, nil) {
		if !c.OK {
			t.Errorf("model check %s: %s", c.ID, c.Message)
		}
	}
	wrong := cfg
	wrong.APIKey = "sk-wrong"
	if c := llm.VerifyConfig(ctx, wrong, nil); c[0].OK {
		t.Error("a wrong model key was accepted")
	}

	var opened struct {
		Number int `json:"number"`
	}
	e.control(http.MethodPost, "/pulls", map[string]string{"title": "Add a function", "user": "erin"}, &opened, http.StatusCreated)
	pr, err := e.gh.GetPull(ctx, repo, opened.Number)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := e.gh.CloneCredentials(ctx, repo, true)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "repo")
	if err := runner.Checkout(ctx, jobapi.Repo{CloneURL: creds.URL, CloneToken: creds.Token, HeadSHA: pr.HeadSHA,
		BaseSHA: pr.BaseSHA, BaseRef: "main"}, dir); err != nil {
		t.Fatal(err)
	}
	inputs, _ := json.Marshal(featurekit.ReviewInputs{ChangedFiles: []featurekit.ChangedFile{{Path: "calc.go", Status: "modified", Additions: 5}}})

	runFeature := func(feature string, spec jobapi.Spec) json.RawMessage {
		t.Helper()
		kit, _ := featurekit.Lookup(feature)
		spec.Feature = feature
		p, err := kit.Prompt(ctx, spec, featurekit.Workspace{Dir: dir, Git: runner.Git(dir)})
		if err != nil {
			t.Fatal(err)
		}
		tools, err := agent.ReadOnlyTools(dir)
		if err != nil {
			t.Fatal(err)
		}
		loop := &agent.Loop{Client: llm.New(cfg), Model: cfg.Model, System: p.System, User: p.User, Tools: tools,
			ResultSchema: kit.Schema()}
		out, err := loop.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if out.Stop != agent.StopFinished || out.Transcript.ToolCalls < 1 {
			t.Fatalf("%s: stop %s (%s) after %d tool calls", feature, out.Stop, out.Detail, out.Transcript.ToolCalls)
		}
		return out.Result
	}

	var review featurekit.ReviewResult
	_ = json.Unmarshal(runFeature(featurekit.PRReviewID, jobapi.Spec{Repo: jobapi.Repo{HeadSHA: pr.HeadSHA, BaseSHA: pr.BaseSHA,
		BaseRef: "main", HeadRef: pr.HeadRef}, Subject: jobapi.Subject{Kind: jobapi.SubjectPull, Number: pr.Number, Title: pr.Title},
		Inputs: inputs}), &review)
	diff, _ := e.gh.GetPullDiff(ctx, repo, pr.Number)
	lines := forge.ChangedLines(diff)
	if len(review.Findings) != 2 || lines[review.Findings[0].Path][review.Findings[0].Line] == 0 ||
		review.Findings[1].Path != "README.md" {
		t.Errorf("review findings = %+v, changed lines %v", review.Findings, lines)
	}

	issue := jobapi.Spec{Repo: jobapi.Repo{DefaultRef: "main"}, Subject: jobapi.Subject{Kind: jobapi.SubjectIssue, Number: 2, Title: "Add is wrong"}}
	var triage featurekit.TriageResult
	_ = json.Unmarshal(runFeature(featurekit.IssueTriageID, issue), &triage)
	if triage.Type != featurekit.TypeBug || len(triage.AssigneeCandidates) != 1 || triage.AssigneeCandidates[0].Login != Codeowner {
		t.Errorf("triage = %+v", triage)
	}
	runFeature(featurekit.BugEnrichmentID, issue)
}

func TestGitRefusesPushAndStrangers(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		path, auth string
		want       int
	}{
		{"/acme/calc.git/info/refs?service=git-upload-pack", "", http.StatusUnauthorized},
		{"/acme/calc.git/info/refs?service=git-upload-pack", "Basic eC1hY2Nlc3MtdG9rZW46bm9wZQ==", http.StatusNotFound},
		{"/acme/calc.git/info/refs?service=git-receive-pack", "", http.StatusForbidden},
		{"/acme/other.git/info/refs?service=git-upload-pack", "", http.StatusUnauthorized},
	} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, e.url+c.path, http.NoBody)
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("%s with %q: HTTP %d, want %d", c.path, c.auth, resp.StatusCode, c.want)
		}
	}
}

// TestDecisionModel answers a Fast triage's questions so that it
// completes, lists the decision model, and switches it off on request.
func TestDecisionModel(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	srv, err := New(t.Context(), Options{Owner: repo.Owner, Name: repo.Name, Model: "demo-model", DecisionModel: "demo-judge",
		DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	e := &env{t: t, srv: srv, url: ts.URL}
	var app appJSON
	e.control(http.MethodGet, "/app", nil, &app, http.StatusOK)
	if app.DecisionModel != "demo-judge" {
		t.Fatalf("app = %+v", app)
	}
	cfg := llm.Config{BaseURL: ts.URL + ModelPath, APIKey: srv.ModelKey(), Model: "demo-judge", MaxRetries: -1}
	infos, err := llm.New(cfg).ListModelInfo(t.Context())
	judge := slices.IndexFunc(infos, func(m llm.ModelInfo) bool { return m.ID == "demo-judge" })
	if err != nil || len(infos) != 2 || judge < 0 || !slices.Equal(infos[judge].Capabilities, []string{llm.CapabilityDecisions}) {
		t.Fatalf("models = %+v, %v", infos, err)
	}

	threshold := 0.7
	in, _ := json.Marshal(featurekit.TriageInputs{Labels: []featurekit.LabelInfo{{Name: "bug"}, {Name: "documentation"}},
		MaxLabels: 3, Depth: featurekit.DepthFast, MinConfidence: &threshold})
	spec := jobapi.Spec{Subject: jobapi.Subject{Kind: jobapi.SubjectIssue, Number: 2, Title: "Add is wrong"}, Inputs: in}
	kit, _ := featurekit.Lookup(featurekit.IssueTriageID)
	dk, ok := kit.(featurekit.Decider)
	if !ok {
		t.Fatal("the triage kit is no Decider")
	}
	plan, err := dk.Questions(spec)
	if err != nil {
		t.Fatal(err)
	}
	req := llm.DecideRequest{Input: plan.Request.Input}
	for _, q := range plan.Request.Questions {
		lq := llm.DecisionQuestion{ID: q.ID, Type: q.Type, Instructions: q.Instructions, Yes: q.Yes, No: q.No, Levels: q.Levels}
		for _, o := range q.Options {
			lq.Options = append(lq.Options, llm.DecisionOption{Name: o.Name, Description: o.Description})
		}
		req.Questions = append(req.Questions, lq)
	}
	resp, err := llm.New(cfg).Decide(t.Context(), llm.DecisionAPISystemOne, req)
	if err != nil {
		t.Fatal(err)
	}
	answers := jobapi.DecideResponse{Answers: map[string]jobapi.DecisionAnswer{}}
	for id, a := range resp.Answers {
		answers.Answers[id] = jobapi.DecisionAnswer{Choice: a.Choice, Yes: a.Yes, Score: a.Score, Probabilities: a.Probabilities}
	}
	d, err := dk.Apply(spec, plan, answers)
	if err != nil || !d.Complete || d.Fields["type"] != featurekit.TypeBug {
		t.Fatalf("decided = %+v, %v", d, err)
	}
	if labels, _ := d.Fields["labels"].([]string); len(labels) != 1 || labels[0] != "bug" {
		t.Errorf("labels = %v", d.Fields["labels"])
	}

	e.control(http.MethodPost, "/decisions", map[string]bool{"enabled": false}, nil, http.StatusOK)
	_, err = llm.New(cfg).Decide(t.Context(), llm.DecisionAPISystemOne, req)
	if le, ok := errors.AsType[*llm.Error](err); !ok || le.Status != http.StatusNotImplemented {
		t.Errorf("switched off: %v", err)
	}
	e.control(http.MethodPost, "/decisions", map[string]bool{"enabled": true}, nil, http.StatusOK)
	if _, err := llm.New(cfg).Decide(t.Context(), llm.DecisionAPIDecisions, req); err != nil {
		t.Errorf("/decisions after switching back on: %v", err)
	}
}

// TestFixFlow drives what fix issue needs of the fake through the real
// GitHub client: the control routes for people (assigning, reacting,
// reviewing, merging) and the bot's commits, which must become real
// commits that a runner fetches over git.
func TestFixFlow(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	var created struct {
		Number int `json:"number"`
	}
	e.control(http.MethodPost, "/issues", map[string]string{"title": "Add is wrong", "user": "erin"}, &created, http.StatusCreated)
	n := strconv.Itoa(created.Number)
	var as struct {
		Assignees []string `json:"assignees"`
	}
	e.control(http.MethodPost, "/issues/"+n+"/assignees", map[string][]string{"logins": {Handle, "bob"}}, &as, http.StatusOK)
	if is, err := e.gh.GetIssue(ctx, repo, created.Number); err != nil || !slices.Equal(is.Assignees, []string{Handle, "bob"}) {
		t.Fatalf("issue after assigning = %+v, %v", is, err)
	}
	e.control(http.MethodDelete, "/issues/"+n+"/assignees", map[string][]string{"logins": {"BOB"}}, &as, http.StatusOK)
	if !slices.Equal(as.Assignees, []string{Handle}) {
		t.Errorf("assignees after removing = %v", as.Assignees)
	}
	e.control(http.MethodPost, "/issues/999/assignees", map[string][]string{"logins": {"bob"}}, nil, http.StatusNotFound)

	plan, err := e.gh.UpsertComment(ctx, repo, forge.IssueSubject(created.Number), "oakassistant:fix_issue", "the plan")
	if err != nil {
		t.Fatal(err)
	}
	e.control(http.MethodPost, "/comments/"+strconv.FormatInt(plan.ID, 10)+"/reactions",
		map[string]string{"user": "dave", "permission": "write", "content": "+1"}, nil, http.StatusCreated)
	rs, err := e.gh.ListCommentReactions(ctx, repo, plan.ID)
	if err != nil || len(rs) != 1 || rs[0].Login != "dave" || rs[0].Reaction != forge.ReactionThumbsUp || rs[0].At.IsZero() {
		t.Fatalf("reactions = %+v, %v", rs, err)
	}
	if p, err := e.gh.UserPermission(ctx, repo, "dave"); err != nil || p < forge.PermissionWrite {
		t.Errorf("dave's permission = %v, %v", p, err)
	}

	main, err := e.gh.DefaultBranch(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	branch := "oakassistant/issue-" + n
	first, err := e.gh.CommitFiles(ctx, repo, forge.NewCommit{Branch: branch, ParentSHA: main.SHA, Message: "fix: add\n\nCloses #" + n,
		Files: []forge.FileChange{{Path: "calc.go", Mode: forge.ModeFile, Content: []byte("package calc\n// fixed\n")},
			{Path: "fix/new_test.go", Mode: forge.ModeFile, Content: []byte("package fix\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	pr, err := e.gh.OpenPull(ctx, repo, forge.NewPull{Title: "fix: add", Body: "Closes #" + n, Head: branch, Base: "main", Draft: true})
	if err != nil || pr.HeadSHA != first {
		t.Fatalf("open pull = %+v, %v", pr, err)
	}
	second, err := e.gh.CommitFiles(ctx, repo, forge.NewCommit{Branch: branch, ParentSHA: first, Message: "fix: address review feedback",
		Files: []forge.FileChange{{Path: "fix/new_test.go", Deleted: true}}})
	if err != nil {
		t.Fatal(err)
	}
	// What the API reported is what git serves: a runner checks out the
	// pull request's head by SHA, with the history behind it.
	pr, err = e.gh.GetPull(ctx, repo, pr.Number)
	if err != nil || pr.HeadSHA != second || pr.HeadRef != branch {
		t.Fatalf("pull after the second commit = %+v, %v", pr, err)
	}
	creds, err := e.gh.CloneCredentials(ctx, repo, true)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "repo")
	if err := runner.Checkout(ctx, jobapi.Repo{CloneURL: creds.URL, CloneToken: creds.Token, HeadSHA: pr.HeadSHA, HeadRef: pr.HeadRef,
		BaseSHA: pr.BaseSHA, BaseRef: "main"}, dir); err != nil {
		t.Fatal(err)
	}
	if src, err := os.ReadFile(filepath.Join(dir, "calc.go")); err != nil || string(src) != "package calc\n// fixed\n" {
		t.Errorf("calc.go at the head = %q, %v", src, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "fix", "new_test.go")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the deleted file is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "calc_test.go")); err != nil {
		t.Errorf("an untouched file of main is missing: %v", err)
	}
	var file struct {
		Content string `json:"content"`
	}
	e.control(http.MethodGet, "/files?ref="+url.QueryEscape(branch)+"&path=calc.go", nil, &file, http.StatusOK)
	if file.Content != "package calc\n// fixed\n" {
		t.Errorf("GET /files = %q", file.Content)
	}
	e.control(http.MethodGet, "/files?ref="+first+"&path=fix/new_test.go", nil, &file, http.StatusOK)
	e.control(http.MethodGet, "/files?ref=-x&path=calc.go", nil, nil, http.StatusUnprocessableEntity)

	p := strconv.Itoa(pr.Number)
	var inline struct {
		ID int64 `json:"id"`
	}
	e.control(http.MethodPost, "/pulls/"+p+"/review-comments", map[string]any{"user": "bob", "path": "calc.go", "line": 2,
		"body": "Say what was fixed."}, &inline, http.StatusCreated)
	e.control(http.MethodPost, "/pulls/"+p+"/reviews", map[string]string{"user": "bob", "event": "REQUEST_CHANGES",
		"body": "Is the test needed?"}, nil, http.StatusCreated)
	fbs, err := e.gh.ListPullFeedback(ctx, repo, pr.Number)
	if err != nil || len(fbs) != 2 {
		t.Fatalf("feedback = %+v, %v", fbs, err)
	}
	var in, rv forge.Feedback
	for _, fb := range fbs {
		if fb.Kind == forge.FeedbackInline {
			in = fb
		} else {
			rv = fb
		}
	}
	if in.ID != inline.ID || in.Author != "bob" || in.Path != "calc.go" || in.Line != 2 ||
		rv.State != forge.ReviewChangesRequested || rv.Body != "Is the test needed?" {
		t.Errorf("feedback = %+v", fbs)
	}
	if err := e.gh.AddReaction(ctx, repo, forge.ReactionTarget{Subject: forge.PullSubject(pr.Number), CommentID: in.ID, Inline: true},
		forge.ReactionThumbsUp); err != nil {
		t.Fatal(err)
	}
	if err := e.gh.ReplyFeedback(ctx, repo, pr.Number, rv, "Yes, it covers the fix."); err != nil {
		t.Fatal(err)
	}
	var got subjectJSON
	e.control(http.MethodGet, "/pulls/"+p, nil, &got, http.StatusOK)
	if got.HeadRef != branch || !got.Draft || got.User == "" || got.Body != "Closes #"+n || len(got.ReviewComments) != 1 ||
		!slices.Contains(got.Reactions, "review-comment-"+strconv.FormatInt(in.ID, 10)+":+1") ||
		!slices.ContainsFunc(got.Comments, func(c commentJSON) bool { return c.Body == "Yes, it covers the fix." }) {
		t.Errorf("pull request = %+v", got)
	}

	e.control(http.MethodPost, "/pulls/"+p+"/merge", nil, nil, http.StatusOK)
	e.control(http.MethodPost, "/pulls/"+p+"/close", nil, nil, http.StatusConflict)
	if pr, err := e.gh.GetPull(ctx, repo, pr.Number); err != nil || !pr.Merged || pr.State != forge.StateClosed {
		t.Errorf("pull after the merge = %+v, %v", pr, err)
	}
}

// TestRecorderAndIssueList covers the two control routes a smoke run uses to
// count what a workflow did: the calls an integration made and the issues.
func TestRecorderAndIssueList(t *testing.T) {
	e := newEnv(t)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, e.url+RecorderPath+"api/alert?x=1", strings.NewReader(`{"a":1}`))
	req.Header.Set("Authorization", "Bearer secret-value")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recorder answered %d", resp.StatusCode)
	}
	var calls struct {
		Calls []recordedCall `json:"calls"`
	}
	e.control(http.MethodGet, "/calls", nil, &calls, http.StatusOK)
	want := recordedCall{Method: "POST", Path: "/recorder/api/alert", Query: "x=1", Body: `{"a":1}`, Bearer: true}
	if len(calls.Calls) != 1 || calls.Calls[0] != want {
		t.Fatalf("calls = %+v, want [%+v]", calls.Calls, want)
	}
	if strings.Contains(fmt.Sprint(calls.Calls), "secret-value") {
		t.Error("the credential was kept")
	}
	e.control(http.MethodDelete, "/calls", nil, nil, http.StatusNoContent)
	e.control(http.MethodGet, "/calls", nil, &calls, http.StatusOK)
	if len(calls.Calls) != 0 {
		t.Errorf("calls after delete = %+v", calls.Calls)
	}

	var before, after struct {
		Issues []issueListItem `json:"issues"`
	}
	e.control(http.MethodGet, "/issues", nil, &before, http.StatusOK)
	e.control(http.MethodPost, "/issues", map[string]string{"title": "T", "user": "alice"}, nil, http.StatusCreated)
	e.control(http.MethodGet, "/issues", nil, &after, http.StatusOK)
	if len(after.Issues) != len(before.Issues)+1 || after.Issues[len(after.Issues)-1].Title != "T" {
		t.Errorf("issues before %d, after %+v", len(before.Issues), after.Issues)
	}
}
