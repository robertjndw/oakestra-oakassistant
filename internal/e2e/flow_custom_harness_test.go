package e2e

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

var repoDocs = forge.Repo{Owner: "oak", Name: "docs"}

// docsRef names the docs repository: it lives on a second connection,
// named docs, with a forge of its own.
const docsRef = "docs:oak/docs"

// writesOf are the methods of a fake forge that change something.
var writesOf = []string{"AddLabels", "AddReaction", "CommitFiles", "OpenPull", "PostReview", "RemoveLabel",
	"RemoveReviewRequest", "ReplyFeedback", "RequestReviewers", "SetAssignees", "SetIssueType", "UpsertComment"}

// docsFlow is the flow with the docs repository beside oak/app, its
// clone a git repository of its own, and a scripted model: decision chats
// (the decider's language model) answer with lmAnswer, agent jobs write
// files and finish with finish.
type docsFlow struct {
	*flow
	docs     *forgetest.Fake
	docsRepo forge.Repository
	docsSrc  string
	docsBase string

	mu sync.Mutex
	// lmAnswer answers the decider's chat; Status set fails it.
	lmAnswer agenttest.Turn
	// files are written by the agent, one write_file call each.
	files map[string]string
	// finish is the agent's result.
	finish string
	// reupsert allows the link comment's upsert twice, after a crash.
	reupsert bool
}

func newDocsFlow(t *testing.T, o flowOpts) *docsFlow {
	t.Helper()
	f := &docsFlow{flow: newFlow(t, func(string, string) []agenttest.Turn { return nil }, o),
		lmAnswer: agenttest.TextTurn(`{"answer":"yes","reason":"It changes how retries behave."}`),
		files:    map[string]string{"docs/retry.md": "# Retries\n\nCalls are retried three times.\n"},
		finish:   `{"title":"Document retries","summary":"Describes the new retry behaviour."}`}
	ctx := t.Context()
	f.docs = forgetest.New("oak-bot[bot]")
	f.docs.AddRepo(repoDocs)
	f.docsSrc, f.docsBase, _ = gitRepo(t)
	f.docs.SetDefaultBranch(repoDocs, forge.Branch{Name: "main", SHA: f.docsBase})
	f.docs.OnCommit = func(_ forge.Repo, c forgetest.FakeCommit) (string, error) {
		return commitInRepo(ctx, f.docsSrc, t.TempDir(), c)
	}
	f.forges["docs"] = localForge{Fake: f.docs, cloneURL: "file://" + f.docsSrc}
	conn, err := f.repos.CreateConnection(ctx, forge.ConnectionInput{Name: "docs", Kind: forgetest.Kind,
		BaseURL: "https://docs.example/api", Secret: []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	if f.docsRepo, err = f.repos.CreateRepository(ctx, forge.Repository{ConnectionID: conn.ID, Repo: repoDocs, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.llm.Respond = f.respond
	return f
}

func (f *docsFlow) respond(req agenttest.Request, _ int) agenttest.Turn {
	f.mu.Lock()
	defer f.mu.Unlock()
	msgs := req.Decoded()
	if len(msgs) > 0 && msgs[0].Role == "system" && strings.Contains(msgs[0].Content, "yes or no question") {
		return f.lmAnswer
	}
	done := 0
	for _, m := range msgs {
		if m.Role == "tool" {
			done++
		}
	}
	paths := slices.Sorted(maps.Keys(f.files))
	if done < len(paths) {
		p := paths[done]
		args, _ := json.Marshal(map[string]string{"path": p, "content": f.files[p]})
		return agenttest.ToolTurn("write_file", string(args))
	}
	return agenttest.FinishTurn(f.finish)
}

// docsDef is the docs follow-up example (workflow/testdata/docs-follow-up.yaml) on
// the flow's repositories.
func docsDef(t *testing.T) *workflow.Definition {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "workflow", "testdata", "docs-follow-up.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	y := strings.ReplaceAll(string(raw), "github:oakestra/oakestra", repoRef)
	return defFrom(t, strings.ReplaceAll(y, "github:oakestra/docs", docsRef))
}

// writes lists the writes a fake forge received, by method.
func writes(fk *forgetest.Fake) map[string]int {
	out := map[string]int{}
	for _, m := range writesOf {
		if n := fk.Calls(m); n > 0 {
			out[m] = n
		}
	}
	return out
}

// agentPrompts returns the user messages of the agent jobs' first turns.
func (f *docsFlow) agentPrompts() []string {
	var out []string
	for _, r := range f.llm.Requests() {
		msgs := r.Decoded()
		if len(msgs) == 2 && msgs[0].Role == "system" && strings.Contains(msgs[0].Content, "as a step of a workflow") {
			out = append(out, msgs[1].Content)
		}
	}
	return out
}

// outsideFences is s without the text between untrusted fences.
func outsideFences(s string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "<<<BEGIN UNTRUSTED")
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		j := strings.Index(s[i:], "<<<END UNTRUSTED")
		if j < 0 {
			return b.String()
		}
		s = s[i+j+len("<<<END UNTRUSTED"):]
	}
}
