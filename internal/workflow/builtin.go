package workflow

import (
	"fmt"
	"slices"
)

// NewCatalog returns the catalog of the events, object types and setting
// types this package defines plus the given step types, in their order.
// The step types come from the packages that implement them (see
// internal/blocks), so this package names none; a duplicate id or an
// unknown kind is an error. Each call returns a fresh copy.
func NewCatalog(steps []StepType) (*Catalog, error) {
	return NewCatalogWithEvents(steps, nil)
}

// NewCatalogWithEvents is NewCatalog with the events of the triggers
// without an item (package triggers) after this package's own. An event
// named twice, or one that claims a source with an item, is an error.
func NewCatalogWithEvents(steps []StepType, events []EventType) (*Catalog, error) {
	evs := Events()
	for _, ev := range events {
		switch {
		case ev.Name == "":
			return nil, fmt.Errorf("workflow: an event has no name")
		case slices.ContainsFunc(evs, func(e EventType) bool { return e.Name == ev.Name }):
			return nil, fmt.Errorf("workflow: the event %q is listed twice", ev.Name)
		case ev.HasItem() || ev.ForgeEvent != "" || ev.Watched || ev.Dashboard:
			return nil, fmt.Errorf("workflow: the event %q of a trigger must have no item", ev.Name)
		}
		evs = append(evs, ev)
	}
	seen := map[string]bool{}
	for _, st := range steps {
		switch {
		case st.ID == "":
			return nil, fmt.Errorf("workflow: a step type has no id")
		case seen[st.ID]:
			return nil, fmt.Errorf("workflow: the step type %q is listed twice", st.ID)
		case st.Kind != KindAgent && st.Kind != KindAction:
			return nil, fmt.Errorf("workflow: the step type %q has the unknown kind %q", st.ID, st.Kind)
		}
		seen[st.ID] = true
	}
	return &Catalog{Triggers: triggerTypes(evs), Events: evs, Steps: slices.Clone(steps), Types: ObjectTypes(), Settings: SettingTypes(), Groups: StepGroups()}, nil
}

// Events are the trigger events the engine knows, in the order the catalog
// lists them.
func Events() []EventType {
	return []EventType{
		{Name: "issue.opened", Title: "Issue opened", Category: CategoryIssues, Icon: "circle-dot", Source: SourceRepository, ForgeEvent: "issue_opened", Item: OnIssue, Sender: true, Description: "An issue was opened."},
		{Name: "issue.reopened", Title: "Issue reopened", Category: CategoryIssues, Icon: "rotate-ccw", Source: SourceRepository, ForgeEvent: "issue_reopened", Item: OnIssue, Description: "An issue was reopened."},
		{Name: "issue.updated", Title: "Issue updated", Category: CategoryIssues, Icon: "pencil", Source: SourceRepository, ForgeEvent: "issue_updated", Item: OnIssue,
			Description: "An issue was edited, labeled or otherwise changed in a way no other event covers."},
		{Name: "issue.closed", Title: "Issue closed", Category: CategoryIssues, Icon: "circle-check", Source: SourceRepository, ForgeEvent: "issue_closed", Item: OnIssue, Description: "An issue was closed."},
		{Name: "issue.assigned_to_assistant", Title: "Assistant assigned", Category: CategoryIssues, Icon: "user-check", Source: SourceRepository, ForgeEvent: "issue_assigned", Item: OnIssue,
			Description: "The assistant's account or handle was assigned to an issue. The code host does not say by whom."},
		{Name: "pull.opened", Title: "Pull request opened", Category: CategoryPulls, Icon: "git-pull-request", Source: SourceRepository, ForgeEvent: "pull_opened", Item: OnPull, Sender: true, Description: "A pull request was opened."},
		{Name: "pull.reopened", Title: "Pull request reopened", Category: CategoryPulls, Icon: "git-pull-request-arrow", Source: SourceRepository, ForgeEvent: "pull_reopened", Item: OnPull, Description: "A pull request was reopened."},
		{Name: "pull.head_changed", Title: "New commits pushed", Category: CategoryPulls, Icon: "git-commit-horizontal", Source: SourceRepository, ForgeEvent: "pull_head_changed", Item: OnPull,
			Description: "A pull request got new commits or was force-pushed."},
		{Name: "pull.review_requested", Title: "Review requested", Category: CategoryPulls, Icon: "eye", Source: SourceRepository, ForgeEvent: "pull_review_requested", Item: OnPull, Rerun: true,
			Description: "The assistant's handle was asked to review a pull request. The code host does not say by whom."},
		{Name: "pull.ready_for_review", Title: "Ready for review", Category: CategoryPulls, Icon: "git-pull-request-draft", Source: SourceRepository, ForgeEvent: "pull_ready_for_review", Item: OnPull,
			Description: "A draft pull request was marked ready for review."},
		{Name: "pull.updated", Title: "Pull request updated", Category: CategoryPulls, Icon: "pencil", Source: SourceRepository, ForgeEvent: "pull_updated", Item: OnPull, Description: "A pull request changed in a way no other event covers."},
		{Name: "pull.closed", Title: "Pull request closed", Category: CategoryPulls, Icon: "git-pull-request-closed", Source: SourceRepository, ForgeEvent: "pull_closed", Item: OnPull,
			Description: "A pull request was closed or merged; item.merged tells which. A wait with of also sees it from the pull request's state on each poll, when the event came while the run was busy or the pull request was deleted (then item.merged is false)."},
		{Name: EventCommentCreated, Title: "Comment", Category: CategoryComments, Icon: "message-square", Source: SourceRepository, ForgeEvent: "comment_created", Item: "any", Sender: true,
			Description: "Someone other than the assistant commented on an issue or pull request. Use command to match a comment command."},
		{Name: "workflow.started", Title: "Started by a workflow", Category: CategoryOtherWorkflows, Icon: "workflow", Source: SourceWorkflow, Item: "any",
			Description: "Another workflow's workflow.start step started this one on its item. Only workflows with this trigger can be started that way."},
		{Name: "comment.thumbs_up", Title: "Thumbs-up on a comment", Category: CategoryComments, Icon: "thumbs-up", Source: SourceRepository, Item: "any", Sender: true, Watched: true, Target: "comment",
			Description: "Someone with write access gave a thumbs-up to the comment a step posted, after its current text was written. When the comment is deleted while a wait watches it, the run ends quietly with outcome comment_deleted."},
		{Name: "pull.feedback", Title: "Review feedback", Category: CategoryPulls, Icon: "message-square-reply", Source: SourceRepository, Item: OnPull, Sender: true, Watched: true, Target: OnPull,
			Description: "Someone with write access left a review or inline comment on the pull request a step opened that the assistant has not answered. It fires once per new head commit or newest item, so feedback a failed step left unanswered waits for something new. event.feedback lists the items it counted; a later event counts only newer ones."},
		{Name: EventDashboardAnswered, Title: "Answer on the run's page", Category: CategoryGeneral, Icon: "mouse-pointer-click", Source: SourceDashboard, Dashboard: true,
			Description: "An admin pressed the case's button on the run's page in the dashboard, with an optional note. Only in a wait, in runs with or without an item: each case holding it is one button, labelled with the case's name, and the wait's message is shown above them. event.by is the admin, event.note the note."},
	}
}

// ObjectTypes are the named types values in a definition can have, in the
// order the catalog lists them.
func ObjectTypes() []ObjectType {
	const read = " The run's own item is read once, when the run starts."
	issue := []Output{
		{Name: "kind", Type: TypeString, Enum: []string{OnIssue, OnPull}, Description: "Whether the item is an issue or a pull request."},
		{Name: "number", Type: TypeInteger, Description: "The item's number."},
		{Name: "title", Type: TypeString, Description: "Title, written by whoever opened it."},
		{Name: "body", Type: TypeString, Description: "Description, written by whoever opened it."},
		{Name: "url", Type: TypeString, Description: "Link to the item."},
		{Name: "state", Type: TypeString, Enum: []string{"open", "closed"}, Description: "Open or closed." + read},
		{Name: "author", Type: TypeLogin, Description: "Who opened it."},
		{Name: "by_assistant", Type: TypeBoolean, Description: "True when the assistant opened it."},
		{Name: "labels", Type: "list<string>", Description: "Its labels." + read},
		{Name: "assignees", Type: "list<login>", Description: "Who is assigned." + read},
		{Name: "repository", Type: TypeRepository, Description: "The repository, as account:owner/name."},
	}
	pull := append(append([]Output{}, issue...),
		Output{Name: "draft", Type: TypeBoolean, Description: "True for a draft." + read},
		Output{Name: "merged", Type: TypeBoolean, Description: "True once merged." + read},
		Output{Name: "fork", Type: TypeBoolean, Description: "True when the head lives in another repository."},
		Output{Name: "head_sha", Type: TypeString, Description: "The head commit."},
		Output{Name: "head_ref", Type: TypeString, Description: "The head branch, named by the pull request's author."},
		Output{Name: "base_ref", Type: TypeString, Description: "The branch it would merge into."},
	)
	return []ObjectType{
		{Name: "item", Description: "The issue or pull request a run is about, as it was when the run started. Pull request fields are missing on issues.", Fields: pull},
		{Name: OnIssue, Description: "An issue.", Fields: issue},
		{Name: OnPull, Description: "A pull request.", Fields: pull},
		{Name: "comment", Description: "A comment.", Fields: []Output{
			{Name: "id", Type: TypeInteger, Description: "The code host's id of the comment."},
			{Name: "url", Type: TypeString, Description: "Link to the comment."},
			{Name: "body", Type: TypeString, Description: "Its text."},
			{Name: "author", Type: TypeLogin, Description: "Who wrote it."},
		}},
		{Name: "command", Description: "A comment command such as /oak fix.", Fields: []Output{
			{Name: "name", Type: TypeString, Description: "The command's name."},
			{Name: "args", Type: TypeString, Description: "The rest of the command's line."},
			{Name: "note", Type: TypeString, Description: "Everything after the command's name to the end of the comment."},
		}},
		{Name: "event", Description: "An event that started a run, ended a wait or cancelled a run.", Fields: []Output{
			{Name: "name", Type: TypeString, Description: "The neutral event name; comment.created for commands."},
			{Name: "author", Type: TypeLogin, Description: "Who caused it, missing when the code host does not say."},
			{Name: "item", Type: "item", Description: "The issue or pull request it happened on."},
			{Name: "comment", Type: "comment", Description: "The comment, for comments and commands."},
			{Name: "command", Type: "command", Description: "The command, when a command matched."},
			{Name: "feedback", Type: "list<feedback_item>",
				Description: "For pull.feedback, the review feedback it counted, which the step answering it should answer and no other; missing for other events."},
			{Name: "by", Type: TypeLogin, Description: "For dashboard.answered, the admin who answered; missing for other events."},
			{Name: "note", Type: TypeString, Description: "For dashboard.answered, the note the admin wrote, a person's text; missing when there is none."},
		}},
		{Name: "feedback_item", Description: "A review or inline comment a pull.feedback event counted.", Fields: []Output{
			{Name: "kind", Type: TypeString, Enum: []string{"review", "inline"}, Description: "A submitted review or an inline comment."},
			{Name: "id", Type: TypeInteger, Description: "The code host's id of the review or comment."},
		}},
		{Name: "changes", Description: "Files an editing agent changed, uploaded by the runner and checked again before any commit."},
		{Name: "review", Description: "A vetted review result: verdict, summary, findings and head_sha, the commit it was written for."},
		{Name: "triage", Description: "A vetted triage result."},
		{Name: "triage_draft", Description: "What a triage comment is worded from: the vetted triage and what it offered. The comment says what is set from the issue itself."},
		{Name: "enrichment", Description: "A vetted bug enrichment result."},
		{Name: "fix_plan", Description: "A fix plan."},
		{Name: "fix_replies", Description: "Answers to review feedback, one per item."},
	}
}
