package decide

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/kit"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Step is the id of the step type.
const Step = "decide.ask"

// Bounds of the step's inputs and of what the model is shown. MaxSubject is
// the cap of the engine's ask conditions, so a question reads the same
// amount whether it is a condition or a step.
const (
	MaxQuestion      = 500
	MinChoices       = 2
	MaxChoices       = 10
	MaxChoice        = 60
	MaxAbout         = 16 << 10
	DefaultThreshold = 0.7
	MaxSubject       = 32 << 10
	// The diff and the comments share the subject with the item and about,
	// so each gets less than the agent step gives a whole prompt.
	maxDiffBytes     = 16 << 10
	maxCommentsBytes = 8 << 10
	maxReason        = 1000
	maxModel         = 200
	maxNote          = 480
)

// Ask is the action step type decide.ask.
type Ask struct{}

// New returns the step type.
func New() *Ask { return &Ask{} }

var (
	_ steps.ActionStep   = (*Ask)(nil)
	_ steps.InputChecker = (*Ask)(nil)
)

// CheckInputs implements steps.InputChecker: the rules between kind,
// choices and threshold, and that the question looks at something, which
// the catalog cannot state input by input.
func (*Ask) CheckInputs(with map[string]any) []steps.InputProblem {
	var ps []steps.InputProblem
	add := func(input, msg string) { ps = append(ps, steps.InputProblem{Input: input, Message: msg}) }
	kind, _ := with["kind"].(string)
	if kind == "" {
		kind = steps.QuestionYesNo
	}
	_, hasChoices := with["choices"]
	choices := steps.Strings(with["choices"])
	switch kind {
	case steps.QuestionChoice:
		if len(choices) < MinChoices || len(choices) > MaxChoices {
			add("choices", fmt.Sprintf("A choice question needs %d to %d choices.", MinChoices, MaxChoices))
		}
		for i, c := range choices {
			switch {
			case strings.TrimSpace(c) == "":
				add("choices", "A choice cannot be empty.")
			case strings.ContainsAny(c, "\r\n"):
				add("choices", fmt.Sprintf("The choice %q has a line break; a choice is one line.", safetext.ClipText(c, 40)))
			case slices.ContainsFunc(choices[:i], func(o string) bool { return strings.EqualFold(strings.TrimSpace(o), strings.TrimSpace(c)) }):
				add("choices", fmt.Sprintf("The choice %q is listed twice; choices must differ in more than case.", safetext.ClipText(c, 40)))
			}
		}
		if _, ok := with["threshold"]; ok {
			add("threshold", "A threshold only goes with kind: yes_no; a choice question takes the most likely choice.")
		}
	case steps.QuestionYesNo:
		if hasChoices {
			add("choices", "Choices only go with kind: choice; a yes_no question is answered with yes or no.")
		}
		if v, ok := with["threshold"]; ok {
			if f, isNum := steps.Float(v); isNum && (f <= 0 || f > 1 || math.IsNaN(f)) {
				add("threshold", "The threshold is the probability of yes the answer needs, above 0 and at most 1.")
			}
		}
	}
	about, _ := aboutText(with["about"])
	if len(steps.Strings(with["context"])) == 0 && strings.TrimSpace(about) == "" {
		add("about", "The question has nothing to look at. Set context to what the server should fetch, or put values under about, such as {{ event.body }} for a webhook or {{ event.inputs.<field> }} for a form.")
	}
	return ps
}

// Run implements steps.ActionStep. It writes nothing, so it keeps no claim:
// asking again after a crash costs a model call and changes nothing, and a
// dry run decides like a real one.
func (*Ask) Run(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
	q := steps.Question{Text: steps.StringInput(env.Inputs, "question"), Kind: steps.StringInput(env.Inputs, "kind"), RunID: env.Run.ID}
	if q.Kind == "" {
		q.Kind = steps.QuestionYesNo
	}
	if strings.TrimSpace(q.Text) == "" {
		return steps.Result{}, steps.Fail("The step has no question to ask.", nil)
	}
	switch q.Kind {
	case steps.QuestionYesNo:
		q.Threshold = DefaultThreshold
		if f, ok := steps.Float(env.Inputs["threshold"]); ok && f > 0 && f <= 1 {
			q.Threshold = f
		}
	case steps.QuestionChoice:
		q.Choices = steps.Strings(env.Inputs["choices"])
		if len(q.Choices) < MinChoices {
			return steps.Result{}, steps.Fail(fmt.Sprintf("A choice question needs %d to %d choices.", MinChoices, MaxChoices), nil)
		}
	default:
		return steps.Result{}, steps.Fail(fmt.Sprintf("The step's kind is %q; it is yes_no or choice.", safetext.ClipText(q.Kind, 40)), nil)
	}
	subject, notes, err := buildSubject(ctx, env)
	if err != nil {
		return steps.Result{}, err
	}
	if strings.TrimSpace(subject) == "" {
		return steps.Result{}, steps.Fail("The question had nothing to look at: what the step names under context and about came to no text.", nil)
	}
	q.Subject = subject
	if env.Decider == nil {
		return steps.Result{}, steps.Fail("No decision model and no language model is set up, so the step's question cannot be asked; add one under Models.", nil)
	}
	a, err := env.Decider.Decide(ctx, q)
	if err != nil {
		if ctx.Err() != nil {
			// A shutdown says nothing about the models: the engine asks
			// again after the restart.
			return steps.Result{}, ctx.Err()
		}
		return steps.Result{}, steps.Fail("The decision model and the language model could not answer the step's question; retry the step once one of them is reachable.", err)
	}
	// reason is always set: the decision model gives none, and a missing
	// output would skip every later step that places it.
	out := map[string]any{"probability": a.Probability, "model": kit.ClipBytes(a.Model, maxModel), "source": a.Source,
		"reason": kit.ClipBytes(strings.TrimSpace(a.Reason), maxReason)}
	var answer string
	if q.Kind == steps.QuestionYesNo {
		out["yes"] = a.Yes
		answer = "no"
		if a.Yes {
			answer = "yes"
		}
	} else {
		i := slices.IndexFunc(q.Choices, func(c string) bool { return strings.EqualFold(strings.TrimSpace(c), strings.TrimSpace(a.Choice)) })
		if i < 0 {
			return steps.Result{}, steps.Fail("The model answered with something that is not one of the step's choices; retry the step.",
				fmt.Errorf("answer %q", kit.ClipBytes(a.Choice, 100)))
		}
		out["choice"] = q.Choices[i]
		answer = q.Choices[i]
	}
	return steps.Result{Outputs: out, Note: note(q.Kind, answer, a, notes)}, nil
}

// note is the sentence of the step's row: the answer and who gave it. A
// probability only comes from the decision model, and the reason is model
// text, so it is one line and clipped.
func note(kind, answer string, a steps.Answer, notes []string) string {
	verb := fmt.Sprintf("answered %s", answer)
	if kind == steps.QuestionChoice {
		verb = fmt.Sprintf("chose %q", safetext.ClipText(answer, MaxChoice))
	}
	var s string
	if a.Source == steps.SourceLanguageModel {
		s = fmt.Sprintf("The language model %s.", verb)
		if a.Fallback {
			s += " The decision model did not answer, so the language model decided."
		}
	} else {
		what := "of yes"
		if kind == steps.QuestionChoice {
			what = "of that choice"
		}
		s = fmt.Sprintf("The decision model %s (probability %s %.2f).", verb, what, a.Probability)
	}
	for _, n := range notes {
		s += " " + n
	}
	if r := safetext.OneLine(a.Reason); r != "" {
		s += " " + r
	}
	return kit.ClipBytes(s, maxNote)
}

// buildSubject is what the question is about, as plain text: what the
// context input fetches about the run's item, then about. Every part is
// capped, and the whole at MaxSubject; notes say what was cut or ignored.
// The decider fences all of it, so nothing here reads as an instruction.
func buildSubject(ctx context.Context, env steps.Env) (subject string, notes []string, err error) {
	var b strings.Builder
	about, err := aboutText(env.Inputs["about"])
	if err != nil {
		return "", nil, err
	}
	if len(about) > MaxAbout {
		about = kit.ClipBytes(about, MaxAbout) + "\n(shortened)"
		notes = append(notes, fmt.Sprintf("Only the first %d KiB of about reached the model.", MaxAbout>>10))
	}
	ctxList := steps.Strings(env.Inputs["context"])
	if env.Run.ItemLess {
		if len(ctxList) > 0 {
			notes = append(notes, "The run has no item, so context was not fetched.")
		}
		if strings.TrimSpace(about) == "" {
			// No item and nothing placed: the event is what the question
			// is about, as for an ask condition, a webhook's body included.
			ev, _ := env.Data["event"].(map[string]any)
			if len(ev) > 0 {
				raw, err := json.Marshal(ev)
				if err != nil {
					return "", nil, steps.Fail("The run's event could not be read.", err)
				}
				b.WriteString("event: " + string(raw) + "\n")
			}
		}
	} else {
		cutParts, err := writeItem(ctx, env, ctxList, &b)
		if err != nil {
			return "", nil, err
		}
		if len(cutParts) > 0 {
			notes = append(notes, fmt.Sprintf("The %s %s shortened.", joinWords(cutParts), isAre(len(cutParts))))
		}
	}
	var aboutPart string
	if strings.TrimSpace(about) != "" {
		aboutPart = "about:\n" + about + "\n"
	}
	// about is what the author pointed the question at, so it keeps its
	// room and the item or event gives way when both do not fit.
	s := b.String()
	if room := MaxSubject - len(aboutPart) - 1; len(s) > room {
		s = kit.ClipBytes(s, room)
		notes = append(notes, fmt.Sprintf("Only part of the item reached the model; the whole is capped at %d KiB.", MaxSubject>>10))
	}
	if s != "" && aboutPart != "" {
		s += "\n"
	}
	return s + aboutPart, notes, nil
}

// aboutText renders the resolved about input: text as it is, anything a
// template brought in as JSON.
func aboutText(v any) (string, error) {
	switch t := v.(type) {
	case nil:
		return "", nil
	case string:
		return t, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", steps.Fail("The value placed under about could not be read.", err)
	}
	return string(raw), nil
}

// writeItem writes the context entries about the run's item, in the order
// item, diff, comments, and returns the parts it shortened.
func writeItem(ctx context.Context, env steps.Env, ctxList []string, b *strings.Builder) ([]string, error) {
	has := map[string]bool{}
	for _, c := range ctxList {
		has[c] = true
	}
	if len(has) == 0 {
		return nil, nil
	}
	s := env.Item.Subject
	fg, repo := env.Forge, env.Repository.Repo
	if fg == nil {
		return nil, steps.Fail("The run's repository could not be reached to read its item.", nil)
	}
	kindWord := "issue"
	if s.Pull {
		kindWord = "pull request"
	}
	var cutParts []string
	if has[workflow.ContextItem] {
		var title, body, author string
		var labels []string
		if s.Pull {
			pr, err := fg.GetPull(ctx, repo, s.Number)
			if err != nil {
				return nil, err
			}
			title, body, author, labels = pr.Title, pr.Body, pr.Author.Login, pr.Labels
		} else {
			is, err := fg.GetIssue(ctx, repo, s.Number)
			if err != nil {
				return nil, err
			}
			title, body, author, labels = is.Title, is.Body, is.Author.Login, is.Labels
		}
		fmt.Fprintf(b, "%s #%d\ntitle: %s\nauthor: %s\n", kindWord, s.Number, safetext.OneLine(title), author)
		if len(labels) > 0 {
			fmt.Fprintf(b, "labels: %s\n", strings.Join(labels, ", "))
		}
		if body != "" {
			if len(body) > kit.MaxAgentBodyBytes {
				body = kit.ClipBytes(body, kit.MaxAgentBodyBytes) + "\n(shortened)"
				cutParts = append(cutParts, "description")
			}
			b.WriteString("description:\n" + body + "\n")
		}
	}
	if has[workflow.ContextDiff] {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		if !s.Pull {
			fmt.Fprintf(b, "changed files: none, the item is an issue and has no diff.\n")
		} else {
			d, err := fg.GetPullDiff(ctx, repo, s.Number)
			if err != nil {
				return nil, err
			}
			if writeDiff(b, d) {
				cutParts = append(cutParts, "diff")
			}
		}
	}
	if has[workflow.ContextComments] {
		cs, err := fg.ListSubjectComments(ctx, repo, s)
		if err != nil {
			return nil, err
		}
		self, err := fg.Self(ctx)
		if err != nil {
			return nil, err
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		if writeComments(b, cs, self.Login) {
			cutParts = append(cutParts, "comments")
		}
	}
	return cutParts, nil
}

// writeDiff writes at most kit.MaxAgentDiffFiles files with maxDiffBytes of
// patches; a file whose patch does not fit keeps its line without one.
func writeDiff(b *strings.Builder, d forge.Diff) (shortened bool) {
	b.WriteString("changed files:\n")
	left := maxDiffBytes
	for i, f := range d.Files {
		if i == kit.MaxAgentDiffFiles {
			shortened = true
			break
		}
		fmt.Fprintf(b, "%s %s (+%d -%d)\n", f.Status, f.Path, f.Additions, f.Deletions)
		switch {
		case f.Patch == "":
		case len(f.Patch) <= left:
			b.WriteString(f.Patch + "\n")
			left -= len(f.Patch)
		case left > 1024:
			b.WriteString(kit.ClipBytes(f.Patch, left) + "\n(patch shortened)\n")
			left = 0
			shortened = true
		default:
			shortened = true
		}
	}
	if d.Truncated {
		b.WriteString("(the code host did not list every file)\n")
		shortened = true
	}
	return shortened
}

// writeComments writes the newest comments that fit, oldest first, without
// the assistant's own: they are its earlier output, not the item's
// conversation.
func writeComments(b *strings.Builder, cs []forge.Comment, self string) (shortened bool) {
	var all []forge.Comment
	for _, c := range cs {
		if !strings.EqualFold(c.Author.Login, self) {
			all = append(all, c)
		}
	}
	var kept []string
	left := maxCommentsBytes
	for i := len(all) - 1; i >= 0 && len(kept) < kit.MaxAgentComments; i-- {
		body := all[i].Body
		if len(body) > kit.MaxAgentCommentBytes {
			body, shortened = kit.ClipBytes(body, kit.MaxAgentCommentBytes)+" (shortened)", true
		}
		if len(body) > left {
			if left < 256 {
				break
			}
			body, shortened = kit.ClipBytes(body, left)+" (shortened)", true
		}
		left -= len(body)
		kept = append(kept, fmt.Sprintf("%s wrote:\n%s\n", all[i].Author.Login, body))
	}
	if len(kept) < len(all) {
		shortened = true
	}
	if len(all) == 0 {
		b.WriteString("comments: none\n")
		return shortened
	}
	b.WriteString("comments, oldest first:\n")
	for _, k := range slices.Backward(kept) {
		b.WriteString(k)
	}
	return shortened
}

func joinWords(ws []string) string {
	switch len(ws) {
	case 0:
		return ""
	case 1:
		return ws[0]
	}
	return strings.Join(ws[:len(ws)-1], ", ") + " and " + ws[len(ws)-1]
}

func isAre(n int) string {
	if n == 1 {
		return "was"
	}
	return "were"
}

// Block is the catalog entry and implementation of decide.ask.
func Block() steps.Block {
	return steps.Block{Impl: New(), Type: workflow.StepType{ID: Step, Kind: workflow.KindAction,
		Title: "Decide", Category: workflow.CategoryAI, Icon: "scale",
		Description: "Asks the decision model one fixed question and hands on its answer, so later steps can branch on it or " +
			"check it in an if. Without a decision model the language model answers at temperature 0. It writes nothing. " +
			"The question is the only instruction; what it looks at is shown to the model as untrusted data. The reason is model text.",
		Inputs: []workflow.Input{
			{Name: "question", Type: workflow.TypeString, Required: true, Literal: true, MaxLength: MaxQuestion,
				Description: "The question, such as \"Does this change need an update of the user documentation?\". It is the only text the model reads as its instruction."},
			{Name: "kind", Type: workflow.TypeString, Literal: true, Default: steps.QuestionYesNo, Enum: []string{steps.QuestionYesNo, steps.QuestionChoice},
				Description: "yes_no (the default) answers yes or no; choice picks one of choices."},
			{Name: "choices", Type: "list<string>", Literal: true, MaxItems: MaxChoices, MaxLength: MaxChoice,
				Description: "The answers a choice question may take, 2 to 10, one line each; only with kind choice."},
			{Name: "threshold", Type: workflow.TypeNumber, Literal: true, Default: DefaultThreshold, Min: workflow.Bound(0), Max: workflow.Bound(1),
				Description: "The probability of yes the answer needs to be yes, above 0 and at most 1; only with kind yes_no. A language model answers yes or no without a probability."},
			{Name: "context", Type: "list<string>", Literal: true, Default: []any{}, Enum: workflow.AgentContext, MaxItems: len(workflow.AgentContext),
				Description: "What the server fetches about the run's item for the question: item (title, description, author, labels), item.diff (a pull request's changed files and patches) and item.comments. Nothing is fetched unless it is named here. Each is capped; runs without an item have none."},
			{Name: "about", Type: workflow.TypeData,
				Description: "Further values the question is about, usually placed with templates such as {{ steps.list.items }} or {{ event.body }}; a text that is one template alone keeps the value's JSON type. Treated as untrusted data and cut at 16 KiB. A question needs this or context."},
		},
		Outputs: []workflow.Output{
			{Name: "yes", Type: workflow.TypeBoolean, Requires: &workflow.Requirement{Input: "kind", Value: steps.QuestionYesNo}, Description: "Whether the answer is yes; only with kind yes_no."},
			{Name: "choice", Type: workflow.TypeString, Requires: &workflow.Requirement{Input: "kind", Value: steps.QuestionChoice}, Description: "The chosen answer, spelled as in choices; only with kind choice."},
			{Name: "probability", Type: workflow.TypeNumber, Description: "The decision model's probability of yes, or of the chosen answer. The language model gives 1 for what it answered and 0 for no."},
			{Name: "reason", Type: workflow.TypeString, Description: "Why, in the model's words: model text, never rendered. Empty when the model gave none (the decision model gives no reason)."},
			{Name: "model", Type: workflow.TypeString, Description: "The name of the model that answered."},
			{Name: "source", Type: workflow.TypeString, Enum: []string{steps.SourceDecisionModel, steps.SourceLanguageModel},
				Description: "decision_model or language_model: which of the two answered."},
		}}}
}
