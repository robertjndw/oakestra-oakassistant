package agenttest

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// DecideQuestion is one question of a decide request as received, in
// either route's shape: Type is the wire type (choice, noul, predicate or
// score) and Criteria the raw criteria.
type DecideQuestion struct {
	ID           string
	Type         string
	Instructions string
	Criteria     json.RawMessage
}

// Options lists a choice question's options in the order sent.
func (q DecideQuestion) Options() []string {
	var out []string
	dec := json.NewDecoder(strings.NewReader(string(q.Criteria)))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return out
		}
		if k, ok := t.(string); ok {
			out = append(out, k)
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return out
		}
	}
	return out
}

// Levels lists a score question's levels.
func (q DecideQuestion) Levels() []string {
	var out []string
	_ = json.Unmarshal(q.Criteria, &out)
	return out
}

// DecideRequest is a decide request as received on /v1/systemone or
// /v1/decisions.
type DecideRequest struct {
	// Route is "systemone" or "decisions".
	Route     string
	Model     string
	Input     string
	Questions []DecideQuestion
	Header    http.Header
}

// DecideTurn is a scripted decide answer.
type DecideTurn struct {
	// Answers are by question id, in the /systemone answer shape
	// ({"choice": ..., "probabilities": {...}}, {"noul": 0.9}, {"score": 1.2,
	// "probabilities": {"0": ...}}).
	Answers map[string]any
	// Status, when non-zero, answers with this HTTP status and an error
	// body instead.
	Status int
	// InputTokens and OutputTokens are the reported usage; both zero
	// reports none.
	InputTokens, OutputTokens int
}

// SetDecideStatus makes every later decide request fail with status, or
// answer normally again with 0. The fake forge's control API flips it to
// show the fallback to the language model.
func (s *Server) SetDecideStatus(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decideStatus = status
}

// DecideRequests returns every decide request received so far.
func (s *Server) DecideRequests() []DecideRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]DecideRequest(nil), s.decides...)
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request, route string) {
	s.mu.Lock()
	fn, status := s.Decide, s.decideStatus
	s.mu.Unlock()
	if fn == nil {
		http.NotFound(w, r)
		return
	}
	if status != 0 {
		writeError(w, Turn{Status: status, ErrMessage: "decisions are switched off"})
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req, ok := parseDecide(body, route)
	if !ok {
		writeError(w, Turn{Status: http.StatusBadRequest, ErrMessage: "not a decide request"})
		return
	}
	req.Header = r.Header.Clone()
	s.mu.Lock()
	s.decides = append(s.decides, req)
	if s.MaxRecorded > 0 && len(s.decides) > s.MaxRecorded {
		s.decides = append([]DecideRequest(nil), s.decides[len(s.decides)-s.MaxRecorded/2:]...)
	}
	s.mu.Unlock()

	turn := fn(req)
	if turn.Status != 0 {
		writeError(w, Turn{Status: turn.Status})
		return
	}
	out := map[string]any{"model": req.Model, "answers": turn.Answers}
	if turn.InputTokens != 0 || turn.OutputTokens != 0 {
		out["usage"] = map[string]int{"input_tokens": turn.InputTokens, "output_tokens": turn.OutputTokens}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func parseDecide(body []byte, route string) (DecideRequest, bool) {
	type wireQ struct {
		Name         string          `json:"name"`
		Type         string          `json:"type"`
		Instructions string          `json:"instructions"`
		Criteria     json.RawMessage `json:"criteria"`
	}
	var raw struct {
		Model     string          `json:"model"`
		State     string          `json:"state"`
		Input     string          `json:"input"`
		Questions json.RawMessage `json:"questions"`
	}
	if json.Unmarshal(body, &raw) != nil {
		return DecideRequest{}, false
	}
	req := DecideRequest{Route: route, Model: raw.Model, Input: raw.State}
	if route == "decisions" {
		req.Input = raw.Input
		var qs []wireQ
		if json.Unmarshal(raw.Questions, &qs) != nil {
			return DecideRequest{}, false
		}
		for _, q := range qs {
			req.Questions = append(req.Questions, DecideQuestion{ID: q.Name, Type: q.Type, Instructions: q.Instructions, Criteria: q.Criteria})
		}
		return req, true
	}
	dec := json.NewDecoder(strings.NewReader(string(raw.Questions)))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return DecideRequest{}, false
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return DecideRequest{}, false
		}
		id, _ := t.(string)
		var q wireQ
		if dec.Decode(&q) != nil {
			return DecideRequest{}, false
		}
		req.Questions = append(req.Questions, DecideQuestion{ID: id, Type: q.Type, Instructions: q.Instructions, Criteria: q.Criteria})
	}
	return req, true
}

// DemoDecide answers decide requests so that a triage finishes Fast: a
// choice picks "bug" when offered (else its first option) at 0.92, a yes/no
// question is yes (0.95) when its instructions quote label or ask whether
// the report leaves out its version, and no (0.05) otherwise, and a score
// lands on the second level.
func DemoDecide(label string) func(DecideRequest) DecideTurn {
	if label == "" {
		label = "bug"
	}
	return func(req DecideRequest) DecideTurn {
		answers := map[string]any{}
		for _, q := range req.Questions {
			switch q.Type {
			case "choice":
				opts := q.Options()
				if len(opts) == 0 {
					continue
				}
				pick := opts[0]
				for _, o := range opts {
					if o == "bug" {
						pick = o
					}
				}
				probs := map[string]float64{}
				rest := 0.08 / float64(max(len(opts)-1, 1))
				for _, o := range opts {
					probs[o] = rest
				}
				probs[pick] = 0.92
				answers[q.ID] = map[string]any{"choice": pick, "probabilities": probs, "confidence": 0.92}
			case "noul", "predicate":
				yes := 0.05
				if strings.Contains(q.Instructions, `"`+label+`"`) || strings.Contains(q.Instructions, "leave out the version") {
					yes = 0.95
				}
				answers[q.ID] = map[string]any{q.Type: yes, "probabilities": map[string]float64{"true": yes, "false": 1 - yes}}
			case "score":
				n := len(q.Levels())
				if n < 2 {
					continue
				}
				probs := map[string]float64{}
				for i := range n {
					probs[strconv.Itoa(i)] = 0.1 / float64(n-1)
				}
				probs["1"] = 0.9
				answers[q.ID] = map[string]any{"score": 1.0, "probabilities": probs}
			}
		}
		return DecideTurn{Answers: answers, InputTokens: 50 + len(req.Input)/4, OutputTokens: len(req.Questions)}
	}
}
