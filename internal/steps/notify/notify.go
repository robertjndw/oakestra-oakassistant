package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Step is the id of the step type.
const Step = "notify.send"

// MaxText bounds the text input; each chat service cuts to its own,
// smaller limit.
const MaxText = 40000

// Send is the action step type notify.send.
type Send struct{}

var _ steps.ActionStep = Send{}

// sent is the result kept in the claim.
type sent struct {
	Integration string `json:"integration"`
}

// Run implements steps.ActionStep.
func (Send) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	name, _ := env.Inputs["integration"].(string)
	text, _ := env.Inputs["text"].(string)
	if strings.TrimSpace(text) == "" {
		return steps.Result{}, steps.Skip("There is no text to send.")
	}
	info, err := env.Integrations.Lookup(ctx, name)
	switch {
	case errors.Is(err, steps.ErrNoIntegration):
		return steps.Result{}, steps.Fail(fmt.Sprintf("No integration is called %q; add it under Integrations or name another one.", name), nil)
	case err != nil:
		return steps.Result{}, err
	case !info.Chat:
		return steps.Result{}, steps.Fail(fmt.Sprintf("The integration %q is an HTTP integration; notify.send needs a Slack, Mattermost or Discord one (http.request calls HTTP APIs).", name), nil)
	}
	pv := steps.Preview{Kind: "message", Title: name, Body: text}
	if env.Run.DryRun {
		pv.Notes = []string{"Dry run: the message was not sent."}
		return steps.Result{Preview: &pv, Note: "Dry run: the message is only shown, nothing was sent."}, nil
	}
	what := "The message to " + name
	if _, err := steps.SendOnce(ctx, env, claim, false, what, func(ctx context.Context) (sent, error) {
		return sent{Integration: name}, env.Integrations.Send(ctx, name, text)
	}); err != nil {
		return steps.Result{}, err
	}
	pv.Posted = true
	return steps.Result{Outputs: map[string]any{"sent": true}, Preview: &pv, Note: "Sent the message to " + name + "."}, nil
}

// Block is the catalog entry and implementation of notify.send.
func Block() steps.Block {
	return steps.Block{Impl: Send{}, Type: workflow.StepType{ID: Step, Kind: workflow.KindAction,
		Title: "Send a message", Category: workflow.CategoryIntegrations, Icon: "send",
		Description: "Posts a message to a Slack, Mattermost or Discord integration an admin set up under Integrations. Mass " +
			"mentions (@channel, @here, @everyone) are defused, and a message whose delivery is unknown after a crash is never sent twice.",
		Inputs: []workflow.Input{
			{Name: "integration", Type: workflow.TypeString, Required: true, Literal: true, Format: workflow.FormatChat,
				MaxLength: workflow.MaxIntegrationName, Description: "The chat integration's name, as it is called under Integrations."},
			{Name: "text", Type: workflow.TypeString, Required: true, MaxLength: MaxText,
				Description: "The message; cut to what the service takes."},
		},
		Outputs: []workflow.Output{
			{Name: "sent", Type: workflow.TypeBoolean, Description: "True once the service took the message."},
		}}}
}
