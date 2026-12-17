package fakeforge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

// Paths the fake serves its parts under. APIPath matches what the GitHub
// client expects of GitHub Enterprise Server, so the clone URL it derives
// (the web base, without /api/v3) lands on the git handler.
const (
	APIPath = "/api/v3"
	// GraphQLPath serves the one GraphQL query the GitHub client sends
	// (a repository's issue types).
	GraphQLPath = "/api/graphql"
	ModelPath   = "/v1"
	FakePath    = "/__fake"
)

// AppID and AppSlug identify the fake's GitHub App.
const (
	AppID   = 4242
	AppSlug = "oakassistant-demo"
)

// Seeded people, labels and issue types (GitHub's defaults). Triage's
// scripted answer assigns Codeowner, so it has to be assignable.
var (
	seedLabels     = []string{"bug", "enhancement", "documentation", "question", "good first issue"}
	seedIssueTypes = []string{"Task", "Bug", "Feature"}
	seedPeople     = map[string]string{"alice": "admin", "bob": "write", "carol": "triage", Handle: "read"}
)

// Codeowner owns the Go files in the seeded CODEOWNERS.
const Codeowner = "bob"

// Handle is the seeded account a connection can name as its handle
// (PATCH /admin/v1/connections/{id} {"handle": "oakhelper"}): assigning it
// to an issue hands the issue to fix issue. It is a collaborator with read
// access, which is what GitHub needs to accept it as an assignee, and the
// fake never acts as it.
const Handle = "oakhelper"

// Options configure a Server.
type Options struct {
	// Owner and Name are the seeded repository; the App is installed on
	// Owner.
	Owner, Name string
	// Model is the chat model the fake model server lists.
	Model string
	// DecisionModel, when set, is listed as a decision model, and the
	// model server answers /v1/systemone and /v1/decisions with
	// agenttest.DemoDecide.
	DecisionModel string
	// DataDir is where a fresh directory for the git repositories is
	// made (the system's temporary directory when empty); Close removes
	// it. Nothing survives a restart, like the rest of the fake's state.
	DataDir string
	// Git is the git binary, "git" when empty.
	Git string
}

// Server is the fake forge and model server.
type Server struct {
	o        Options
	gh       *forgetest.GitHub
	llm      *agenttest.Server
	git      *repoGit
	http     *gitHTTP
	modelKey string
	calls    recorder
	tempDir  string

	// mu serializes changes to the repository, which go through one
	// working clone.
	mu      sync.Mutex
	pulls   map[int]string // number to head branch
	commits int
}

// New creates the fake with its seeded repository.
func New(ctx context.Context, o Options) (*Server, error) {
	if o.Owner == "" || o.Name == "" || o.Model == "" {
		return nil, errors.New("fakeforge: owner, name and model are required")
	}
	if !nameRe.MatchString(o.Owner) || !nameRe.MatchString(o.Name) {
		return nil, errors.New("fakeforge: owner and name may hold letters, digits, dots, dashes and underscores only")
	}
	if o.Git == "" {
		o.Git = "git"
	}
	bin, err := exec.LookPath(o.Git)
	if err != nil {
		return nil, fmt.Errorf("fakeforge: git is needed to serve repositories: %w", err)
	}
	s := &Server{o: o, pulls: map[int]string{}}
	if s.tempDir, err = os.MkdirTemp(o.DataDir, "oas-fakeforge-"); err != nil {
		return nil, err
	}
	key := make([]byte, 24)
	_, _ = rand.Read(key)
	s.modelKey = "sk-fake-" + hex.EncodeToString(key)

	s.gh = forgetest.NewLiveGitHub()
	s.gh.AppID, s.gh.Slug, s.gh.Name, s.gh.BasePath = AppID, AppSlug, "OakAssistant demo (fake)", APIPath
	full := o.Owner + "/" + o.Name
	s.gh.AddRepo(full)
	s.gh.AddInstallation(o.Owner)
	s.gh.SetLabels(full, seedLabels...)
	s.gh.SetIssueTypes(full, seedIssueTypes...)
	for login, role := range seedPeople {
		s.gh.SetCollaborator(full, login, role)
	}

	root := filepath.Join(s.tempDir, "git")
	if s.git, err = newRepoGit(ctx, bin, root, filepath.Join(s.tempDir, "work"), o.Owner, o.Name); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.seed(ctx); err != nil {
		s.Close()
		return nil, err
	}
	s.http = newGitHTTP(s.gh, bin, root)
	// What the bot commits and pushes through the Git Data API becomes real
	// in the bare repository, so a later job's runner fetches it over git.
	// The hooks outlive New, so they must not end with its context.
	hookCtx := context.WithoutCancel(ctx)
	s.gh.OnCommit = func(_ string, c forgetest.GHCommit) (string, error) {
		return s.git.commitTree(hookCtx, c)
	}
	s.gh.OnBranch = func(_ string, name, sha string) error {
		return s.git.setRef(hookCtx, "refs/heads/"+name, sha)
	}

	s.llm = agenttest.NewServer()
	s.llm.Models = []string{o.Model}
	s.llm.RequireKey = s.modelKey
	s.llm.MaxRecorded = 200
	s.llm.Respond = agenttest.Demo(agenttest.DemoOptions{Label: "bug", Assignee: Codeowner, AreaFile: "calc.go",
		OffDiffFiles: []string{"README.md", "go.mod"}})
	if o.DecisionModel != "" {
		s.llm.DecisionModels = []string{o.DecisionModel}
		s.llm.Decide = agenttest.DemoDecide("bug")
	}
	return s, nil
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// seed commits a small Go project in three commits on main.
func (s *Server) seed(ctx context.Context) error {
	steps := []struct {
		msg   string
		files map[string]string
	}{
		{"Start the calc library", map[string]string{
			"README.md": "# calc\n\nA tiny calculator library for the OakAssistant demo.\n",
			"go.mod":    "module example.com/calc\n\ngo 1.22\n",
			"calc.go":   calcGo(1),
		}},
		{"Add tests and code owners", map[string]string{
			"calc_test.go":       "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"Add(2, 3) != 5\")\n\t}\n}\n",
			".github/CODEOWNERS": "* @alice\n*.go @" + Codeowner + "\n",
		}},
		{"Add Sub", map[string]string{"calc.go": calcGo(2)}},
	}
	for _, st := range steps {
		if _, err := s.git.commit(ctx, "main", "", st.msg, st.files); err != nil {
			return err
		}
	}
	return s.syncDefaultBranch(ctx)
}

func calcGo(funcs int) string {
	src := "package calc\n\n// Add returns a + b.\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	if funcs > 1 {
		src += "\n// Sub returns a - b.\nfunc Sub(a, b int) int {\n\treturn a - b\n}\n"
	}
	return src
}

// syncDefaultBranch tells the API fake about main's head and files, which
// the contents and branches endpoints answer from.
func (s *Server) syncDefaultBranch(ctx context.Context) error {
	head, err := s.git.head(ctx, "main")
	if err != nil {
		return err
	}
	files, err := s.git.files(ctx, head)
	if err != nil {
		return err
	}
	full := s.full()
	s.gh.SetBranch(full, "main", head, true)
	for p, c := range files {
		s.gh.SetContent(full, p, c)
	}
	return nil
}

func (s *Server) full() string { return s.o.Owner + "/" + s.o.Name }

// Close removes a temporary data directory.
func (s *Server) Close() {
	if s.tempDir != "" {
		_ = os.RemoveAll(s.tempDir)
	}
}

// GitHub is the API fake, for tests that inspect it directly.
func (s *Server) GitHub() *forgetest.GitHub { return s.gh }

// PrivateKeyPEM is the App's private key.
func (s *Server) PrivateKeyPEM() []byte { return s.gh.PrivateKeyPEM() }

// SetDecisions switches the decision routes on or off; off answers 501,
// as a vLLM build without decision support does, so jobs fall back to the
// language model.
func (s *Server) SetDecisions(on bool) {
	status := 0
	if !on {
		status = http.StatusNotImplemented
	}
	s.llm.SetDecideStatus(status)
}

// ModelKey is the API key the model server wants.
func (s *Server) ModelKey() string { return s.modelKey }

// Handler serves every part on one listener.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", httpx.Healthz("oas-fakeforge"))
	mux.Handle(APIPath+"/", s.gh)
	// GraphQL sits beside the REST base, as on GitHub Enterprise Server.
	mux.Handle("POST "+GraphQLPath, s.gh)
	mux.Handle(ModelPath+"/", s.llm.Handler())
	s.controlRoutes(mux)
	mux.Handle("/", s.http)
	return mux
}

// OpenPull creates branch, commits files on it (a new function in
// calc.go when files is empty) and opens a pull request into main as
// user. It returns the number and head commit.
func (s *Server) OpenPull(ctx context.Context, title, user string, files map[string]string) (number int, head string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commits++
	branch := "change-" + strconv.Itoa(s.commits)
	if len(files) == 0 {
		files = map[string]string{"calc.go": calcGo(2) + extraFunc(s.commits)}
	}
	base, err := s.git.head(ctx, "main")
	if err != nil {
		return 0, "", err
	}
	head, err = s.git.commit(ctx, branch, "main", title, files)
	if err != nil {
		return 0, "", err
	}
	changed, err := s.git.pullFiles(ctx, base, head)
	if err != nil {
		return 0, "", err
	}
	n := s.gh.AddPull(s.full(), forgetest.GHPull{Title: title, User: user, HeadSHA: head, BaseSHA: base,
		HeadRef: branch, BaseRef: "main"})
	if err := s.git.setRef(ctx, "refs/pull/"+strconv.Itoa(n)+"/head", head); err != nil {
		return 0, "", err
	}
	s.gh.SetFiles(s.full(), n, changed...)
	s.pulls[n] = branch
	return n, head, nil
}

// PushPull adds a commit to pull request n (another function in calc.go
// when files is empty) and moves its head.
func (s *Server) PushPull(ctx context.Context, n int, msg string, files map[string]string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	branch, ok := s.pulls[n]
	if !ok {
		return "", fmt.Errorf("pull request #%d was not opened through this fake", n)
	}
	s.commits++
	if len(files) == 0 {
		if _, err := s.git.inWork(ctx, "checkout", "-q", branch); err != nil {
			return "", err
		}
		cur, err := os.ReadFile(filepath.Join(s.git.work, "calc.go"))
		if err != nil {
			return "", err
		}
		files = map[string]string{"calc.go": string(cur) + extraFunc(s.commits)}
	}
	if msg == "" {
		msg = "Follow-up change " + strconv.Itoa(s.commits)
	}
	head, err := s.git.commit(ctx, branch, "", msg, files)
	if err != nil {
		return "", err
	}
	base := s.gh.Pull(s.full(), n).BaseSHA
	changed, err := s.git.pullFiles(ctx, base, head)
	if err != nil {
		return "", err
	}
	if err := s.git.setRef(ctx, "refs/pull/"+strconv.Itoa(n)+"/head", head); err != nil {
		return "", err
	}
	s.gh.SetFiles(s.full(), n, changed...)
	s.gh.UpdatePull(s.full(), n, func(p *forgetest.GHPull) { p.HeadSHA = head })
	return head, nil
}

func extraFunc(i int) string {
	return fmt.Sprintf("\n// Times%d returns a times %d.\nfunc Times%d(a int) int {\n\treturn a * %d\n}\n", i, i, i, i)
}

// Comment adds a comment on issue or pull request n as login, who gets
// role on the repository first ("none" leaves the collaborators alone).
func (s *Server) Comment(n int, login, role, body string) (int64, error) {
	full := s.full()
	if s.gh.Issue(full, n).Number == 0 {
		return 0, fmt.Errorf("#%d does not exist", n)
	}
	if err := s.asUser(login, role); err != nil {
		return 0, err
	}
	return s.gh.AddComment(full, n, login, body), nil
}
