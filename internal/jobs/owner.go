package jobs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Owner is the part of the server that queued a job and knows what it is
// for. The Manager runs the job's container, keeps its state and guards
// its tokens, limits and proxies; everything that depends on why the job
// exists comes from its owner. Each row names its owner (jobs.owner), so
// after a restart every job goes back to the owner that queued it, and
// several owners can have jobs at the same time.
//
// An owner learns how a job ended from the row, which survives a crash:
// JobEnded is only a hint to look now. An owner that must not miss an end
// reads its jobs again (Get) when it starts.
type Owner interface {
	// Prepare is the job's part of the runner spec, asked for when the
	// runner fetches it; it may call the forge. A *SkipError cancels the
	// job with its reason. Any other error makes the runner exit and the
	// job retry.
	Prepare(ctx context.Context, j Job) (Prepared, error)
	// ResultSchema is the JSON Schema the job's result must match. The
	// Manager checks the result against it when the runner posts it; an
	// error means the job cannot have a result.
	ResultSchema(j Job) (json.RawMessage, error)
	// JobEnded says that a move of job id into the terminal state to was
	// committed: done, failed or cancelled, but never a failure that goes
	// back to queued for another attempt. It runs on the caller's
	// goroutine (the tick, a job API or admin request), after the
	// transaction, and must return quickly: slow work belongs on a
	// goroutine of the owner's. Nothing calls it again after a crash.
	JobEnded(ctx context.Context, id string, to State)
}

// ChangeKeeper is the optional part of an Owner that reads a job's change
// set after the job ended. Its jobs keep their set past the terminal state
// until ReleaseChanges; the sets of every other owner's jobs are deleted
// with the move into a terminal state. Either way a new attempt never
// starts with the last one's files.
type ChangeKeeper interface {
	KeepsChanges() bool
}

// Wording is the optional part of an Owner that names a job's work in the
// sentence of a job that ran out of steps: "The <what> was not finished
// after 80 steps. Raise the steps for <setting> under Settings". Without
// it the sentence says "job" and the feature id.
type Wording interface {
	StepsWording(j Job) (what, setting string)
}

// CheckoutRef says which commit of the checked-out repository a job's
// runner gets. grantToolSet decides on the run tool by it, so an owner
// names what the commit is, not what the job is about.
type CheckoutRef string

// Checkout refs.
const (
	// CheckoutUnknown gets no run tool.
	CheckoutUnknown CheckoutRef = ""
	// CheckoutDefaultHead is the head of the repository's default branch.
	CheckoutDefaultHead CheckoutRef = "default_head"
	// CheckoutOwnHead is the head of another branch of the repository
	// itself: a pull request from the repository, the bot's own branch.
	CheckoutOwnHead CheckoutRef = "own_head"
	// CheckoutForkHead is a head from another repository, such as a fork's
	// pull request. Its code never runs.
	CheckoutForkHead CheckoutRef = "fork_head"
)

// Prepared is what an owner contributes to a job's runner spec. The
// Manager adds the clone URL and token, the default branch where Refs
// leaves it out, the model, the limits, the schema and the reproduction
// commands.
type Prepared struct {
	// Mode is handed to the runner as the spec's mode.
	Mode     string
	Subject  jobapi.Subject
	Comments []jobapi.Comment
	// Refs: HeadSHA, HeadRef, BaseSHA, BaseRef, DefaultRef, DefaultSHA.
	Refs   jobapi.Repo
	Inputs json.RawMessage
	// ToolSet is the tool set asked for; grantToolSet decides what the job
	// gets.
	ToolSet string
	// MaxChangedFiles caps the files an editing job may upload; 0 takes the
	// runner's default.
	MaxChangedFiles int
	// Repository is the id of the repository the runner checks out, "" for
	// the job's own. Its reproduction switch and commands decide on the
	// run tool, and the clone token is minted for it.
	Repository string
	// Checkout is what Refs.HeadSHA is within that repository.
	Checkout CheckoutRef
	// Workspace is jobapi.WorkspaceNone for a job that checks nothing out:
	// no clone token is minted, Repository and Refs are ignored and the
	// agent gets no tool but finish.
	Workspace string
	// Needs are runner capabilities (jobapi.Capability*) the job cannot run
	// without, such as a prompt its author changed. A runner that does not
	// announce one fails the job with a sentence instead of running it the
	// old way.
	Needs []string
}

// SkipError from Prepare ends the job as cancelled with a plain-language
// reason.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return e.Reason }

// AddOwner registers o under name, the value Enqueue's Owner and the row
// carry. Call it before Run and before the job API serves.
func (m *Manager) AddOwner(name string, o Owner) {
	m.owners[name] = o
}

func (m *Manager) owner(name string) (Owner, bool) {
	o, ok := m.owners[name]
	return o, ok
}

// keepsChanges reports whether the jobs of owner keep their change set
// past their end.
func (m *Manager) keepsChanges(owner string) bool {
	k, ok := m.owners[owner].(ChangeKeeper)
	return ok && k.KeepsChanges()
}

// ownerMissing is the error of a job whose owner this server does not
// have, as after a downgrade.
func ownerMissing(j Job) string {
	return fmt.Sprintf("The job's owner %q is not available on this server.", j.Owner)
}

// stepsWording names a job's work for the steps sentence.
func (m *Manager) stepsWording(j Job) (what, setting string) {
	if w, ok := m.owners[j.Owner].(Wording); ok {
		return w.StepsWording(j)
	}
	return "job", j.Feature
}
