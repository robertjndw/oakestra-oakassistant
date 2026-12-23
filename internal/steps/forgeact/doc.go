// Package forgeact holds the generic action step types that write to a
// repository, an issue or a pull request: forge.comment, forge.add_labels,
// forge.assign, forge.set_issue_type, forge.open_issue, forge.open_pull and
// forge.unassign_assistant, plus forge.list_items, forge.get_item and
// forge.changed_files, which only read. Each is safe on its own, whatever
// feeds it:
//
//   - A label or issue type is checked against the repository's list at
//     write time (never created), an assignee against its assignable users
//     (never the assistant's own account: assigning it starts the fix workflow).
//     What is dropped is named in the preview, a label in the note too.
//   - Labels and assignees are only added, never removed; an assignee or an
//     issue type is only set on an item that has none unless the step says
//     otherwise.
//   - A comment goes through safetext.SafeText (no notifying mention, no
//     marker) unless the engine says where the text came from
//     (steps.Env.Provenance): the definition author's own words, or the
//     exact output of a step type that renders vetted text (the enrich
//     comment). That is decided from the definition and the catalog
//     (workflow.Output.Rendered), never from what the text says. The comment
//     is one per marker (input marker, prefixed "oakassistant:" so an
//     enrichment workflow keeps editing the comment earlier versions wrote) and is edited in
//     place; without a marker it is the run's own comment for the step, so a
//     retry edits instead of posting twice.
//   - Each step saves a claim before its write (steps.Claim), so a crash
//     between the claim and the write is retried without a second write,
//     and a cancelled run (ErrStopped) writes nothing. In a dry run nothing
//     is written, and the preview shows what would be.
//   - The on input may name only an item of the run's repository.
//   - forge.open_pull commits an editing agent's change set as fix
//     does, whatever step made it: the files are checked again
//     (fixplan.CheckChanges: safe paths, protected prefixes, .github/ when
//     the input is left out, the file limit, regular files only), the
//     parent is the change set's base (which the engine checked against
//     the commit the job was pinned to), and the branch is the first free
//     name of <prefix>issue-<n> and -2 to -9, saved in the claim before the
//     first commit, as is the commit's id before the branch moves to it.
//     Only a head that is that commit makes a branch the run's own: a
//     branch that appears under the name before the commit is a conflict,
//     never overwritten and never adopted by a retry; the default branch is
//     never written, nothing is forced. The pull request is a
//     draft unless the input says otherwise and its labels come from the
//     repository's list. The claim records commit, pull request, labels
//     and reviewer, so a retry continues where the last try stopped.
//   - forge.open_pull opens its pull request in its target repository (its
//     repository input, else the run's), which may be on another
//     account. Before anything else it refuses a change set unless
//     steps.Changes.Repository, the repository the job checked out by the
//     job's own record, is that target; an unknown one is refused too. The
//     branch is named after the issue input only when that issue belongs to
//     the target, else <prefix>run-<id>, claimed the same way. Labels,
//     reviewer, default branch, preview and watch all belong to the target.
//   - forge.unassign_assistant only takes the assistant's own account and
//     its handle off an issue.
//   - forge.open_issue opens an issue in its target repository (its
//     repository input, else the run's), so it works in runs without an
//     item too. Text that is not the author's own or a rendered output
//     goes through safetext.SafeText, and no text keeps an HTML comment of
//     its own; the title is one line of at most MaxIssueTitle, the body
//     capped for the code host. The issue carries a marker derived from the
//     run, the step's place and its iteration (steps.CreatedMarker), saved
//     in the claim before the issue is opened: a retry after a crash finds
//     that issue instead of opening another. The marker also names the
//     run, so the engine never lets an issue the assistant opened in a run
//     start that run's workflow again (no loop through issue.opened);
//     commands are only read from comments, never from an issue's text.
//     With the key input the issue carries a second marker, a hash of the
//     workflow, the target repository and the key. If the assistant already
//     has an open issue with that marker, the step returns it with existing
//     true and writes nothing. The hash keeps a key from outside data from
//     matching another workflow's issue. The look-up is best effort: two
//     runs at the same moment can both open one, and a truncated listing
//     can miss an old one.
//   - forge.list_items reads the open issues or pull requests of its target
//     repository (its repository input, else the run's), or with state
//     closed or merged those that ended in the last since_days days by
//     ClosedAt and MergedAt. It uses the forge's listings and writes nothing,
//     so it runs as it is in a dry run and saves no claim. Its filters (labels, without_labels, idle_days,
//     unassigned, skip_drafts for pulls; CheckInputs refuses skip_drafts and
//     state merged for issues) apply after the listing, and its items output
//     is text: one line per item, titles and excerpts through
//     safetext.Line (excerpts without HTML comments), logins and labels as
//     code spans, at most limit
//     (MaxListLimit) items and MaxListText bytes, with truncated set when
//     the forge's page cap, the limit or the size cap left items out. The
//     output is not marked Rendered, so forge.comment defuses it again and
//     an agent's prompt fences it like any templated value; it declares
//     Reads, so the engine counts its repository as read when it judges
//     private content flowing to a public place or an integration.
//   - forge.get_item reads the item (its on input, else the run's) as it is
//     now, in the catalog type item. The run's own item is never refreshed,
//     so a workflow needs this step to see what changed during a delay or a
//     wait. A deleted item skips the step.
//   - forge.changed_files matches a pull request's changed files, under
//     their old and new names, against literal path patterns
//     (forge.PathPattern). When the code host did not list every file,
//     truncated is true and matched false means unknown. Its files output
//     is paths as code spans, capped like a list and not Rendered. Both
//     steps save no claim, run as they are in a dry run and declare Reads.
//
// CommentBlock, AddLabelsBlock, AssignBlock, UnassignBlock,
// SetIssueTypeBlock, OpenIssueBlock, OpenPullBlock, ListItemsBlock,
// GetItemBlock and ChangedFilesBlock return the ten step types as
// steps.Block values: each catalog entry (inputs, outputs, title, category,
// icon, what a run needs) beside its implementation; internal/blocks lists
// them.
//
// The package imports steps, workflow, forge, safetext, issuekit and fixplan,
// and no engine or adapter.
package forgeact
