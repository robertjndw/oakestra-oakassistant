// Package fixplan holds what fixing an issue writes and checks, for the
// fix step types (internal/steps/fix, forge.open_pull in
// internal/steps/forgeact). It renders the plan comment and every status
// line of it, the pull request's title, body and commit messages, the
// tested line from the runner's report and the answers to review feedback;
// it validates an uploaded change set (CheckChanges: paths, protected
// prefixes, file count, regular files only), names the branches a run may
// claim (BranchNames), decides who may steer a run (Approvers) and which
// review feedback waits for an answer (Pending).
//
// The package imports forge, featurekit, jobapi and safetext, and no
// feature, step or engine, so the two callers cannot drift apart on
// anything that decides what reaches a repository.
package fixplan
