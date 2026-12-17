package runner

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// jobServer is a job API for one job: it serves the spec, records events
// and the result, answers decide requests with decide and sends the LLM
// proxy's requests to llm.
type jobServer struct {
	t      *testing.T
	spec   jobapi.Spec
	decide func(jobapi.DecideRequest) (int, any)
	llm    *agenttest.Server

	// changesStatus answers POST changes when set; the default accepts.
	changesStatus int

	mu      sync.Mutex
	events  []string
	result  *jobapi.ResultEnvelope
	decides int
	changes []jobapi.ChangeSet
	// posts is the order in which changes and result arrived.
	posts []string
}

func (s *jobServer) start() *httptest.Server {
	const id = "j1"
	base := jobapi.PathPrefix + id
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+base+jobapi.RouteSpec, func(w http.ResponseWriter, _ *http.Request) {
		spec := s.spec
		spec.SessionToken = "session"
		_ = json.NewEncoder(w).Encode(spec)
	})
	mux.HandleFunc("POST "+base+jobapi.RouteEvents, func(w http.ResponseWriter, r *http.Request) {
		var ev jobapi.Event
		_ = json.NewDecoder(r.Body).Decode(&ev)
		s.mu.Lock()
		s.events = append(s.events, ev.Message)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST "+base+jobapi.RouteResult, func(w http.ResponseWriter, r *http.Request) {
		var env jobapi.ResultEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		s.mu.Lock()
		s.result = &env
		s.posts = append(s.posts, "result")
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST "+base+jobapi.RouteChanges, func(w http.ResponseWriter, r *http.Request) {
		var cs jobapi.ChangeSet
		body, _ := io.ReadAll(r.Body)
		if len(body) > jobapi.MaxChangesBytes || json.Unmarshal(body, &cs) != nil || cs.Files == nil {
			s.t.Errorf("the runner sent an invalid change set of %d bytes", len(body))
		}
		s.mu.Lock()
		s.changes = append(s.changes, cs)
		s.posts = append(s.posts, "changes")
		s.mu.Unlock()
		if s.changesStatus != 0 {
			w.WriteHeader(s.changesStatus)
			_, _ = io.WriteString(w, `{"error":{"message":"changes were already posted"}}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST "+base+jobapi.RouteDecide, func(w http.ResponseWriter, r *http.Request) {
		var req jobapi.DecideRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Validate() != nil {
			s.t.Errorf("the runner sent an invalid decide request: %v %v", err, req.Validate())
		}
		s.mu.Lock()
		s.decides++
		s.mu.Unlock()
		status, body := s.decide(req)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	})
	if s.llm != nil {
		mux.Handle(base+"/llm/", http.StripPrefix(base+"/llm", s.llm.Handler()))
	}
	srv := httptest.NewServer(mux)
	s.t.Cleanup(srv.Close)
	return srv
}

func (s *jobServer) run() {
	s.t.Helper()
	srv := s.start()
	if err := Run(s.t.Context(), Config{PublicURL: srv.URL, JobID: "j1", Token: "start", WorkDir: s.t.TempDir()}); err != nil {
		s.t.Fatalf("Run: %v", err)
	}
	if s.result == nil {
		s.t.Fatal("no result was delivered")
	}
}

func (s *jobServer) hasEvent(sub string) bool {
	return slices.ContainsFunc(s.events, func(e string) bool { return strings.Contains(e, sub) })
}

func triageJobSpec(t *testing.T, depth, cloneURL, head string) jobapi.Spec {
	t.Helper()
	in, _ := json.Marshal(featurekit.TriageInputs{Labels: []featurekit.LabelInfo{{Name: "bug"}, {Name: "docs"}},
		Assignable: []string{}, MaxLabels: 3, Depth: depth})
	return jobapi.Spec{JobID: "j1", Feature: featurekit.IssueTriageID, Mode: "suggest", Model: "chat-model",
		Repo:    jobapi.Repo{FullName: "oak/app", CloneURL: cloneURL, HeadSHA: head, HeadRef: "main", DefaultRef: "main"},
		Subject: jobapi.Subject{Kind: jobapi.SubjectIssue, Number: 5, Title: "Crash on save", Body: "It crashes.", Author: "erin"},
		Inputs:  in, ToolSet: jobapi.ToolSetReadOnly, ResultSchema: featurekit.IssueTriageSchema(),
		Decisions: &jobapi.DecisionSpec{Model: "judge"}}
}

// judge answers a triage's questions: the type, yes to the label "bug",
// no to everything else.
func judge(typ string) func(jobapi.DecideRequest) (int, any) {
	return func(req jobapi.DecideRequest) (int, any) {
		resp := jobapi.DecideResponse{Model: "judge", Answers: map[string]jobapi.DecisionAnswer{}}
		for _, q := range req.Questions {
			switch q.Type {
			case jobapi.QuestionChoice:
				resp.Answers[q.ID] = jobapi.DecisionAnswer{Choice: typ, Probabilities: map[string]float64{typ: 0.88}}
			case jobapi.QuestionYesNo:
				p := 0.1
				if strings.Contains(q.Instructions, `"bug"`) {
					p = 0.93
				}
				resp.Answers[q.ID] = jobapi.DecisionAnswer{Yes: p}
			}
		}
		return http.StatusOK, resp
	}
}

const agentTriage = `{"type":"bug","confidence":0.6,"summary":"The agent read the code.","labels":["docs"],
	"duplicates":[],"suspected_area":["base.txt"],"assignee_candidates":[],"missing_information":["The agent's own question"]}`

func decodeTriage(t *testing.T, env *jobapi.ResultEnvelope) featurekit.TriageResult {
	t.Helper()
	if env.Status != jobapi.StatusCompleted {
		t.Fatalf("result = %+v", env)
	}
	var res featurekit.TriageResult
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRunFastTriageSkipsCheckoutAndAgent(t *testing.T) {
	// The clone URL leads nowhere: a checkout would fail the job.
	s := &jobServer{t: t, spec: triageJobSpec(t, featurekit.DepthFast, "file:///nonexistent/oas-repo", "abc123"),
		decide: judge(featurekit.TypeBug), llm: agenttest.New(t)}
	s.run()
	res := decodeTriage(t, s.result)
	if res.Type != featurekit.TypeBug || !slices.Equal(res.Labels, []string{"bug"}) || res.Confidence != 0.88 ||
		res.Decisions == nil || res.Decisions.Depth != featurekit.DepthFast || res.Decisions.Model != "judge" {
		t.Errorf("result = %+v decisions %+v", res, res.Decisions)
	}
	if n := len(s.llm.Requests()); n != 0 {
		t.Errorf("the agent ran: %d chat requests", n)
	}
	if !s.hasEvent("Decision model judge answered 7 questions in") || s.hasEvent("Checked out") {
		t.Errorf("events = %q", s.events)
	}
}

func TestRunDecideFailureFallsBackToAgent(t *testing.T) {
	src, base, _ := gitRepo(t, 1, 0)
	s := &jobServer{t: t, spec: triageJobSpec(t, featurekit.DepthFast, "file://"+src, base),
		decide: func(jobapi.DecideRequest) (int, any) {
			return http.StatusNotImplemented, map[string]any{"error": map[string]any{"message": "the decision model answered HTTP 501"}}
		},
		llm: agenttest.New(t, agenttest.FinishTurn(agentTriage))}
	s.run()
	res := decodeTriage(t, s.result)
	if res.Decisions != nil || !slices.Equal(res.Labels, []string{"docs"}) || res.Summary != "The agent read the code." {
		t.Errorf("result = %+v", res)
	}
	if !s.hasEvent("The decision model did not answer (the decision model answered HTTP 501); the language model decides instead.") ||
		!s.hasEvent("Agent started") {
		t.Errorf("events = %q", s.events)
	}
	// The agent's finish tool offers no decisions property.
	reqs := s.llm.Requests()
	if len(reqs) == 0 || strings.Contains(string(reqs[0].Tools[len(reqs[0].Tools)-1].Function.Parameters), `"decisions"`) {
		t.Error("the finish tool offers a decisions property")
	}
}

func TestRunThoroughOverwritesDecidedFields(t *testing.T) {
	src, base, _ := gitRepo(t, 1, 0)
	s := &jobServer{t: t, spec: triageJobSpec(t, featurekit.DepthThorough, "file://"+src, base),
		decide: judge(featurekit.TypeFeature), llm: agenttest.New(t, agenttest.FinishTurn(agentTriage))}
	s.run()
	res := decodeTriage(t, s.result)
	// Type, confidence and labels are the decision model's; summary and
	// area the agent's. A feature request keeps the agent's missing list.
	if res.Type != featurekit.TypeFeature || res.Confidence != 0.88 || !slices.Equal(res.Labels, []string{"bug"}) ||
		res.Summary != "The agent read the code." || !slices.Equal(res.SuspectedArea, []string{"base.txt"}) ||
		!slices.Equal(res.MissingInformation, []string{"The agent's own question"}) {
		t.Errorf("result = %+v", res)
	}
	if res.Decisions == nil || res.Decisions.Depth != featurekit.DepthThorough || res.Decisions.Labels["bug"] != 0.93 {
		t.Errorf("decisions = %+v", res.Decisions)
	}
	reqs := s.llm.Requests()
	if len(reqs) == 0 || !strings.Contains(reqs[0].Decoded()[1].Content, "Already decided") {
		t.Error("the agent was not told what is decided")
	}
}

func TestRunWithoutDecisionSpecNeverDecides(t *testing.T) {
	src, base, _ := gitRepo(t, 1, 0)
	spec := triageJobSpec(t, featurekit.DepthFast, "file://"+src, base)
	spec.Decisions = nil
	s := &jobServer{t: t, spec: spec, decide: judge(featurekit.TypeBug), llm: agenttest.New(t, agenttest.FinishTurn(agentTriage))}
	s.run()
	if res := decodeTriage(t, s.result); res.Decisions != nil || s.decides != 0 {
		t.Errorf("decided without a decision model: %+v, %d requests", res.Decisions, s.decides)
	}
}

// TestRunCustomTaskTriageRunsAgent: with the author's own task, a fast
// triage neither asks the decision model nor lets it answer alone; the
// agent runs under that task and decides everything.
func TestRunCustomTaskTriageRunsAgent(t *testing.T) {
	src, base, _ := gitRepo(t, 1, 0)
	spec := triageJobSpec(t, featurekit.DepthFast, "file://"+src, base)
	in, _ := json.Marshal(featurekit.TriageInputs{Labels: []featurekit.LabelInfo{{Name: "bug"}, {Name: "docs"}},
		Assignable: []string{}, MaxLabels: 3, Depth: featurekit.DepthFast,
		Prompt: []featurekit.PromptPart{{Kind: featurekit.PartText, Text: "Label only documentation reports."}}})
	spec.Inputs = in
	s := &jobServer{t: t, spec: spec, decide: judge(featurekit.TypeBug), llm: agenttest.New(t, agenttest.FinishTurn(agentTriage))}
	s.run()
	res := decodeTriage(t, s.result)
	if res.Decisions != nil || s.decides != 0 || !slices.Equal(res.Labels, []string{"docs"}) {
		t.Errorf("result = %+v, %d decide requests", res, s.decides)
	}
	reqs := s.llm.Requests()
	if len(reqs) == 0 || !strings.HasPrefix(reqs[0].Decoded()[0].Content, "Label only documentation reports.\n\n") ||
		strings.Contains(reqs[0].Decoded()[0].Content, featurekit.TriagePrompt) {
		t.Error("the agent did not get the author's task")
	}
	if !s.hasEvent("The step's prompt was changed") {
		t.Errorf("events = %q", s.events)
	}
}
