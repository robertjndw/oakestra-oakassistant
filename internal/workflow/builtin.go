package workflow

// Builtin returns the catalog of the events and step types OakAssistant
// ships. Inputs that replace a feature option keep its name, default and
// bounds (see the features packages), so importing a repository's options
// fills the inputs one to one. Each call returns a fresh copy.
func Builtin() *Catalog {
	return &Catalog{Events: builtinEvents(), Steps: builtinSteps(), Types: builtinTypes(), Settings: SettingTypes()}
}

func f64(v float64) *float64 { return new(v) }

// The agent step's tools and context, as its inputs take them.
const (
	AgentToolsRead    = "read"
	AgentToolsRun     = "run"
	AgentToolsEdit    = "edit"
	AgentToolsEditRun = "edit_run"

	ContextItem     = "item"
	ContextDiff     = "item.diff"
	ContextComments = "item.comments"
)

var (
	// AgentTools are the values of the agent step's tools input.
	AgentTools = []string{AgentToolsRead, AgentToolsRun, AgentToolsEdit, AgentToolsEditRun}
	// AgentContext are the values of the agent step's context input.
	AgentContext = []string{ContextItem, ContextDiff, ContextComments}
)

// AgentEdits reports whether an agent step's tools value lets the model
// change files, so the step has a changes output.
func AgentEdits(tools string) bool { return tools == AgentToolsEdit || tools == AgentToolsEditRun }

func builtinEvents() []EventType {
	return []EventType{
		{Name: "issue.opened", ForgeEvent: "issue_opened", Item: OnIssue, Sender: true, Description: "An issue was opened."},
		{Name: "issue.reopened", ForgeEvent: "issue_reopened", Item: OnIssue, Description: "An issue was reopened."},
		{Name: "issue.updated", ForgeEvent: "issue_updated", Item: OnIssue,
			Description: "An issue was edited, labeled or otherwise changed in a way no other event covers."},
		{Name: "issue.closed", ForgeEvent: "issue_closed", Item: OnIssue, Description: "An issue was closed."},
		{Name: "issue.assigned_to_assistant", ForgeEvent: "issue_assigned", Item: OnIssue,
			Description: "The assistant's account or handle was assigned to an issue. The forge does not say by whom."},
		{Name: "pull.opened", ForgeEvent: "pull_opened", Item: OnPull, Sender: true, Description: "A pull request was opened."},
		{Name: "pull.reopened", ForgeEvent: "pull_reopened", Item: OnPull, Description: "A pull request was reopened."},
		{Name: "pull.head_changed", ForgeEvent: "pull_head_changed", Item: OnPull,
			Description: "A pull request got new commits or was force-pushed."},
		{Name: "pull.review_requested", ForgeEvent: "pull_review_requested", Item: OnPull, Rerun: true,
			Description: "The assistant's handle was asked to review a pull request. The forge does not say by whom."},
		{Name: "pull.ready_for_review", ForgeEvent: "pull_ready_for_review", Item: OnPull,
			Description: "A draft pull request was marked ready for review."},
		{Name: "pull.updated", ForgeEvent: "pull_updated", Item: OnPull, Description: "A pull request changed in a way no other event covers."},
		{Name: "pull.closed", ForgeEvent: "pull_closed", Item: OnPull,
			Description: "A pull request was closed or merged; item.merged tells which. A wait with of also sees it from the pull request's state on each poll, when the event came while the run was busy or the pull request was deleted (then item.merged is false)."},
		{Name: "comment.created", ForgeEvent: "comment_created", Item: "any", Sender: true,
			Description: "Someone other than the assistant commented on an issue or pull request. Use command to match a comment command."},
		{Name: "workflow.started", Item: "any",
			Description: "Another workflow's start_workflow step started this one on its item. Only workflows with this trigger can be started that way."},
		{Name: "comment.thumbs_up", Item: "any", Sender: true, Watched: true, Target: "comment",
			Description: "Someone with write access gave a thumbs-up to the comment a step posted, after its current text was written. When the comment is deleted while a wait watches it, the run ends quietly with outcome comment_deleted."},
		{Name: "pull.feedback", Item: OnPull, Sender: true, Watched: true, Target: OnPull,
			Description: "Someone with write access left a review or inline comment on the pull request a step opened that the assistant has not answered. It fires once per new head commit or newest item, so feedback a failed step left unanswered waits for something new. event.feedback lists the items it counted; a later event counts only newer ones."},
	}
}

func builtinTypes() []ObjectType {
	issue := []Output{
		{Name: "kind", Type: TypeString, Enum: []string{OnIssue, OnPull}, Description: "Whether the item is an issue or a pull request."},
		{Name: "number", Type: TypeInteger, Description: "The item's number."},
		{Name: "title", Type: TypeString, Description: "Title, written by whoever opened it."},
		{Name: "body", Type: TypeString, Description: "Description, written by whoever opened it."},
		{Name: "url", Type: TypeString, Description: "Link to the item."},
		{Name: "state", Type: TypeString, Enum: []string{"open", "closed"}, Description: "Open or closed."},
		{Name: "author", Type: TypeLogin, Description: "Who opened it."},
		{Name: "by_assistant", Type: TypeBoolean, Description: "True when the assistant opened it."},
		{Name: "labels", Type: "list<string>", Description: "Its labels."},
		{Name: "assignees", Type: "list<login>", Description: "Who is assigned."},
		{Name: "repository", Type: TypeRepository, Description: "The repository, as connection:owner/name."},
	}
	pull := append(append([]Output{}, issue...),
		Output{Name: "draft", Type: TypeBoolean, Description: "True for a draft."},
		Output{Name: "merged", Type: TypeBoolean, Description: "True once merged."},
		Output{Name: "fork", Type: TypeBoolean, Description: "True when the head lives in another repository."},
		Output{Name: "head_sha", Type: TypeString, Description: "The head commit."},
		Output{Name: "head_ref", Type: TypeString, Description: "The head branch, named by the pull request's author."},
		Output{Name: "base_ref", Type: TypeString, Description: "The branch it would merge into."},
	)
	return []ObjectType{
		{Name: "item", Description: "The issue or pull request a run is about. Pull request fields are missing on issues.", Fields: pull},
		{Name: OnIssue, Description: "An issue.", Fields: issue},
		{Name: OnPull, Description: "A pull request.", Fields: pull},
		{Name: "comment", Description: "A comment.", Fields: []Output{
			{Name: "id", Type: TypeInteger, Description: "The forge's id of the comment."},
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
			{Name: "author", Type: TypeLogin, Description: "Who caused it, missing when the forge does not say."},
			{Name: "item", Type: "item", Description: "The issue or pull request it happened on."},
			{Name: "comment", Type: "comment", Description: "The comment, for comments and commands."},
			{Name: "command", Type: "command", Description: "The command, when a command matched."},
			{Name: "feedback", Type: "list<feedback_item>",
				Description: "For pull.feedback, the review feedback it counted, which the step answering it should answer and no other; missing for other events."},
		}},
		{Name: "feedback_item", Description: "A review or inline comment a pull.feedback event counted.", Fields: []Output{
			{Name: "kind", Type: TypeString, Enum: []string{"review", "inline"}, Description: "A submitted review or an inline comment."},
			{Name: "id", Type: TypeInteger, Description: "The forge's id of the review or comment."},
		}},
		{Name: "changes", Description: "Files an editing agent changed, uploaded by the runner and checked again before any commit."},
		{Name: "review", Description: "A vetted review result: verdict, summary, findings and head_sha, the commit it was written for."},
		{Name: "triage", Description: "A vetted triage result."},
		{Name: "enrichment", Description: "A vetted bug enrichment result."},
		{Name: "fix_plan", Description: "A fix plan."},
		{Name: "fix_replies", Description: "Answers to review feedback, one per item."},
	}
}

// Option bounds shared by several step types, copied from the features
// packages so the import keeps them.
const (
	maxInstructions  = 4000
	maxLabelLen      = 100
	maxBranchPrefix  = 50
	maxProtected     = 50
	maxPRLabels      = 20
	maxChangedFiles  = 100
	maxListedLabels  = 100
	maxCommentLength = 65536
)

// instructionsInput is taken as written: guidance may talk about template
// languages, so {{ in it is ordinary text, and nothing a run reads can
// become text the model trusts.
func instructionsInput(what string) Input {
	return Input{Name: "instructions", Type: TypeString, Literal: true, Verbatim: true, Default: "", MaxLength: maxInstructions,
		Description: "The admins' guidance for " + what + ", shown to the model as trusted text."}
}

func onInput() Input {
	return Input{Name: "on", Type: "item", Description: "The issue or pull request to act on; the run's item when left out."}
}

// AfterPlan values: what a fix workflow does once its plan is posted.
const (
	AfterPlanStop  = "stop"
	AfterPlanAsk   = "ask"
	AfterPlanBuild = "build"
)

func afterPlanInput(desc string) Input {
	return Input{Name: "after_plan", Type: TypeString, Literal: true, Default: AfterPlanStop,
		Enum: []string{AfterPlanStop, AfterPlanAsk, AfterPlanBuild}, Description: desc}
}

func protectedPathsInput() Input {
	return Input{Name: "protected_paths", Type: "list<string>", Literal: true, Default: []any{".github/"}, MaxItems: maxProtected,
		MaxLength: 200, Format: FormatPathPrefix,
		Description: "Path prefixes the assistant never commits to."}
}

func maxChangedFilesInput() Input {
	return Input{Name: "max_changed_files", Type: TypeInteger, Default: int64(20), Min: f64(1), Max: f64(maxChangedFiles),
		Description: "The most files one change may touch."}
}

func builtinSteps() []StepType {
	return []StepType{
		{ID: "agent", Kind: KindAgent, Kit: "agent", Reads: true, DynamicOutput: "output",
			Description: "Runs the model on a checkout of a repository's default branch head with a prompt of the workflow's own. Its output is model text: steps that post it defuse it.",
			Inputs: []Input{
				{Name: "repository", Type: TypeRepository, Literal: true,
					Description: "The repository to check out, as connection:owner/name; the run's repository when left out. The runner gets a read-only clone token for this repository alone, and its changes can only be committed there."},
				{Name: "tools", Type: TypeString, Literal: true, Default: AgentToolsRead, Enum: AgentTools,
					Description: "read gives read-only tools; run adds commands without network where the checked-out repository has reproduction on; edit lets the model change files, which become the changes output; edit_run is edit with commands. The server grants what the checked-out repository allows and never more."},
				{Name: "context", Type: "list<string>", Literal: true, Default: []any{ContextItem}, Enum: AgentContext, MaxItems: len(AgentContext),
					Description: "What the server fetches about the run's item and shows the model, fenced as untrusted: item (title, description, author, labels), item.diff (a pull request's changed files and patches) and item.comments. Each is capped, and the prompt says what was cut."},
				{Name: "prompt", Type: TypeString, Required: true, MaxLength: 16000, Fenced: true,
					Description: "The task. Only the text written here reads as instructions; values placed into it with templates are untrusted data, fenced apart from it."},
				{Name: "output", Type: TypeSchema, Literal: true, Default: map[string]any{},
					Description: "The fields the model must return, at most 20, each mapped to string, integer, number, boolean or list<string>. Text is at most 8000 characters, a list at most 50 entries of 500."},
			},
			Outputs: []Output{
				{Name: "output", Type: TypeAny, Description: "The fields declared in the output input. Model text, never rendered."},
				{Name: "changes", Type: "changes", Description: "The files the model changed; only with tools edit or edit_run, and missing when it changed none."},
			}},
		{ID: "review", Kind: KindAgent, Kit: "pr_review", Reads: true,
			Description: "Reviews the run's pull request at its head commit with read-only tools.",
			Inputs: []Input{instructionsInput("the review"),
				{Name: "request_changes", Type: TypeBoolean, Default: true,
					Description: "Tells the model that a request_changes verdict blocks the merge; off, it is told the verdict is posted as a comment. Set it as review.post's request_changes is."}},
			Outputs: []Output{
				{Name: "result", Type: "review", Description: "The vetted review: verdict, summary, findings and the head commit it is about."},
				{Name: "verdict", Type: TypeString, Enum: []string{"comment", "request_changes"}, Description: "What the model concluded."},
				{Name: "findings", Type: TypeInteger, Description: "How many findings it has."},
			}},
		{ID: "review.post", Kind: KindAction, Writes: true,
			Description: "Posts a review on the run's pull request: one per head commit, never an approval.",
			Inputs: []Input{
				{Name: "review", Type: "review", Required: true, Description: "The review step's result."},
				{Name: "request_changes", Type: TypeBoolean, Default: true,
					Description: "Lets the review request changes when the model says so; off, it always comments."},
				{Name: "inline_min_severity", Type: TypeString, Default: "minor", Enum: []string{"critical", "major", "minor", "nit"},
					Description: "The least severe finding still placed on a line; less severe ones go to a collapsed section."},
				{Name: "max_inline_comments", Type: TypeInteger, Default: int64(15), Min: f64(0), Max: f64(25),
					Description: "The most findings placed on lines, the most severe kept."},
				{Name: "comment_template", Type: TypeString, Verbatim: true, Default: "", MaxLength: 2000,
					Description: "Layout of one finding with the review's own {{name}} placeholders; empty for the built-in one."},
				{Name: "summary_template", Type: TypeString, Verbatim: true, Default: "", MaxLength: 4000,
					Description: "Layout of the review body with the review's own {{name}} placeholders; empty for the built-in one."},
			},
			Outputs: []Output{
				{Name: "url", Type: TypeString, Description: "Link to the review."},
				{Name: "posted", Type: TypeBoolean, Description: "False when the head had a review already."},
			}},
		{ID: "triage", Kind: KindAgent, Kit: "issue_triage", Reads: true,
			Description: "Works out an issue's type, labels from the repository's own, likely duplicates and an assignee, and renders the triage comment.",
			Inputs: []Input{
				{Name: "label_allowlist", Type: "list<string>", Literal: true, Default: []any{}, MaxItems: maxListedLabels, MaxLength: maxLabelLen, Format: FormatLabel,
					Description: "Only these labels may be chosen; empty for every label. Not together with label_denylist."},
				{Name: "label_denylist", Type: "list<string>", Literal: true, Default: []any{}, MaxItems: maxListedLabels, MaxLength: maxLabelLen, Format: FormatLabel,
					Description: "Labels that are never chosen."},
				{Name: "max_labels", Type: TypeInteger, Default: int64(3), Min: f64(0), Max: f64(10), Description: "The most labels per issue."},
				{Name: "assign", Type: TypeBoolean, Default: true,
					Description: "Offers the top candidate as the assignee output when the issue has none."},
				{Name: "min_confidence", Type: TypeNumber, Default: 0.7, Min: f64(0), Max: f64(1),
					Description: "The confidence the triage needs before labels and the assignee become outputs."},
				{Name: "issue_type", Type: TypeBoolean, Default: true,
					Description: "Offers the forge's issue type that fits the triage type as the issue_type output."},
				{Name: "depth", Type: TypeString, Literal: true, Default: "fast", Enum: []string{"fast", "thorough"},
					Description: "fast lets the decision model triage alone when there is one; thorough always reads the code."},
				{Name: "label_instructions", Type: "map<string>", Literal: true, Verbatim: true, Default: map[string]any{}, MaxItems: maxListedLabels, MaxLength: 500, Format: FormatInstruction,
					Description: "The admins' rule for when a label applies, by label name."},
				{Name: "needs_info_label", Type: TypeString, Literal: true, Default: "", MaxLength: maxLabelLen, Format: FormatLabel,
					Description: "A label for bugs whose report lacks information; empty for none."},
				{Name: "comment", Type: TypeString, Default: "always", Enum: []string{"always", "when_needed", "never"},
					Description: "When the post_comment output is true."},
				{Name: "apply", Type: TypeBoolean, Default: false,
					Description: "Word the comment as if the labels, assignee and type are set; turn it on when the workflow sets them."},
			},
			Outputs: []Output{
				{Name: "result", Type: "triage", Description: "The vetted triage."},
				{Name: "type", Type: TypeString, Enum: []string{"bug", "feature", "question", "docs", "chore", "other"}, Description: "The issue's type."},
				{Name: "confidence", Type: TypeNumber, Description: "How sure the triage is, 0 to 1."},
				{Name: "labels", Type: "list<string>", Description: "Labels to set: repository labels only, at most max_labels, given the confidence. Empty unless apply is on."},
				{Name: "assignee", Type: TypeLogin, Description: "An assignable user, missing when none fits, assign is off, the issue has an assignee or apply is off."},
				{Name: "issue_type", Type: TypeString, Description: "The forge's issue type, missing when none fits, the issue has one, issue_type is off or apply is off."},
				{Name: "comment", Type: TypeString, Rendered: true, Description: "The rendered triage comment."},
				{Name: "post_comment", Type: TypeBoolean, Description: "Whether the comment option asks for the comment."},
				{Name: "comment_refused", Type: TypeString, Rendered: true, Description: "The comment for the case that the forge refuses the issue_type: it does not say the type was set."},
				{Name: "post_comment_refused", Type: TypeBoolean, Description: "post_comment for that case: a triage whose only change was the refused type has nothing else to show, so when_needed still posts the comment."},
			}},
		{ID: "enrich", Kind: KindAgent, Kit: "bug_enrichment", Reads: true,
			Description: "Restates a bug report, lists missing information, suspects files and commits and, with reproduction on, tries to reproduce it.",
			Inputs: []Input{
				{Name: "reproduced_label", Type: TypeString, Literal: true, Default: "reproduced", MaxLength: maxLabelLen, Format: FormatLabel,
					Description: "The verdict_label after a reproduced verdict; empty for none."},
				{Name: "cannot_reproduce_label", Type: TypeString, Literal: true, Default: "cannot-reproduce", MaxLength: maxLabelLen, Format: FormatLabel,
					Description: "The verdict_label after a not reproduced verdict; empty for none."},
			},
			Outputs: []Output{
				{Name: "result", Type: "enrichment", Description: "The vetted enrichment."},
				{Name: "comment", Type: TypeString, Rendered: true, Description: "The rendered enrichment comment."},
				{Name: "verdict", Type: TypeString, Enum: []string{"reproduced", "not_reproduced", "inconclusive", "none"},
					Description: "The reproduction verdict, none when nothing ran."},
				{Name: "verdict_label", Type: TypeString, Description: "The label the verdict earns, missing when none."},
				{Name: "severity", Type: TypeString, Enum: []string{"low", "medium", "high", "critical", "unknown"}, Description: "The estimated severity."},
			}},
		{ID: "fix.plan", Kind: KindAgent, Kit: "fix_issue", Reads: true, Outcomes: []string{"planned", "cannot_plan"},
			Description: "Writes a short plan for fixing the run's issue, or says why it cannot.",
			Inputs: []Input{
				instructionsInput("the plan"),
				{Name: "note", Type: TypeString, MaxLength: 8000, Fenced: true,
					Description: "What the person who asked wrote after the command; templated values are untrusted data, fenced in the prompt."},
				{Name: "change_request", Type: TypeString, MaxLength: 8000, Fenced: true,
					Description: "A change asked of the previous plan; templated values are untrusted data, fenced in the prompt."},
				{Name: "previous_plan", Type: "fix_plan", Description: "The plan to revise. Untrusted data: a model wrote it from the issue, so the prompt fences it."},
				{Name: "note_author", Type: TypeLogin, Description: "Who wrote the note."},
				{Name: "change_request_author", Type: TypeLogin, Description: "Who asked for the change."},
				afterPlanInput("What follows the plan: with ask or build the prompt says the plan is the brief of the job that builds it, with stop that it is for people to read."),
				protectedPathsInput(),
				maxChangedFilesInput(),
			},
			Outputs: []Output{
				{Name: "plan", Type: "fix_plan", Description: "The plan."},
				{Name: "summary", Type: TypeString, Description: "The plan's summary."},
				{Name: "reason", Type: TypeString, Description: "Why there is no plan, for outcome cannot_plan."},
			}},
		{ID: "fix.post_plan", Kind: KindAction, Writes: true,
			Description: "Upserts the plan comment, the one comment the assistant keeps on the issue; for outcome cannot_plan it says why.",
			Inputs: []Input{
				{Name: "plan", Type: "fix_plan", Required: true, Description: "The plan step's plan."},
				afterPlanInput("What follows the plan, which its last line says: stop, it is only a suggestion; ask, how to approve it; build, that the assistant builds it now."),
			},
			Outputs: []Output{
				{Name: "comment", Type: "comment", Description: "The plan comment."},
				{Name: "url", Type: TypeString, Description: "Link to it."},
			}},
		{ID: "fix.implement", Kind: KindAgent, Kit: "fix_issue", Reads: true, Outcomes: []string{"done", "blocked"},
			Description: "Changes the code on the default branch head as the plan says, with the edit tools.",
			Inputs: []Input{
				{Name: "plan", Type: "fix_plan", Required: true, Description: "The approved plan. Untrusted data: a model wrote it from the issue, so the prompt fences it."},
				instructionsInput("the code"),
				protectedPathsInput(),
				maxChangedFilesInput(),
			},
			Outputs: []Output{
				{Name: "changes", Type: "changes", Description: "The changed files."},
				{Name: "title", Type: TypeString, Rendered: true, Description: "A pull request title."},
				{Name: "body", Type: TypeString, Rendered: true, Description: "A pull request description, with what was tested as the runner reported it."},
				{Name: "reason", Type: TypeString, Description: "Why the plan could not be implemented, for outcome blocked."},
			}},
		{ID: "forge.open_pull", Kind: KindAction, Writes: true,
			Description: "Commits changes to a new branch of the assistant's own and opens a pull request against the default branch. Never merges, never forces, never writes a branch it did not create.",
			Inputs: []Input{
				{Name: "repository", Type: TypeRepository, Literal: true,
					Description: "Where to open it; the run's repository when left out. Changes are only ever committed to the repository their agent step checked out, so name the same one."},
				{Name: "changes", Type: "changes", Required: true, Description: "An editing agent's changes."},
				{Name: "title", Type: TypeString, Required: true, MaxLength: 256, Description: "The pull request's title."},
				{Name: "body", Type: TypeString, Default: "", MaxLength: maxCommentLength, Description: "Its description."},
				{Name: "issue", Type: OnIssue, Description: "The issue it fixes: the branch is named after it and the description links it. Only an issue of the repository it opens the pull request in; otherwise the branch is named after the run."},
				{Name: "branch_prefix", Type: TypeString, Literal: true, Default: "oakassistant/", MaxLength: maxBranchPrefix, Format: FormatBranchPrefix,
					Description: "Comes before issue-<number> in the branch name."},
				{Name: "draft", Type: TypeBoolean, Default: true, Description: "Opens it as a draft."},
				{Name: "pr_labels", Type: "list<string>", Default: []any{}, MaxItems: maxPRLabels, MaxLength: maxLabelLen, Format: FormatLabel,
					Description: "Labels to set where the repository has them."},
				protectedPathsInput(),
				maxChangedFilesInput(),
				{Name: "request_review", Type: TypeBoolean, Default: true, Description: "Asks reviewer to review it."},
				{Name: "reviewer", Type: TypeLogin, Description: "Who to ask, for example whoever approved the plan."},
			},
			Outputs: []Output{
				{Name: "pull", Type: OnPull, Description: "The pull request."},
				{Name: "url", Type: TypeString, Description: "Link to it."},
				{Name: "number", Type: TypeInteger, Description: "Its number."},
				{Name: "branch", Type: TypeBranch, Description: "The branch it claimed."},
			}},
		{ID: "fix.feedback", Kind: KindAgent, Kit: "fix_issue", Reads: true,
			Description: "Answers the unanswered review feedback on the assistant's pull request, changing code on its branch where asked.",
			Inputs: []Input{
				{Name: "pull", Type: OnPull, Required: true, Description: "The pull request. Untrusted data in the prompt, like the feedback it fetches."},
				{Name: "plan", Type: "fix_plan", Description: "The plan it was built from. Untrusted data: a model wrote it from the issue, so the prompt fences it."},
				{Name: "request", Type: "event", Description: "What started the round: a pull.feedback event (the items it counted) or a command that asked for a change, answered with the rest. Untrusted data: its text is fenced in the prompt."},
				{Name: "answered", Type: "list<string>", MaxItems: 1000, MaxLength: 40, Description: "Feedback items answered already: fix.push_and_reply's answered."},
				instructionsInput("the code"),
				protectedPathsInput(),
				maxChangedFilesInput(),
			},
			Outputs: []Output{
				{Name: "changes", Type: "changes", Description: "The changed files, missing when nothing changed."},
				{Name: "replies", Type: "fix_replies", Description: "One answer per feedback item."},
			}},
		{ID: "fix.push_and_reply", Kind: KindAction, Writes: true, Outcomes: []string{"pushed", "nothing", "moved"},
			Description: "Commits changes to the pull request's branch and answers each feedback item; a branch that moved meanwhile is left alone (outcome moved).",
			Inputs: []Input{
				{Name: "pull", Type: OnPull, Required: true, Description: "The pull request."},
				{Name: "branch", Type: TypeBranch, Required: true, Description: "The branch forge.open_pull claimed."},
				{Name: "changes", Type: "changes", Description: "The feedback step's changes."},
				{Name: "replies", Type: "fix_replies", Required: true, Description: "The feedback step's replies."},
				protectedPathsInput(),
				maxChangedFilesInput(),
			},
			Outputs: []Output{
				{Name: "commit", Type: TypeString, Description: "The new commit, missing when nothing was committed."},
				{Name: "answered", Type: "list<string>", Description: "Every feedback item this step answered in the run so far."},
				{Name: "rounds", Type: TypeInteger, Description: "The rounds this step published in the run so far (outcome pushed or nothing)."},
			}},
		{ID: "fix.hand_over", Kind: KindAction, Writes: true,
			Description: "Once rounds reached max_rounds, says once on the pull request that people take over from here and notes it on the plan; below it writes nothing.",
			Inputs: []Input{
				{Name: "pull", Type: OnPull, Required: true, Description: "The pull request."},
				{Name: "branch", Type: TypeBranch, Required: true, Description: "Its branch, named in the comment."},
				{Name: "rounds", Type: TypeInteger, Min: f64(0), Max: f64(100), Default: int64(0), Description: "The rounds of feedback published: fix.push_and_reply's rounds."},
				{Name: "max_rounds", Type: TypeInteger, Literal: true, Min: f64(0), Max: f64(20), Default: int64(5), Description: "The rounds the assistant answers before it hands over."},
			},
			Outputs: []Output{{Name: "handed", Type: TypeBoolean, Description: "Whether the pull request is handed over now."}}},
		{ID: "fix.post_status", Kind: KindAction, Writes: true,
			Description: "Replaces the last line of the plan comment with where the run stands.",
			Inputs: []Input{
				{Name: "status", Type: TypeString, Literal: true, Required: true,
					Enum:        []string{"approved", "opened", "merged", "closed", "stopped", "expired", "no_plan", "no_pull"},
					Description: "Which status line to write."},
				{Name: "by", Type: TypeLogin, Description: "Who approved or stopped."},
				{Name: "pull", Type: OnPull, Description: "The run's pull request, when it has one."},
				{Name: "reason", Type: TypeString, MaxLength: 1000, Description: "A plain sentence saying why, for no_plan and no_pull."},
				{Name: "days", Type: TypeInteger, Literal: true, Min: f64(1), Max: f64(90), Default: int64(14), Description: "How long the plan waited, for expired."},
				{Name: "posted", Type: TypeString, Description: "The state of the step that posts the plan comment (steps.<id>.state). Once it ran, a status only edits that comment and never posts it again, so a comment somebody deleted stays deleted."},
			},
			Outputs: []Output{}},
		{ID: "forge.comment", Kind: KindAction, Writes: true,
			Description: "Posts a comment. Mentions in it never notify anyone.",
			Inputs: []Input{
				onInput(),
				{Name: "body", Type: TypeString, Required: true, MaxLength: maxCommentLength, Description: "The text."},
				{Name: "marker", Type: TypeString, Literal: true, MaxLength: 64,
					Description: "Keeps one comment per marker on the item and edits it in place on later runs."},
			},
			Outputs: []Output{
				{Name: "comment", Type: "comment", Description: "The comment."},
				{Name: "url", Type: TypeString, Description: "Link to it."},
			}},
		{ID: "forge.add_labels", Kind: KindAction, Writes: true,
			Description: "Adds labels the repository has; unknown ones are dropped and named in the preview. Never removes a label.",
			Inputs: []Input{
				onInput(),
				{Name: "labels", Type: "list<string>", Required: true, MaxItems: maxPRLabels, MaxLength: maxLabelLen, Format: FormatLabel, Description: "The labels."},
			},
			Outputs: []Output{{Name: "added", Type: "list<string>", Description: "The labels it added."}}},
		{ID: "forge.assign", Kind: KindAction, Writes: true,
			Description: "Assigns assignable users; anyone else is dropped and named in the preview. Never unassigns.",
			Inputs: []Input{
				onInput(),
				{Name: "assignees", Type: "list<login>", Required: true, MaxItems: 10, Description: "Who to assign."},
				{Name: "only_if_unassigned", Type: TypeBoolean, Default: true, Description: "Leaves an item that has an assignee alone."},
			},
			Outputs: []Output{{Name: "assigned", Type: "list<login>", Description: "Who it assigned."}}},
		{ID: "forge.unassign_assistant", Kind: KindAction, Writes: true,
			Description: "Takes the assistant's own account and handle off the assignees, nobody else.",
			Inputs:      []Input{onInput()}, Outputs: []Output{}},
		{ID: "forge.set_issue_type", Kind: KindAction, Writes: true,
			Description: "Gives an issue one of the forge's issue types.",
			Inputs: []Input{
				onInput(),
				{Name: "issue_type", Type: TypeString, Required: true, MaxLength: maxLabelLen, Description: "The type's name."},
				{Name: "only_if_unset", Type: TypeBoolean, Default: true, Description: "Leaves an issue that has a type alone."},
			},
			Outputs: []Output{
				{Name: "refused", Type: TypeBoolean, Description: "True when the forge did not accept the type (the App lacks the permission, or the repository has no such type for it); false when it was set, kept, or not tried. Missing when the step was skipped. A triage comment that says whether the type was set takes this to pick its variant."},
			}},
		{ID: "start_workflow", Kind: KindAction,
			Description: "Starts another workflow on the same item, if it has the workflow.started trigger, under that workflow's own dedupe key. A run started this way cannot start another.",
			Inputs: []Input{
				{Name: "workflow", Type: TypeString, Literal: true, Required: true, MaxLength: maxNameLength, Description: "The workflow's name."},
			},
			Outputs: []Output{}},
	}
}
