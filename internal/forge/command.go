package forge

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// DefaultTrigger starts a comment command ("/oak review").
const DefaultTrigger = "/oak"

// Command is a comment command: the word after the trigger and the rest of
// the line.
type Command struct {
	Name string
	Args string
}

// ParseCommand finds trigger as a word of its own at the start of a line
// in body and returns the command after it. A URL that happens to contain
// the trigger, or the trigger inside a quote ("> /oak review") or a code
// span, does not count, so quoting someone's command does not repeat it.
func ParseCommand(body, trigger string) (Command, bool) {
	if trigger == "" {
		trigger = DefaultTrigger
	}
	re := commandRe(trigger)
	inFence := false
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		m := re.FindStringSubmatch(trimmed)
		if m == nil {
			continue
		}
		name := strings.ToLower(strings.TrimRight(m[1], ".,:;!?"))
		return Command{Name: name, Args: strings.TrimSpace(m[2])}, true
	}
	return Command{}, false
}

// commandRes caches the compiled pattern per trigger: ParseCommand runs
// for every polled comment, and a deployment uses one trigger or a few.
var commandRes sync.Map // trigger -> *regexp.Regexp

func commandRe(trigger string) *regexp.Regexp {
	if v, ok := commandRes.Load(trigger); ok {
		if re, ok := v.(*regexp.Regexp); ok {
			return re
		}
	}
	re := regexp.MustCompile(`(?i)^` + regexp.QuoteMeta(trigger) + `(?:\s+(\S+)(.*))?$`)
	commandRes.Store(trigger, re)
	return re
}

// CanCommand reports whether the author of c may run comment commands on
// repo: they need write access. The bot itself never may, so its own
// comments quoting a command cannot loop.
func CanCommand(ctx context.Context, f Forge, repo Repo, c Comment) (bool, error) {
	if c.Author.Login == "" {
		return false, nil
	}
	self, err := f.Self(ctx)
	if err != nil {
		return false, err
	}
	if strings.EqualFold(self.Login, c.Author.Login) {
		return false, nil
	}
	p, err := f.UserPermission(ctx, repo, c.Author.Login)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return p >= PermissionWrite, nil
}

var markerRe = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,100}$`)

// ValidMarker reports whether marker can be embedded in an HTML comment
// without breaking out of it.
func ValidMarker(marker string) error {
	if !markerRe.MatchString(marker) || strings.Contains(marker, "--") {
		return fmt.Errorf("forge: marker %q must match %s and not contain --", marker, markerRe)
	}
	return nil
}

// MarkerText is the hidden line UpsertComment puts into a comment body to
// find it again.
func MarkerText(marker string) string { return "<!-- " + marker + " -->" }

// WithMarker returns body with the hidden marker line in front of it.
func WithMarker(marker, body string) string { return MarkerText(marker) + "\n" + body }

// HasMarker reports whether body carries marker.
func HasMarker(body, marker string) bool { return strings.Contains(body, MarkerText(marker)) }
