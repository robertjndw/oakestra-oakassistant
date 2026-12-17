// Package e2e holds in-process end-to-end tests that wire the real
// packages together against the fakes: a pull request on the fake forge
// goes through the poller, the job queue, the fake Oakestra (whose deploy
// hook runs the runner logic in-process) and the scripted LLM behind the
// real job proxy, and comes back as a review on the fake forge. It has no
// non-test code.
//
// The flow_* files run the scenarios through the workflow engine and the
// built-in templates. flow_review covers reviews (the review step types of
// internal/steps/review). The flow_issues files cover issue triage and bug
// enrichment (steps triage, enrich and forge.comment, forge.add_labels,
// forge.assign and forge.set_issue_type): suggest and apply, the
// follow-up, reopened issues, the thorough command, dry runs, a crash after
// each writing action and hostile issue and model text; flow_issue_triggers
// who and what starts them. The flow_fix files run the fix template with
// each after_plan (stop, ask, build) through the fix step
// types with real commits in the repository the runner clones: approval,
// revision, expiry, stops in every phase, failures and refusals, taken
// branch names, feedback rounds (a moved branch, a failed round, the
// hand-over), merge and close (also during a round and of a deleted pull
// request), a deleted plan comment, dry runs, who may start and approve, and
// a server crash before and after every write. flow_sink_errors covers when
// the poller delivers an event again.
//
// flow_golden compares what the workflows write with golden files in
// testdata/golden, recorded from the fixed features they replaced before
// those were removed, so the words on the forge stay the same.
// flow_import writes what the features left in the database and runs the
// import (package legacyimport) against the whole system: items the
// features handled are not handled again, also when the poller delivers
// their events after the update, and carried-over fix runs go on (a later
// thumbs-up or /oak approve, feedback rounds, /oak stop, merge and close),
// while those that were working end with a sentence on the plan comment,
// even when the forge is down at first.
//
// The flow_custom files run workflows written by hand with the generic
// agent step and the server's decider (package decider) in front of the
// fake model. The plan's docs follow-up (workflow/testdata) runs over two
// repositories on two connections, each with a clone of its own: a yes
// opens one docs pull request with the agent's change and one link
// comment; a no, the language model deciding without or past a decision
// model, neither model answering and a retry, an empty change, injected
// instructions, a dry run, a replayed event, a second poll, a restart and
// a crash after each write. Two more workflows only comment, and ask,
// label and start_workflow.
package e2e
