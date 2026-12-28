package poller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// maxNamedSkips caps the items a sentence about skipped triggers names.
const maxNamedSkips = 10

// CapSkips is the last poll of a repository in which triggers were skipped
// by a cap on automatic runs. The events do not come again and the next poll
// clears last_error, so they are kept here. At is unix milliseconds.
type CapSkips struct {
	At    int64  `json:"at"`
	Count int    `json:"count"`
	Text  string `json:"text"`
}

// skip is one event the Sink accepted without acting on it.
type skip struct {
	number int
	reason string
}

// skipText sums up a poll's skips. The reasons hardly differ, so it quotes
// only the first.
func skipText(skips []skip) string {
	switch len(skips) {
	case 0:
		return ""
	case 1:
		return skips[0].reason
	}
	var named []string
	seen := map[int]bool{}
	for _, s := range skips {
		if !seen[s.number] {
			seen[s.number] = true
			named = append(named, fmt.Sprintf("#%d", s.number))
		}
	}
	list := strings.Join(named, ", ")
	if n := len(named) - maxNamedSkips; n > 0 {
		list = fmt.Sprintf("%s and %d more", strings.Join(named[:maxNamedSkips], ", "), n)
	}
	return fmt.Sprintf("%d triggers were skipped by a limit on automatic runs, on %s. The first one: %s", len(skips), list, skips[0].reason)
}

func (p *Poller) saveCapSkips(ctx context.Context, repoID string, skips []skip, now time.Time) error {
	raw, err := json.Marshal(CapSkips{At: store.Millis(now), Count: len(skips), Text: skipText(skips)})
	if err != nil {
		return err
	}
	_, err = p.o.DB.ExecContext(ctx, `UPDATE repositories SET cap_skips = ? WHERE id = ?`, string(raw), repoID)
	return err
}

// ListCapSkips returns the stored CapSkips by repository id, without the
// repositories that never had any.
func ListCapSkips(ctx context.Context, q store.Querier) (map[string]CapSkips, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, cap_skips FROM repositories WHERE cap_skips != ''`)
	if err != nil {
		return nil, fmt.Errorf("list cap skips: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]CapSkips{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var c CapSkips
		if json.Unmarshal([]byte(raw), &c) == nil {
			out[id] = c
		}
	}
	return out, rows.Err()
}
