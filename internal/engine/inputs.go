package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// inputsError is why a step's inputs cannot be resolved from the run's data.
// The data is the same on the next try, so the step is skipped or failed
// instead of retried.
type inputsError struct {
	reason string
	skip   bool
}

func (e *inputsError) Error() string { return "engine: resolve inputs: " + e.reason }

// resolveInputs renders the inputs of s and checks the values against each
// input's fixed list and bounds. Validate only knows a templated value's type.
func (e *Engine) resolveInputs(st *state, s *workflow.Step, typ workflow.StepType, data map[string]any) (map[string]any, *inputsError) {
	with := withoutEmpty(typ, s.With, data)
	inputs, err := workflow.ResolveInputs(typ, with, data)
	if miss, ok := errors.AsType[*workflow.MissingError](err); ok {
		return nil, &inputsError{reason: missingReason(st, miss), skip: true}
	}
	fail := func(why string) (map[string]any, *inputsError) {
		return nil, &inputsError{reason: fmt.Sprintf("The step %s could not start. %s", stepLabel(s), why)}
	}
	if err != nil {
		if why := structureInText(typ, with, data); why != "" {
			return fail(why)
		}
		if mis, ok := errors.AsType[*workflow.MismatchError](err); ok {
			return fail(mis.Error())
		}
		e.log.Warn("engine: a step's inputs could not be resolved", "run", st.run.ID, "step", stepLabel(s), "err", err)
		return nil, &inputsError{reason: fmt.Sprintf("The inputs of the step %s could not be resolved.", stepLabel(s))}
	}
	for _, in := range typ.Inputs {
		if _, set := with[in.Name]; !set || in.Fenced || in.Verbatim {
			continue
		}
		if why := outOfRange(in, inputs[in.Name]); why != "" {
			return fail(why)
		}
	}
	return inputs, nil
}

// withoutEmpty leaves out the optional inputs whose template gives null, or an
// empty text where a number, a boolean or a value from a fixed list belongs
// (a form field left empty), so they take their default.
func withoutEmpty(typ workflow.StepType, with, data map[string]any) map[string]any {
	out := with
	for _, in := range typ.Inputs {
		if in.Required || in.Fenced || in.Verbatim {
			continue
		}
		switch in.Type {
		case workflow.TypeString, workflow.TypeInteger, workflow.TypeNumber, workflow.TypeBoolean:
		default:
			continue
		}
		path, ok := workflow.ExactReference(with[in.Name])
		if !ok {
			continue
		}
		v, err := workflow.Lookup(data, path)
		if err != nil || (v != nil && (v != "" || (in.Type == workflow.TypeString && len(in.Enum) == 0))) {
			continue
		}
		if len(out) == len(with) {
			out = maps.Clone(with)
		}
		delete(out, in.Name)
	}
	return out
}

// structureInText is the sentence for a list or an object that a template
// places where text belongs, "" when there is none. It leaves out the value,
// which can be anybody's text.
func structureInText(typ workflow.StepType, with, data map[string]any) string {
	for _, in := range typ.Inputs {
		if in.Fenced || in.Verbatim {
			continue
		}
		if path := structurePath(with[in.Name], data, in.Type == workflow.TypeString); path != "" {
			return fmt.Sprintf("The input %s places %s inside text, but it is a list or an object. Name a field inside it, such as %s.name.",
				in.Name, path, path)
		}
	}
	return ""
}

func structurePath(v any, data map[string]any, text bool) string {
	switch t := v.(type) {
	case string:
		if _, exact := workflow.ExactReference(t); exact && !text {
			return ""
		}
		for _, p := range workflow.References(t) {
			got, err := workflow.Lookup(data, p)
			if err != nil {
				continue
			}
			switch got.(type) {
			case map[string]any, []any:
				return p
			}
		}
	case []any:
		for _, x := range t {
			if p := structurePath(x, data, false); p != "" {
				return p
			}
		}
	case map[string]any:
		for _, x := range t {
			if p := structurePath(x, data, false); p != "" {
				return p
			}
		}
	}
	return ""
}

// outOfRange is the sentence for a value outside the input's fixed list or
// bounds, "" when it fits. The rules are those of workflow.Validate for a
// written-out value.
func outOfRange(in workflow.Input, v any) string {
	switch t := v.(type) {
	case string:
		if len(in.Enum) > 0 && !slices.Contains(in.Enum, t) {
			return fmt.Sprintf("The input %s takes one of %s, but this run gave it another value.", in.Name, strings.Join(in.Enum, ", "))
		}
	case []any:
		for _, x := range t {
			if why := outOfRange(workflow.Input{Name: in.Name, Enum: in.Enum}, x); why != "" {
				return why
			}
		}
	case int64:
		return outOfBounds(in, float64(t))
	case int:
		return outOfBounds(in, float64(t))
	case float64:
		return outOfBounds(in, t)
	}
	return ""
}

func outOfBounds(in workflow.Input, f float64) string {
	low, high := in.Min != nil && f < *in.Min, in.Max != nil && f > *in.Max
	switch {
	case !low && !high:
		return ""
	case in.Min != nil && in.Max != nil:
		return fmt.Sprintf("The input %s must be between %g and %g, but this run gave it a value outside that range.", in.Name, *in.Min, *in.Max)
	case low:
		return fmt.Sprintf("The input %s must be at least %g, but this run gave it a smaller value.", in.Name, *in.Min)
	}
	return fmt.Sprintf("The input %s must be at most %g, but this run gave it a larger value.", in.Name, *in.Max)
}

// envFailed skips or fails a step that has started when its inputs no longer
// resolve: a retry can take away an output it started with. Any other error
// of env is transient and returned.
func (e *Engine) envFailed(ctx context.Context, st *state, s *workflow.Step, row *stepRow, err error, finally bool) error {
	bad, ok := errors.AsType[*inputsError](err)
	switch {
	case !ok:
		return err
	case bad.skip:
		return e.skipRow(ctx, st, row, bad.reason, finally)
	}
	return e.failRow(ctx, st, s, row, bad.reason, finally)
}

// refreshInputs stores the inputs of a step that runs again. After a retry
// they can name the new job of an earlier step, and the change set to release
// is looked up through them.
func (e *Engine) refreshInputs(ctx context.Context, row *stepRow, inputs map[string]any) error {
	raw := boundedJSON(inputs, maxInputsBytes)
	if row.Attempt <= 1 || raw == string(row.Inputs) {
		return nil
	}
	e.at("db:inputs")
	if _, err := e.o.DB.ExecContext(ctx, `UPDATE run_steps SET inputs = ?, updated_at = ? WHERE id = ? AND state = 'running'`,
		raw, store.Millis(e.now()), row.ID); err != nil {
		return err
	}
	row.Inputs = []byte(raw)
	return nil
}

func missingReason(st *state, m *workflow.MissingError) string {
	if m.Skipped {
		return fmt.Sprintf("It needs %s, which is missing because the step %s was skipped.", m.Path, m.Step)
	}
	if st.run.DryRun && m.Step != "" {
		// Agent steps really run in a dry run and have no preview.
		if row := latestDone(st, m.Step); row != nil && len(row.Preview) > 0 {
			return fmt.Sprintf("A dry run only previews the step %s, so %s has no value and this step was skipped.", m.Step, m.Path)
		}
	}
	return fmt.Sprintf("It needs %s, which has no value.", m.Path)
}

// durationText is a wait's or a delay's length for people: "2 days",
// "1 hour 30 minutes".
func durationText(d time.Duration) string {
	var parts []string
	for _, u := range []struct {
		size time.Duration
		name string
	}{{24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}} {
		n := d / u.size
		d -= n * u.size
		switch {
		case n == 1:
			parts = append(parts, "1 "+u.name)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %ss", n, u.name))
		}
	}
	if len(parts) == 0 {
		return "less than a minute"
	}
	return strings.Join(parts, " ")
}

// describeCase says in words what meets a wait's case. The run's page words
// an open wait the same way.
func (e *Engine) describeCase(ms []workflow.Match) string {
	parts := make([]string, 0, len(ms))
	for _, m := range ms {
		var s string
		switch {
		case m.Command != "":
			s = fmt.Sprintf("the %s %s command", e.o.Trigger, m.Command)
			if m.Of != "" {
				s += " on the result of the step " + m.Of
			}
		case m.Event == "comment.thumbs_up":
			s = "a thumbs-up"
			if m.Of != "" {
				s += " on the comment of the step " + m.Of
			}
		case m.Event == "pull.feedback":
			s = "review feedback on the pull request"
		case m.Event == "pull.closed":
			s = "the pull request being closed or merged"
		case m.Event == "issue.closed":
			s = "the issue being closed"
		case m.Event == workflow.EventDashboardAnswered:
			s = "an answer on the run's page"
		default:
			s = describeMatchers([]workflow.Match{m})
			for _, ev := range e.catalog.Events {
				if ev.Name == m.Event {
					s = "the event " + ev.Title
				}
			}
		}
		if m.By == workflow.ByItemAuthor {
			s += " by whoever opened the item"
		}
		if len(m.From) > 0 {
			s += " by " + strings.Join(m.From, " or ")
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " or ")
}
