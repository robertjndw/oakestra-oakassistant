// Package fakeforge is a fake GitHub (REST API and git over HTTP) and a
// fake OpenAI-compatible model server in one http.Handler, so the server
// and real runner processes can run whole jobs in containers without
// GitHub or a model. cmd/oas-fakeforge serves it; deploy/smoke.sh drives
// it through its control API.
//
// Paths on the one listener:
//
//	/api/v3/...          forgetest.GitHub on the real clock: App JWTs are
//	                     checked against the key generated at start,
//	                     installation tokens are narrowed by repository and
//	                     permissions and enforced on every later call,
//	                     listings answer since, sort and ETags (304);
//	                     the issue search ranks title and body matches, and
//	                     the issue events list the label changes made
//	                     through the API, by the App's bot
//	/api/graphql         a repository's issue types, the one GraphQL query
//	                     the GitHub client sends, with the same tokens
//	/<owner>/<name>.git  git smart HTTP (git http-backend) over a bare
//	                     repository seeded with a small Go project (three
//	                     commits on main, .github/CODEOWNERS); fetch only,
//	                     with an installation token as the Basic password
//	                     that reaches the repository with contents read;
//	                     pull request heads are also refs/pull/N/head and
//	                     can be fetched by SHA; what the bot commits and
//	                     pushes through the Git Data API is made a real
//	                     commit and branch here (forgetest.GitHub's OnCommit
//	                     and OnBranch), under the SHA the API reports
//	/v1/models, /v1/chat/completions
//	                     agenttest.Server with agenttest.Demo: a few real
//	                     tool calls (the fix steps edit calc.go and adds
//	                     fakefix_test.go), then a schema-valid finish for
//	                     the step type it recognises; the API key is
//	                     generated at start
//	/v1/systemone, /v1/decisions
//	                     with Options.DecisionModel: agenttest.DemoDecide,
//	                     answers that make a Fast triage complete; the
//	                     decision model is listed with the capability
//	                     "decisions" (the chat model with "chat")
//	/settings/apps/new, /organizations/<org>/settings/apps/new
//	                     POST only: the page of the App manifest flow. It
//	                     creates nothing and redirects at once to the
//	                     manifest's redirect_url with a code and the
//	                     state, and POST /api/v3/app-manifests/<code>/conversions
//	                     answers that code once with the fake's App
//	/__fake/...          the control API below
//	/healthz
//
// The /api/v3 base is what the GitHub client expects of GitHub Enterprise
// Server, and the clone URL it derives from it (the base without /api/v3)
// is this listener, so a connection with base_url http://<host>/api/v3
// reaches both halves.
//
// Control API (unauthenticated; publish it on loopback only):
//
//	GET  /__fake/app                 {app_id, app_slug, private_key, owner, repo,
//	                                 full_name, api_path, model, model_api_key,
//	                                 model_path, decision_model ("" for none),
//	                                 handle}; a connection takes app_id as config
//	                                 {"app_id"}, private_key as its secret and
//	                                 handle as its handle
//	POST /__fake/decisions           {enabled} switches the decision routes on,
//	                                 or off (501), to show the fallback
//	POST /__fake/issues              {title, body, user} -> {number}
//	GET  /__fake/issues              {issues: [{number, title, body, user, pull}]}
//	                                 of the repository, pull requests included
//	ANY  /__fake/recorder/...        an outside service for integrations: any
//	                                 method answers 200 {"ok": true} and the call
//	                                 is kept (an HTTP integration's base_url or a
//	                                 Mattermost webhook URL can point here)
//	GET  /__fake/calls               {calls: [{method, path, query, body,
//	                                 bearer}]} in order; bearer says whether an
//	                                 Authorization: Bearer came, never its value
//	DELETE /__fake/calls             forgets them
//	GET  /__fake/issues/{n}          {number, title, state, labels, assignees,
//	                                 type (omitted for none),
//	                                 comments: [{id, user, body}], reactions}
//	POST /__fake/pulls               {title, user, files?} -> {number, head_sha}; a
//	                                 branch with one commit (a new function in
//	                                 calc.go unless files maps paths to contents)
//	GET  /__fake/pulls/{n}           as issues, plus head_sha, head_ref, user,
//	                                 body, draft, merged, requested_reviewers,
//	                                 reviews: [{id, user, commit_id, event, body,
//	                                 comments}] and review_comments: [{id, user,
//	                                 body, path, line, in_reply_to}]; reactions
//	                                 include the bot's on inline comments
//	                                 ("review-comment-ID:+1")
//	POST /__fake/pulls/{n}/commits   {message?, files?} -> {head_sha}; another
//	                                 commit on the pull request's branch (only
//	                                 for pull requests opened through the fake)
//	POST /__fake/comments            {number, user, permission, body} -> {id};
//	                                 permission (admin, maintain, write, triage,
//	                                 read, or none) is set on the repository first
//	POST /__fake/issues/{n}/assignees    {logins} -> {assignees}; adds them, as a
//	DELETE /__fake/issues/{n}/assignees  person assigning on GitHub (DELETE
//	                                 removes them); nobody is checked
//	POST /__fake/comments/{id}/reactions {user, permission?, content?} reacts to
//	                                 a conversation comment as user ("+1" when
//	                                 content is empty)
//	POST /__fake/pulls/{n}/review-comments {user, permission?, path, line, body,
//	                                 diff_hunk?} -> {id}; an inline comment on
//	                                 the head
//	POST /__fake/pulls/{n}/reviews   {user, permission?, event?, body} -> {id};
//	                                 a review (COMMENT, REQUEST_CHANGES or
//	                                 APPROVE) of the head
//	POST /__fake/pulls/{n}/merge     closes the pull request as merged (409 when
//	POST /__fake/pulls/{n}/close     it is not open), or without merging; main
//	                                 does not change
//	GET  /__fake/files?ref=R&path=P  {ref, path, content}: a file of a branch or
//	                                 commit of the served repository
//
// permission works as for /__fake/comments wherever it is accepted.
//
// Every new item is stamped with the real time rounded up to the second and
// later than the item before, so it is after the poller's baseline when the
// repository was added before it. Collaborators alice (admin), bob (write,
// code owner of *.go), carol (triage) and the handle account oakhelper
// (read) are seeded, with the labels bug,
// enhancement, documentation, question and good first issue, and the
// issue types Task, Bug and Feature (GitHub's defaults).
//
// What it does not do: webhooks, forks, real merges (a merge only marks the
// pull request), pushes over git, rate limits, more than one repository,
// and anything GitHub would do on its own (no review requests, no checks,
// no file listing for pull requests the bot opened).
package fakeforge
