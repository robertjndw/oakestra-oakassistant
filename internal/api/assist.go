package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/robertjndw/oakestra-oakassistant/internal/assist"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// assistBody is a turn of the workflow assistant: the conversation, oldest
// first and ending with the admin's message, and the draft as it is now in
// the canonical JSON form, if there is one.
type assistBody struct {
	Messages   []assist.Message `json:"messages"`
	Definition json.RawMessage  `json:"definition"`
}

// assistJSON is the assistant's answer. definition and yaml are left out
// when the model only asked; problems are what a save would refuse in the
// definition, as validate has them.
type assistJSON struct {
	Message    string            `json:"message"`
	Definition json.RawMessage   `json:"definition,omitempty"`
	YAML       string            `json:"yaml,omitempty"`
	Questions  []assist.Question `json:"questions"`
	Problems   workflow.Problems `json:"problems"`
	Warnings   []string          `json:"warnings"`
	Attempts   int               `json:"attempts"`
	Model      string            `json:"model"`
}

// noAssistantModel is the answer while no endpoint can serve the
// assistant: nothing the request could change.
func noAssistantModel() *httpx.Error {
	return httpx.InvalidState("No language model is set up for the assistant. Add a model on the Models page first.")
}

// assistWorkflow drafts a workflow from the admin's words. It stores
// nothing: the draft goes back to the editor, and saving it is a save like
// any other. Admin only, since it makes the model generate and its
// validation reads the forge.
func (a *API) assistWorkflow(w http.ResponseWriter, r *http.Request) {
	en, ok := a.engine(w, r)
	if !ok {
		return
	}
	var b assistBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := assist.CheckMessages(b.Messages); err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("%s", err.Error()))
		return
	}
	var cur *workflow.Definition
	if len(b.Definition) > 0 && string(b.Definition) != "null" {
		d, err := workflowBody{Definition: b.Definition}.decode()
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		cur = d
	}
	if a.opts.LLM == nil {
		httpx.WriteError(w, r, noAssistantModel())
		return
	}
	names, err := a.assistNames(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	as := assist.New(assist.Options{Endpoints: a.opts.LLM, Catalog: en.Catalog(), Logger: a.log,
		Validate: func(ctx context.Context, d *workflow.Definition) (workflow.Problems, []string, error) {
			ctx, cancel := context.WithTimeout(ctx, forgeTimeout)
			defer cancel()
			return en.Validate(ctx, d)
		}})
	reply, err := as.Turn(r.Context(), assist.Request{Messages: b.Messages, Definition: cur, Names: names})
	if err != nil {
		httpx.WriteError(w, r, assistError(err))
		return
	}
	out := assistJSON{Message: reply.Message, Questions: reply.Questions, Problems: reply.Problems,
		Warnings: reply.Warnings, Attempts: reply.Attempts, Model: reply.Model}
	if reply.Definition != nil {
		if out.Definition, err = encodeDefinition(reply.Definition); err == nil {
			var y []byte
			y, err = reply.Definition.EncodeYAML()
			out.YAML = string(y)
		}
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// assistError maps the assistant's errors: the request's limits are a 400,
// a missing model the sentence that says where to add one, a model that
// failed a 502 with the assistant's sentence; anything else is what
// validate would answer.
func assistError(err error) error {
	if re, ok := errors.AsType[*assist.RequestError](err); ok {
		return httpx.BadRequest("%s", re.Msg)
	}
	if errors.Is(err, llm.ErrNoEndpoint) {
		return noAssistantModel().Wrap(err)
	}
	if me, ok := errors.AsType[*assist.ModelError](err); ok {
		return httpx.Errorf(http.StatusBadGateway, httpx.CodeUnavailable, "%s", me.Msg).Wrap(err)
	}
	return workflowError(llmError(err))
}

// assistNames are the names a draft may use: accounts, repository
// references and integrations with their kind. Names only: no address,
// configuration or secret reaches the model.
func (a *API) assistNames(ctx context.Context) (assist.Names, error) {
	n := assist.Names{Accounts: []string{}, Repositories: []string{}}
	conns, err := a.opts.Forges.ListConnections(ctx)
	if err != nil {
		return n, err
	}
	byID := map[string]string{}
	for _, c := range conns {
		byID[c.ID] = c.Name
		n.Accounts = append(n.Accounts, c.Name)
	}
	repos, err := a.opts.Forges.ListRepositories(ctx, forge.RepositoryFilter{})
	if err != nil {
		return n, err
	}
	for _, r := range repos {
		if name, ok := byID[r.ConnectionID]; ok {
			n.Repositories = append(n.Repositories, name+":"+r.Repo.FullName())
		}
	}
	if a.opts.Integrations != nil {
		is, err := a.opts.Integrations.List(ctx)
		if err != nil {
			return n, err
		}
		for _, i := range is {
			n.Integrations = append(n.Integrations, assist.Integration{Name: i.Name, Kind: string(i.Kind), Chat: i.Kind.IsChat()})
		}
	}
	return n, nil
}
