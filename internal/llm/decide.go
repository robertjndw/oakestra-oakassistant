package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The two routes of a structured decision model. vLLM 0.32 added
// /systemone, 0.33 /decisions; dedicated decision checkpoints (Decision
// 3.0, Clef) only answer the first, so it is the one tried by default.
const (
	DecisionAPISystemOne = "systemone"
	DecisionAPIDecisions = "decisions"
)

// Question types of DecisionQuestion. They are this package's names:
// a yes/no question is "noul" on /systemone and "predicate" on /decisions.
const (
	QuestionChoice = "choice"
	QuestionYesNo  = "yesno"
	QuestionScore  = "score"
)

// DecisionOption is one option of a choice question.
type DecisionOption struct {
	Name string
	// Description tells the model when the option applies; may be empty.
	Description string
}

// DecisionQuestion is one fixed question for a decision model.
type DecisionQuestion struct {
	// ID keys the answer; unique within a request.
	ID string
	// Type is QuestionChoice, QuestionYesNo or QuestionScore.
	Type string
	// Instructions is the question itself. It goes into the question and
	// never to the top level of the request, which Decision 3.0 and Clef
	// answer with 400.
	Instructions string
	// Options are a choice question's options, in the order shown.
	Options []DecisionOption
	// Yes and No describe when a yes/no question is answered yes or no;
	// either may be empty.
	Yes, No string
	// Levels are a score question's level names, lowest first, at least two.
	Levels []string
}

// DecideRequest is one request to a decision model.
type DecideRequest struct {
	// Model overrides Config.Model.
	Model string
	// Input is the text the questions are about (the state on /systemone).
	Input     string
	Questions []DecisionQuestion
}

// DecisionAnswer is one normalised answer; which value fields mean
// something depends on the question's type.
type DecisionAnswer struct {
	// Choice is the picked option of a choice question.
	Choice string
	// Yes is the probability of yes of a yes/no question.
	Yes float64
	// Score is the expected 0-based level of a score question.
	Score float64
	// Probabilities maps each option, each level name, or "yes" and "no"
	// to its probability.
	Probabilities map[string]float64
	// Confidence is the engine's confidence, 0 when it sent none.
	Confidence float64
}

// DecideUsage is the token count of one decide request.
type DecideUsage struct {
	InputTokens  int64
	OutputTokens int64
}

// DecideResponse is a decision model's answer. Answers holds an entry for
// every question that could be read; a question the engine left out or
// answered in an unreadable shape is missing.
type DecideResponse struct {
	Model    string
	Answers  map[string]DecisionAnswer
	Usage    DecideUsage
	Duration time.Duration
}

// Decide asks the decision model the questions on the route api
// (DecisionAPISystemOne when ""), normalising both routes' shapes into one.
// A response with no readable answer at all is an error.
func (c *Client) Decide(ctx context.Context, api string, req DecideRequest) (*DecideResponse, error) {
	if req.Model == "" {
		req.Model = c.cfg.Model
	}
	path, raw, err := EncodeDecideRequest(api, req)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	var resp *DecideResponse
	_, err = c.do(ctx, http.MethodPost, path, raw, func(b []byte) error {
		r, err := ParseDecideResponse(b, req.Questions)
		if err != nil {
			return &Error{Kind: KindOther, Message: err.Error()}
		}
		resp = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	resp.Duration = time.Since(start)
	return resp, nil
}

// EncodeDecideRequest returns the path below the base URL (/systemone or
// /decisions) and the body of req on the route api (DecisionAPISystemOne
// when ""). The job proxy sends it itself, so the upstream request goes
// through the same transport, key injection and scrubbing as chat.
func EncodeDecideRequest(api string, req DecideRequest) (path string, body []byte, err error) {
	var v any
	switch api {
	case "", DecisionAPISystemOne:
		path, v = "/systemone", systemOneBody(req.Model, req)
	case DecisionAPIDecisions:
		path, v = "/decisions", decisionsBody(req.Model, req)
	default:
		return "", nil, &Error{Kind: KindOther, Message: fmt.Sprintf("unknown decision API %q", api)}
	}
	body, err = json.Marshal(v)
	if err != nil {
		return "", nil, fmt.Errorf("llm: encode decide request: %w", err)
	}
	return path, body, nil
}

type wireQuestion struct {
	Name         string          `json:"name,omitempty"`
	Type         string          `json:"type"`
	Instructions string          `json:"instructions"`
	Criteria     json.RawMessage `json:"criteria"`
}

func systemOneBody(model string, req DecideRequest) any {
	qs := orderedObject{}
	for _, q := range req.Questions {
		w := wireQuestionOf(q, "noul")
		qs = append(qs, orderedField{Key: q.ID, Value: w})
	}
	return struct {
		Model     string        `json:"model"`
		State     string        `json:"state"`
		Questions orderedObject `json:"questions"`
	}{model, req.Input, qs}
}

func decisionsBody(model string, req DecideRequest) any {
	qs := make([]wireQuestion, 0, len(req.Questions))
	for _, q := range req.Questions {
		w := wireQuestionOf(q, "predicate")
		w.Name = q.ID
		qs = append(qs, w)
	}
	return struct {
		Model     string         `json:"model"`
		Input     string         `json:"input"`
		Questions []wireQuestion `json:"questions"`
	}{model, req.Input, qs}
}

// wireQuestionOf builds the criteria of q, which differ per type: options
// to descriptions (null when empty) in the given order, the yes/no
// descriptions under "true" and "false" (null when both are empty), or the
// list of levels.
func wireQuestionOf(q DecisionQuestion, yesNoType string) wireQuestion {
	w := wireQuestion{Type: q.Type, Instructions: q.Instructions}
	var criteria any
	switch q.Type {
	case QuestionChoice:
		o := orderedObject{}
		for _, opt := range q.Options {
			var d any
			if opt.Description != "" {
				d = opt.Description
			}
			o = append(o, orderedField{Key: opt.Name, Value: d})
		}
		criteria = o
	case QuestionYesNo:
		w.Type = yesNoType
		if q.Yes != "" || q.No != "" {
			m := map[string]string{}
			if q.Yes != "" {
				m["true"] = q.Yes
			}
			if q.No != "" {
				m["false"] = q.No
			}
			criteria = m
		}
	case QuestionScore:
		criteria = q.Levels
	}
	w.Criteria, _ = json.Marshal(criteria) // strings, maps and lists always marshal
	return w
}

type orderedField struct {
	Key   string
	Value any
}

// orderedObject marshals as a JSON object that keeps its field order, so
// the options reach the model in the order the caller chose; a Go map
// would sort them.
type orderedObject []orderedField

func (o orderedObject) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(f.Key)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(f.Value)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// ParseDecideResponse reads the answers to questions defensively: vLLM's shapes are
// young and differ between routes and releases, so answers may be an
// object keyed by question id or an array whose entries carry name or id,
// and every value field may be missing and is then derived from the
// probabilities.
func ParseDecideResponse(raw []byte, questions []DecisionQuestion) (*DecideResponse, error) {
	var resp struct {
		Model   string          `json:"model"`
		Answers json.RawMessage `json:"answers"`
		Usage   struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decision response is not valid JSON")
	}
	byID := map[string]json.RawMessage{}
	var obj map[string]json.RawMessage
	var arr []json.RawMessage
	switch {
	case json.Unmarshal(resp.Answers, &obj) == nil && obj != nil:
		byID = obj
	case json.Unmarshal(resp.Answers, &arr) == nil:
		for _, a := range arr {
			var key struct {
				Name string `json:"name"`
				ID   string `json:"id"`
			}
			if json.Unmarshal(a, &key) != nil {
				continue
			}
			if k := cmpOr(key.Name, key.ID); k != "" {
				byID[k] = a
			}
		}
	}
	out := &DecideResponse{Model: resp.Model, Answers: map[string]DecisionAnswer{},
		Usage: DecideUsage{InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}}
	for _, q := range questions {
		a, ok := byID[q.ID]
		if !ok {
			continue
		}
		if ans, ok := readAnswer(a, q); ok {
			out.Answers[q.ID] = ans
		}
	}
	if len(questions) > 0 && len(out.Answers) == 0 {
		return nil, fmt.Errorf("decision response has no readable answers")
	}
	return out, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

type wireAnswer struct {
	Choice        json.RawMessage `json:"choice"`
	Noul          json.RawMessage `json:"noul"`
	Predicate     json.RawMessage `json:"predicate"`
	Score         json.RawMessage `json:"score"`
	Probabilities json.RawMessage `json:"probabilities"`
	Confidence    json.RawMessage `json:"confidence"`
	Legend        json.RawMessage `json:"legend"`
}

func readAnswer(raw json.RawMessage, q DecisionQuestion) (DecisionAnswer, bool) {
	var w wireAnswer
	if json.Unmarshal(raw, &w) != nil {
		return DecisionAnswer{}, false
	}
	probs := readProbabilities(w.Probabilities)
	a := DecisionAnswer{Probabilities: probs}
	a.Confidence, _ = readNumber(w.Confidence)
	switch q.Type {
	case QuestionChoice:
		var s string
		if json.Unmarshal(w.Choice, &s) == nil && s != "" {
			a.Choice = s
		} else if top, ok := argmax(probs); ok {
			a.Choice = top
		} else {
			return DecisionAnswer{}, false
		}
	case QuestionYesNo:
		a.Probabilities = yesNoProbabilities(probs)
		yes, ok := readNumber(w.Noul)
		if !ok {
			yes, ok = readNumber(w.Predicate)
		}
		if !ok {
			yes, ok = a.Probabilities["yes"]
		}
		if !ok {
			return DecisionAnswer{}, false
		}
		a.Yes = clamp01(yes)
		if _, has := a.Probabilities["yes"]; !has {
			a.Probabilities = map[string]float64{"yes": a.Yes, "no": 1 - a.Yes}
		}
	case QuestionScore:
		a.Probabilities = levelProbabilities(probs, readLegend(w.Legend), q.Levels)
		score, ok := readNumber(w.Score)
		if !ok {
			score, ok = expectedLevel(a.Probabilities, q.Levels)
		}
		if !ok {
			return DecisionAnswer{}, false
		}
		a.Score = score
	default:
		return DecisionAnswer{}, false
	}
	return a, true
}

func readNumber(raw json.RawMessage) (float64, bool) {
	var f float64
	if len(raw) == 0 || json.Unmarshal(raw, &f) != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func clamp01(f float64) float64 { return min(1, max(0, f)) }

// readProbabilities keeps the numeric entries of an object; anything else
// gives an empty map.
func readProbabilities(raw json.RawMessage) map[string]float64 {
	var m map[string]json.RawMessage
	out := map[string]float64{}
	if json.Unmarshal(raw, &m) != nil {
		return out
	}
	for k, v := range m {
		if f, ok := readNumber(v); ok {
			out[k] = f
		}
	}
	return out
}

// yesNoProbabilities names the two answers "yes" and "no" whatever the
// engine called them (true/false, any case).
func yesNoProbabilities(in map[string]float64) map[string]float64 {
	out := map[string]float64{}
	for k, v := range in {
		switch strings.ToLower(k) {
		case "yes", "true":
			out["yes"] = v
		case "no", "false":
			out["no"] = v
		}
	}
	return out
}

func readLegend(raw json.RawMessage) map[int]string {
	out := map[int]string{}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		for i, n := range list {
			out[i] = n
		}
		return out
	}
	var m map[string]string
	if json.Unmarshal(raw, &m) == nil {
		for k, n := range m {
			if i, err := strconv.Atoi(k); err == nil {
				out[i] = n
			}
		}
	}
	return out
}

// levelProbabilities keys a score answer's probabilities by level name.
// Engines key them by 0-based index; the asked levels name them, then the
// legend, and a key that is neither stays as it is.
func levelProbabilities(in map[string]float64, legend map[int]string, levels []string) map[string]float64 {
	out := make(map[string]float64, len(in))
	for k, v := range in {
		name := k
		if i, err := strconv.Atoi(k); err == nil {
			switch {
			case i >= 0 && i < len(levels):
				name = levels[i]
			case legend[i] != "":
				name = legend[i]
			}
		}
		out[name] = v
	}
	return out
}

func expectedLevel(probs map[string]float64, levels []string) (float64, bool) {
	var sum, mass float64
	for i, l := range levels {
		if p, ok := probs[l]; ok {
			sum += float64(i) * p
			mass += p
		}
	}
	if mass <= 0 {
		return 0, false
	}
	return sum / mass, true
}

// argmax is the most probable key; ties go to the alphabetically first so
// the same answer always picks the same option.
func argmax(probs map[string]float64) (string, bool) {
	keys := make([]string, 0, len(probs))
	for k := range probs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	best, found := "", false
	for _, k := range keys {
		if !found || probs[k] > probs[best] {
			best, found = k, true
		}
	}
	return best, found
}
