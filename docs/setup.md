# Setup checklist

Open **OakAssistant** in the dashboard. Until setup is complete it opens on a checklist of eight
steps, three of them optional; the checklist stays reachable later under **Setup**, and once it is
complete the addon opens on **Workflows**. Each step checks itself against the real system, shows
"done" only when the check passes, and otherwise says what is wrong and where to fix
it. A step stays blocked until the required step before it is done; the language model, decision
model, workflow and test run steps show as done even then if they already are. An optional step
never counts against "complete" and never blocks the steps after it. The GitHub steps (3 and 4) and
the decision model (6) are optional: only workflows with a repository trigger need a GitHub account,
so a workflow that starts from a webhook, a schedule or a form works without them. Results
are cached for 20 seconds; the step's check button runs it again at once. Each check runs at most
once at a time and finishes even when the page that asked for it was closed. Only admins make the
page check anything: other users see the cached results, or the stored results of the last checks of
the GitHub App and the language model, and "not checked since the addon started" for the rest.

![The setup checklist with all steps done, each with a one-line result such as "2 worker node(s) are online"](images/setup.png)

1. **Connect to Oakestra.** The addon logs in with `OAS_OAKESTRA_USER` and
   `OAS_OAKESTRA_PASSWORD` and asks each cluster's resource abstractor for its nodes. The check
   passes when the login works and at least one worker node is online; a wrong password, an
   unreachable system manager and an abstractor that cannot be asked are told apart.

2. **Make the addon reachable from your worker nodes.** Jobs report back to `OAS_PUBLIC_URL`. The
   check fails when it is empty or points at `localhost`, and otherwise calls
   `<OAS_PUBLIC_URL>/healthz` from the server. That proves the address leads to the addon from
   the root host; it cannot prove that every worker can reach it, so keep the [firewall rule from
   the install](production.md#install) in mind.

3. **Create the GitHub App (optional).** This is the account that makes the Repository trigger
   usable; it is set up here and later managed under **Integrations**. First choose who owns it:

   | Owner | App | Installable on |
   | --- | --- | --- |
   | The organization that holds the repositories (recommended) | private | that organization only |
   | A GitHub account made for the assistant | public | any account, for one App that serves several organizations |
   | Your personal account | private | your own repositories only |

   An App owned by the organization needs no extra GitHub account and can be installed nowhere
   else; creating it needs an owner of the organization or a member with the "GitHub App
   manager" role. GitHub installs a private App only on the account that owns it, which is why
   an App owned by an assistant account is created public. Public means anyone could install
   it; that does no harm, because nothing runs on a repository until a workflow's repository
   trigger names it, but such repositories do show up in the trigger's repository picker. Whoever owns it,
   what the App posts appears as the App's bot, `<app name>[bot]`.

   **Assistant account (optional).** GitHub lets nobody request a review from an App or mention it,
   so people cannot pick the App in a pull request's "Reviewers" box. Give the step a normal GitHub
   account that stands in for it, and requesting that account as a reviewer starts a review (see
   [Triggers and comment commands](workflows.md#triggers-and-comment-commands)), and `@account review` works
   like `/oak review`. The account needs read access to the repositories (as an organization member
   or an outside collaborator with read), or GitHub does not offer it as a reviewer. OakAssistant
   only stores its login: it never signs in as the account and holds no password or token for it.
   With an assistant account as the App's owner it is filled in for you when the App carries the
   account's name; for the other owners create one if you want reviewer requests, for example
   `acme-oakassistant`. It can be changed later on the account's page under **Integrations**. Assigning the account to an
   issue starts the fix workflow of that repository, and `@account fix` works like `/oak fix`.

   App names are unique across GitHub and may not be another account's login, unless that
   account is the one creating the App. The setup page therefore suggests
   `<organization>-oakassistant` for an organization (cut to GitHub's limit of 34 characters)
   and asks you for a name for the other owners; for an assistant account, sign in to GitHub as
   that account first and give the App the account's name.

   The button sends you to GitHub with the App's settings (GitHub's App manifest flow): the name,
   the webhook switched off, whether it is public, and the permissions Issues: read and write, Pull
   requests: read and write, Contents: read and write, Metadata: read. GitHub shows one page; change
   the name there if it says the name is taken and press "Create GitHub App". GitHub then sends your
   browser back to the setup page with a one-time code, and OakAssistant exchanges it with GitHub
   for the App ID and a private key, which it stores encrypted. You copy nothing, and the key never
   passes through your clipboard or downloads folder. GitHub does not have to reach the addon for
   this, only your browser does, so it works behind a firewall. For GitHub Enterprise Server, open
   "Using GitHub Enterprise Server?" first and enter the API address (`https://<host>/api/v3`). The
   check signs in as the App and lists any of the four permissions that is missing by name.

   Contents: Read and write is only needed for the fix templates, and only to make the one commit and
   branch of a fix. An App created before they existed has Contents read-only: the
   check still passes and says that fixing issues needs more. To enable it, open the App's
   settings > "Permissions & events", set Contents to "Read and write" and save; then the owner
   of each installation accepts the new permission. Until then plans are posted and the other
   workflows work as before, and the fix workflows stop at the commit with a message that names
   "Contents: Read and write".

   Every OakAssistant instance has an App of its own. One App shared by all instances is not
   possible without a service in the middle: an App has one private key, and whoever holds it
   can act on every repository the App is installed on.

   If the way back fails (the code is good once and for an hour, and the registration is
   forgotten when the addon restarts or after two hours), press the button again, and delete
   the App of the failed attempt on GitHub. To use an App you already have, or to create one
   by hand, open "Have an App already, or prefer to enter the App ID and key by hand?": it
   takes the App ID from the top of the App's page and the `.pem` file from "Credentials" >
   "Key pairs" > "New key", and offers GitHub's pre-filled "new App" form for the by-hand path.

   Already created the App somewhere else? Move it instead of starting over: on the App's
   settings page open "Advanced" > "Transfer ownership" and enter the account that should own
   it. The transfer waits until that account accepts it; the App ID, the key and the connection
   in OakAssistant stay as they are. When a private App moves to an assistant account, also
   choose "Make public" under "Advanced", or it cannot be installed on your organization.

4. **Install the App on your repositories (optional).** On the App's settings page choose "Install App",
   pick the account that holds the repositories and select them (or all). For a private App
   GitHub only offers the account that owns it (see above). Installing it on an organization
   needs an owner of that organization: a member can only send a request, which waits for an
   owner's approval. The check passes when at least one installation exists and names the
   repositories the App can see.

5. **Connect a language model.** Add a model server: enter the base URL of an OpenAI-compatible server (usually
   ending in `/v1`), the model name and, if needed, an API key. The check asks for the model list
   with the key, confirms the model is listed, sends a short chat request and then a request that
   offers a tool, which must come back as a tool call. A model served without tool calling fails
   here with the server flags to turn it on. Because this check makes the model generate (which
   can cost money), it only runs when an admin presses the step's Check button, saves the
   model server here or verifies it on the Models page. Loading the checklist shows the stored
   result of that last check with its age, and asks for a new check when the address, key or
   models changed since. The result is kept in the database, so a restart does not reset it.

6. **Add a decision model (optional).** See [Optional: decision model](models.md#optional-decision-model).
   The step is done when the configured decision model passed its last check, failing when that
   check failed (jobs then use the language model), and otherwise stays a to-do that you can
   leave. Like the language model step, only the Check button makes the model decide.

7. **Create a workflow.** Start from a template or a blank workflow. This step is done once a
   workflow is switched on; it reads only the addon's own database. A workflow with a Repository
   trigger gets its repositories there, see [Workflows](workflows.md).

8. **Try a test run.** Dry run a workflow on a pull request or issue. Nothing is posted; the
   run shows the review or comment it would have written. The step is done once a dry run has
   finished successfully.
