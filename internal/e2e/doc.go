// Package e2e holds in-process end-to-end tests that wire the real
// packages together against the fakes: a pull request on the fake forge
// goes through the poller, the job queue, the fake Oakestra (whose deploy
// hook runs the runner logic in-process) and the scripted LLM behind the
// real job proxy, and comes back as a review on the fake forge. It has no
// non-test code.
package e2e
