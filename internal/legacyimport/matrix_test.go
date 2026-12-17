package legacyimport

import (
	"database/sql"
	"fmt"
	"testing"
)

// TestEveryFixStateImportsInEveryMode covers each state of fix_runs under
// each workflow the import can make of fix_issue: a run naming a step its
// workflow lacks would fail the whole import, and the server would not
// start. Several repositories share each workflow and no forge is
// reachable, so it also shows that the import asks the forge nothing.
func TestEveryFixStateImportsInEveryMode(t *testing.T) {
	states := []string{fixPlanning, fixAwaiting, fixImplementing, fixPROpen, fixHandedOver, "done", "stopped", "expired"}
	for _, tc := range []struct {
		name, mode, options string
		carried             int
	}{
		{"suggest", modeSuggest, `{}`, 2},
		{"suggest without approval", modeSuggest, `{"require_approval":false}`, 2},
		{"apply", modeApply, `{"approvers":["maintainer"]}`, 5},
		{"apply without approval", modeApply, `{"require_approval":false}`, 4},
		{"no feedback rounds", modeApply, `{"max_feedback_rounds":0}`, 5},
		{"off", modeOff, `{}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			const repos = 2
			oldDatabase(t, dir, func(db *sql.DB) {
				exec(t, db, `INSERT INTO connections (id, name, kind, base_url, created_at, updated_at)
					VALUES ('c_1', 'gh', 'github', 'https://api.github.com', 1, 1)`)
				for r := range repos {
					id := fmt.Sprintf("r_%d", r)
					exec(t, db, `INSERT INTO repositories (id, connection_id, owner, name, created_at, updated_at)
						VALUES (?, 'c_1', 'oak', ?, 1, 1)`, id, id)
					exec(t, db, `INSERT INTO repo_features (repository_id, feature, mode, options, updated_at)
						VALUES (?, 'fix_issue', ?, ?, 1)`, id, tc.mode, tc.options)
					for i, s := range states {
						pr, branch := 0, ""
						if s == fixPROpen || s == fixHandedOver || s == "done" {
							pr, branch = 100+i, fmt.Sprintf("oakassistant/issue-%d", i+1)
						}
						for _, rounds := range []int{0, 3} {
							exec(t, db, `INSERT INTO fix_runs (repository_id, issue, state, plan, plan_comment_id, plan_posted_at,
								approved_by, branch, commit_sha, pr_number, feedback_rounds, answered, created_at, updated_at)
								VALUES (?, ?, ?, '{"summary":"Do it."}', 9, 1799999000000, '', ?, 'abc', ?, ?, '["inline:5"]', 1, 1)`,
								id, 10*rounds+i+1, s, branch, pr, rounds)
						}
					}
				}
			})
			e := open(t, dir)
			rep := e.run(t)
			if got, want := rep.WaitingRuns+rep.EndedRuns, tc.carried*2*repos; got != want {
				t.Errorf("carried over %d runs, want %d; problems %+v", got, want, rep.Problems)
			}
		})
	}
}
