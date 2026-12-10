package featurekit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// IssueTriageID is the issue triage feature.
const IssueTriageID = "issue_triage"

// Issue types of a triage result.
const (
	TypeBug      = "bug"
	TypeFeature  = "feature"
	TypeQuestion = "question"
	TypeDocs     = "docs"
	TypeChore    = "chore"
	TypeOther    = "other"
)

// Reasons for an assignee candidate.
const (
	ReasonCodeowner    = "codeowner"
	ReasonRecentAuthor = "recent_author"
	ReasonAreaExpert   = "area_expert"
	ReasonOther        = "other"
)

// Triage result caps. The schema enforces them; the publisher checks the
// ones it renders again.
const (
	MaxTriageSummary   = 2000
	MaxTriageLabels    = 10
	MaxDuplicates      = 5
	MaxAreaPaths       = 10
	MaxCandidates      = 5
	MaxMissingInfo     = 10
	MaxReasonLen       = 300
	MaxLoginLen        = 100
	MaxLabelLen        = 100
	MaxMissingInfoItem = 300
)

// TriageResult is the issue_triage result.
type TriageResult struct {
	Type       string  `json:"type"`
	Confidence float64 `json:"confidence"`
	Summary    string  `json:"summary"`
	// Labels are names from the repository's label list.
	Labels     []string          `json:"labels"`
	Duplicates []TriageDuplicate `json:"duplicates"`
	// SuspectedArea are repository paths (files or directories).
	SuspectedArea      []string            `json:"suspected_area"`
	AssigneeCandidates []AssigneeCandidate `json:"assignee_candidates"`
	MissingInformation []string            `json:"missing_information"`
	// Decisions is set by the runner when a decision model answered.
	Decisions *Decisions `json:"decisions,omitempty"`
}

// TriageDuplicate is an open issue that may report the same thing.
type TriageDuplicate struct {
	Number int    `json:"number"`
	Reason string `json:"reason"`
}

// AssigneeCandidate is a person who could take the issue.
type AssigneeCandidate struct {
	Login  string `json:"login"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

var issueTriageSchema = json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["type", "confidence", "summary", "labels", "duplicates", "suspected_area", "assignee_candidates", "missing_information"],
  "properties": {
    "type": {"type": "string", "enum": ["bug", "feature", "question", "docs", "chore", "other"]},
    "confidence": {"type": "number", "minimum": 0, "maximum": 1,
      "description": "How sure you are about type and labels, from 0 to 1."},
    "summary": {"type": "string", "minLength": 1, "maxLength": %d,
      "description": "Two or three sentences for the maintainers: what the issue is about and where in the code it lives."},
    "labels": {"type": "array", "maxItems": %d, "items": {"type": "string", "minLength": 1, "maxLength": %d},
      "description": "Names from the repository's label list only."},
    "duplicates": {"type": "array", "maxItems": %d, "items": {
      "type": "object", "additionalProperties": false, "required": ["number", "reason"],
      "properties": {
        "number": {"type": "integer", "minimum": 1, "maximum": 100000000},
        "reason": {"type": "string", "minLength": 1, "maxLength": %d}
      }}},
    "suspected_area": {"type": "array", "maxItems": %d, "items": {"type": "string", "minLength": 1, "maxLength": %d},
      "description": "Repository paths (files or directories) the issue is most likely about."},
    "assignee_candidates": {"type": "array", "maxItems": %d, "items": {
      "type": "object", "additionalProperties": false, "required": ["login", "reason"],
      "properties": {
        "login": {"type": "string", "minLength": 1, "maxLength": %d, "description": "A login from the assignable users list."},
        "reason": {"type": "string", "enum": ["codeowner", "recent_author", "area_expert", "other"]},
        "detail": {"type": "string", "maxLength": %d}
      }}},
    "missing_information": {"type": "array", "maxItems": %d, "items": {"type": "string", "minLength": 1, "maxLength": %d},
      "description": "What the reporter should add (versions, logs, steps); empty when the report is complete."},
    "decisions": %s
  }
}`, MaxTriageSummary, MaxTriageLabels, MaxLabelLen, MaxDuplicates, MaxReasonLen, MaxAreaPaths, MaxPathLen,
	MaxCandidates, MaxLoginLen, MaxReasonLen, MaxMissingInfo, MaxMissingInfoItem, decisionsSchema))

// IssueTriageSchema returns the result schema of issue_triage.
func IssueTriageSchema() json.RawMessage { return append(json.RawMessage(nil), issueTriageSchema...) }

// TriageInputs are the prompt inputs the server prepares for
// issue_triage. Every list is already filtered to what the publisher will
// accept, so the model never picks something that is dropped later.
type TriageInputs struct {
	Labels       []LabelInfo `json:"labels"`
	Assignable   []string    `json:"assignable"`
	Codeowners   string      `json:"codeowners,omitempty"`
	RecentIssues []IssueRef  `json:"recent_issues,omitempty"`
	MaxLabels    int         `json:"max_labels"`
	// Depth is DepthFast or DepthThorough; anything else runs Thorough.
	// Fast only takes effect when the job has a decision model.
	Depth string `json:"depth,omitempty"`
	// MinConfidence is the repository's threshold; decided labels,
	// duplicates and missing items need at least this probability.
	MinConfidence *float64 `json:"min_confidence,omitempty"`
}

// LabelInfo is a repository label.
type LabelInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// IssueRef is another open issue, for duplicate hints.
type IssueRef struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
}

type issueTriageKit struct{}

func (issueTriageKit) ID() string { return IssueTriageID }

// Triage reads little code: the labels, the issue and a few files.
func (issueTriageKit) DefaultMaxSteps() int { return 25 }

func (issueTriageKit) Schema() json.RawMessage { return IssueTriageSchema() }

func (issueTriageKit) Prompt(_ context.Context, spec jobapi.Spec, ws Workspace) (Prompt, error) {
	var in TriageInputs
	if err := decodeInputs(spec.Inputs, &in); err != nil {
		return Prompt{}, err
	}
	var sys strings.Builder
	sys.WriteString("You triage a newly reported issue for the maintainers of a software repository. You have read-only " +
		"tools over a checkout of the repository's default branch. Decide what kind of issue it is, which of the " +
		"repository's labels fit, whether an open issue already reports the same thing, which code it is about, who is " +
		"best placed to look at it, and what the reporter left out. Base every statement on the issue and on code you " +
		"read; when the evidence is thin, say so with a low confidence instead of guessing.\n\n")
	sys.WriteString(agent.UntrustedNotice)

	var u strings.Builder
	fmt.Fprintf(&u, "# Triage issue #%d in %s\n\n", spec.Subject.Number, spec.Repo.FullName)
	writeIssue(&u, spec)

	u.WriteString("\n## Labels you may choose from\n\n")
	if len(in.Labels) == 0 {
		u.WriteString("The repository has no labels you may set; return an empty labels list.\n")
	} else {
		var lb strings.Builder
		for _, l := range in.Labels {
			fmt.Fprintf(&lb, "- %s", oneLine(l.Name))
			if d := strings.TrimSpace(l.Description); d != "" {
				fmt.Fprintf(&lb, ": %s", oneLine(d))
			}
			lb.WriteString("\n")
		}
		u.WriteString(agent.Fence("repository labels", lb.String(), 8<<10))
		fmt.Fprintf(&u, "\nChoose at most %d labels, by exact name, only from this list.\n", max(in.MaxLabels, 0))
	}

	u.WriteString("\n## People who can be assigned\n\n")
	if len(in.Assignable) == 0 {
		u.WriteString("Nobody can be assigned; return an empty assignee_candidates list.\n")
	} else {
		u.WriteString(agent.Fence("assignable logins", strings.Join(in.Assignable, "\n"), 4<<10))
		u.WriteString("\nSuggest candidates only from this list, best first.\n")
	}
	if strings.TrimSpace(in.Codeowners) != "" {
		u.WriteString("\nThe repository's CODEOWNERS file (owners of paths; a candidate who owns a suspected path is a " +
			"codeowner):\n\n")
		u.WriteString(agent.Fence("CODEOWNERS", in.Codeowners, maxCodeownersBytes))
		u.WriteString("\n")
	}

	if len(in.RecentIssues) > 0 {
		var ib strings.Builder
		for _, is := range in.RecentIssues {
			fmt.Fprintf(&ib, "#%d %s\n", is.Number, oneLine(is.Title))
		}
		u.WriteString("\n## Other open issues\n\nThe newest open issues, for duplicates. Their titles were written by " +
			"third parties:\n\n")
		u.WriteString(agent.Fence("open issue titles", ib.String(), maxIssueTitlesBytes))
		u.WriteString("\nReport a duplicate only from this list and only when it describes the same problem, not just the " +
			"same area.\n")
	}

	fmt.Fprintf(&u, "\n## How to work\n\nThe checkout is %s. Find the code the issue is about with grep, list_dir and "+
		"read_file. For the files you suspect, run git_log with a path and git_blame on the relevant lines to see who "+
		"changed them recently; recent authors who are assignable make good candidates (reason recent_author), and so "+
		"do CODEOWNERS of those paths (reason codeowner). Put the paths you suspect into suspected_area.\n", checkout(spec))
	writeContext(&u, ws.Dir, spec.AgentNotes)

	u.WriteString("\n## Result\n\nCall finish once. The summary is shown to the maintainers in a comment; keep it short " +
		"and factual. missing_information lists what the reporter should add, as short requests; leave it empty when " +
		"the report is complete. Lists may be empty.")
	if spec.Mode == "apply" {
		u.WriteString(" With enough confidence the labels are set and the first candidate is assigned.")
	}
	u.WriteString("\n")
	return Prompt{System: sys.String(), User: u.String()}, nil
}
