package agent

import "github.com/robertjndw/oakestra-oakassistant/internal/workflow"

// presets are the starting points the designer offers for the agent step:
// each is a complete prompt with the context and output it needs, written
// for the maintainers of the repository and meant to be edited. None names
// another step or a trigger (the author adds those), so each one is valid
// wherever the agent step is, on an issue or a pull request; the ones that
// read a diff need a pull request.
func presets() []workflow.StepPreset {
	return []workflow.StepPreset{
		{ID: "classify", Title: "Classify", Icon: "tags",
			Description: "Chooses one category for the item and says why.",
			With: map[string]any{
				"context": []any{workflow.ContextItem},
				"prompt": "Read the item and choose the one category that fits it best.\n\n" +
					"Categories (replace these with your own, one per line, each with a few words on when it applies):\n" +
					"- bug: something that should work does not\n" +
					"- feature: a request for new behaviour\n" +
					"- question: someone asks how to do something\n" +
					"- other: none of the above\n\n" +
					"Answer with the category's name exactly as written above and a one-sentence reason. If two fit, take the one the author cares about most.",
				"output": map[string]any{"category": "string", "reason": "string"},
			}},
		{ID: "summarize", Title: "Summarize", Icon: "list-checks",
			Description: "Writes a short summary of the item and its discussion.",
			With: map[string]any{
				"context": []any{workflow.ContextItem, workflow.ContextComments},
				"prompt": "Summarize this item and its discussion for a maintainer who has not read it.\n\n" +
					"Start with what it is about in one or two sentences. Then list what has been decided or agreed, what is still open, and who is waiting on whom. Keep it under 150 words and stay with what is written there; do not add opinions or guesses.",
				"output": map[string]any{"summary": "string"},
			}},
		{ID: "extract", Title: "Extract fields", Icon: "filter",
			Description: "Pulls specific facts out of the item's text into fields.",
			With: map[string]any{
				"context": []any{workflow.ContextItem, workflow.ContextComments},
				"prompt": "Read the item and extract the facts listed here (replace them with the ones you need, and change the output fields to match):\n\n" +
					"- version: the version of the software the author uses, empty if none is named\n" +
					"- platform: the operating system or environment, empty if none is named\n" +
					"- has_steps: true when the author gives steps to reproduce the problem, otherwise false\n\n" +
					"Use only what the text says. Leave a field empty rather than guessing.",
				"output": map[string]any{"version": "string", "platform": "string", "has_steps": "boolean"},
			}},
		{ID: "answer", Title: "Answer from the code", Icon: "code",
			Description: "Answers the question in the item by reading the repository.",
			With: map[string]any{
				"context": []any{workflow.ContextItem, workflow.ContextComments},
				"prompt": "The item asks a question about this project. Find the answer in the code and documentation of the repository.\n\n" +
					"Answer directly and briefly, then name the files and functions the answer is based on. If the repository does not settle it, say what is missing instead of guessing, and do not promise changes.",
				"output": map[string]any{"answer": "string"},
			}},
		{ID: "draft_reply", Title: "Draft a reply", Icon: "message-square-reply",
			Description: "Writes a polite comment for a maintainer to post to the item.",
			With: map[string]any{
				"context": []any{workflow.ContextItem, workflow.ContextComments},
				"prompt": "Write a reply to the latest message on this item, in the voice of a friendly maintainer.\n\n" +
					"Thank the author for specific things they did, answer what they asked, and ask for at most two missing details if the item cannot be handled without them. Do not make promises about timelines or fixes, and do not repeat what the thread already says. Keep it short and plain, without headings.",
				"output": map[string]any{"reply": "string"},
			}},
		{ID: "review_changes", Title: "Review changes", Icon: "scan-search",
			Description: "Reads a pull request's changes with your instructions and lists problems. Pull requests only.",
			With: map[string]any{
				"context": []any{workflow.ContextItem, workflow.ContextDiff},
				"prompt": "Review the changes of this pull request.\n\n" +
					"Look for what a maintainer would block on: bugs, missing error handling, security problems, changes that break existing behaviour, and missing tests for new behaviour. Ignore style that a formatter or linter covers (add your own review rules here). Read the surrounding code in the repository before you call something a problem.\n\n" +
					"Give a short summary of what the pull request does and one entry per problem, each naming the file and what is wrong. Leave the problems empty when you find none.",
				"output": map[string]any{"summary": "string", "problems": "list<string>"},
			}},
		{ID: "change_files", Title: "Change files", Icon: "pencil",
			Description: "Edits files in the repository to do what the item asks; a later step can open a pull request from the changes.",
			With: map[string]any{
				"tools":   workflow.AgentToolsEdit,
				"context": []any{workflow.ContextItem, workflow.ContextComments},
				"prompt": "Make the change this item asks for by editing files in the repository.\n\n" +
					"Keep the change as small as it can be, follow the conventions of the code around it, and change nothing unrelated. Do not edit generated files or lock files. When you are done, give a pull request title and a summary of what you changed and why. If the item is unclear or the change is not possible, change nothing and say why in the summary.",
				"output": map[string]any{"title": "string", "summary": "string"},
			}},
	}
}
