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
		return steps.Result{}, steps.Fail(fmt.Sprintf("No service is called %q; add it under Integrations or name another one.", name), nil)
	case err != nil:
		return steps.Result{}, err
	case !info.Chat:
		return steps.Result{}, steps.Fail(fmt.Sprintf("The service %q is an HTTP service; notify.send needs a Slack, Mattermost or Discord one (http.request calls HTTP APIs).", name), nil)
	}
	pv := steps.Preview{Kind: "message", Title: name, Body: text}
	cut := ""
	if info.MessageCut != nil {
		if limit := info.MessageCut(text); limit > 0 {
			cut = fmt.Sprintf("%s takes at most %d characters, so the end of the text was cut.", serviceTitle(info.Kind), limit)
			pv.Notes = append(pv.Notes, cut)
		}
	}
	if env.Run.DryRun {
		return steps.Result{Preview: &pv, Note: strings.TrimSpace("Dry run: the message is only shown, nothing was sent. " + cut)}, nil
	}
	what := "The message to " + name
	if _, err := steps.SendOnce(ctx, env, claim, false, what, func(ctx context.Context) (sent, error) {
		return sent{Integration: name}, env.Integrations.Send(ctx, name, text)
	}); err != nil {
		return steps.Result{}, err
	}
	pv.Posted = true
	return steps.Result{Outputs: map[string]any{"sent": true}, Preview: &pv, Note: strings.TrimSpace("Sent the message to " + name + ". " + cut)}, nil
}

func serviceTitle(kind string) string {
	switch kind {
	case "slack":
		return "Slack"
	case "mattermost":
		return "Mattermost"
	case "discord":
		return "Discord"
	}
	return "The service"
}

// Block is the catalog entry and implementation of notify.send.
func Block() steps.Block {
	return steps.Block{Impl: Send{}, Type: workflow.StepType{ID: Step, Kind: workflow.KindAction,
		Title: "Send a message", Category: workflow.CategoryMessages, Icon: "send",
		Description: "Posts a message to a Slack, Mattermost or Discord service an admin set up under Integrations. Mass " +
			"mentions (@channel, @here, @everyone) are defused, and a message whose delivery is unknown after a crash is never sent twice.",
		Inputs: []workflow.Input{
			{Name: "integration", Type: workflow.TypeString, Required: true, Literal: true, Format: workflow.FormatChat,
				MaxLength: workflow.MaxIntegrationName, Description: "The chat service's name, as it is called under Integrations."},
			{Name: "text", Type: workflow.TypeString, Required: true, MaxLength: MaxText,
				Description: "The message. Longer texts are cut (Discord 2000 characters, Mattermost 16383, Slack 40000) and the step's note says so. For Slack, Markdown headings, bold text and links are converted."},
		},
		Outputs: []workflow.Output{
			{Name: "sent", Type: workflow.TypeBoolean, Description: "True once the service took the message."},
		}}}
}
