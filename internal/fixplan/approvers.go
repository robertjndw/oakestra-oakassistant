package fixplan

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Approvers decides who may steer a run, with the permission lookups of
// one call cached: a busy pull request has many comments by few people.
type Approvers struct {
	fg    forge.Forge
	repo  forge.Repo
	list  []string
	self  string
	known map[string]bool
}

// NewApprovers returns the approvers of repo narrowed by list (empty for
// everyone with write access).
func NewApprovers(ctx context.Context, fg forge.Forge, repo forge.Repo, list []string) (*Approvers, error) {
	self, err := fg.Self(ctx)
	if err != nil {
		return nil, err
	}
	return &Approvers{fg: fg, repo: repo, list: list, self: self.Login, known: map[string]bool{}}, nil
}

// IsSelf reports whether login is the bot's own account.
func (a *Approvers) IsSelf(login string) bool { return strings.EqualFold(a.self, login) }

// OK reports whether login may approve, revise, stop and give feedback:
// write access, and a place on the approvers list when there is one. The
// bot itself never may, so its own comments cannot steer it.
func (a *Approvers) OK(ctx context.Context, login string) (bool, error) {
	key := strings.ToLower(login)
	if v, seen := a.known[key]; seen {
		return v, nil
	}
	allowed := login != "" && !a.IsSelf(login)
	if allowed && len(a.list) > 0 {
		allowed = false
		for _, l := range a.list {
			if strings.EqualFold(strings.TrimPrefix(l, "@"), login) {
				allowed = true
				break
			}
		}
	}
	if allowed {
		p, err := a.fg.UserPermission(ctx, a.repo, login)
		switch {
		case errors.Is(err, forge.ErrNotFound):
			allowed = false
		case err != nil:
			return false, err
		default:
			allowed = p >= forge.PermissionWrite
		}
	}
	a.known[key] = allowed
	return allowed, nil
}

// KindComment is the kind of a feedback item beside the forge's own: a
// "/oak fix <change>" comment in the pull request's conversation.
const KindComment = "comment"

// MaxFeedbackItems bounds the feedback one job answers; the rest waits
// for the next job.
const MaxFeedbackItems = featurekit.MaxFixReplies

// Item is one piece of feedback waiting for an answer.
type Item struct {
	// ID is the kind and the forge's id ("inline:123"): ids are only
	// unique within a kind.
	ID   string
	Kind string
	FB   forge.Feedback
}

// ItemID is the id of a feedback item.
func ItemID(kind string, id int64) string { return kind + ":" + strconv.FormatInt(id, 10) }

// CommandItem is a "/oak fix <change>" comment on the pull request as a
// feedback item, answered like a review text: a conversation comment has
// no thread to reply in.
func CommandItem(c forge.Comment, note string) Item {
	return Item{ID: ItemID(KindComment, c.ID), Kind: KindComment,
		FB: forge.Feedback{ID: c.ID, Kind: forge.FeedbackReview, Author: c.Author.Login, Body: note, CreatedAt: c.CreatedAt}}
}

// Pending lists the feedback on pull request pull that waits for an
// answer, oldest first: review texts and inline comments by approvers
// that are not answered yet (answered) and that keep reports a round may
// take, then extra (a command item). The bot's own replies never count,
// and an approving review is not a request. The list is capped at
// MaxFeedbackItems.
func Pending(ctx context.Context, fg forge.Forge, repo forge.Repo, pull int, who *Approvers, answered, keep func(id string) bool, extra ...Item) ([]Item, error) {
	var out []Item
	if fg.Capabilities().ReviewReplies {
		fbs, err := fg.ListPullFeedback(ctx, repo, pull)
		if err != nil {
			return nil, err
		}
		for _, fb := range fbs {
			id := ItemID(string(fb.Kind), fb.ID)
			if who.IsSelf(fb.Author) || answered(id) || strings.TrimSpace(fb.Body) == "" ||
				(fb.Kind == forge.FeedbackReview && fb.State == forge.ReviewApproved) || (keep != nil && !keep(id)) {
				continue
			}
			ok, err := who.OK(ctx, fb.Author)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, Item{ID: id, Kind: string(fb.Kind), FB: fb})
			}
		}
	}
	for _, it := range extra {
		if !answered(it.ID) {
			out = append(out, it)
		}
	}
	if len(out) > MaxFeedbackItems {
		out = out[:MaxFeedbackItems]
	}
	return out, nil
}

// FeedbackInputs are the prompt's feedback items.
func FeedbackInputs(items []Item) []featurekit.FixFeedback {
	out := make([]featurekit.FixFeedback, 0, len(items))
	for _, it := range items {
		out = append(out, featurekit.FixFeedback{ID: it.ID, Kind: it.Kind, Author: it.FB.Author,
			Path: it.FB.Path, Line: it.FB.Line, DiffHunk: it.FB.DiffHunk, Body: it.FB.Body})
	}
	return out
}
