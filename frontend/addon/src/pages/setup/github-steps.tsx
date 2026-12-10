import { Alert, AlertDescription, Button, Field, FieldDescription, FieldLabel, Input, Separator } from '@oakestra/ui';
import { ExternalLinkIcon, LoaderCircleIcon } from 'lucide-react';
import { useState } from 'react';

import { useConnections, useDiscovery, useGitHubAppUrl } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { ConnectionForm } from '../../components/connection-form';
import { InstallLink } from '../../components/install-link';
import { safeHref } from '../../lib';
import { CheckAgainButton, type StepProps, StepStatus, useStepVerifier } from './parts';

export function GitHubAppStep({ step, admin, onDone }: StepProps) {
  const connections = useConnections();
  const urlRequest = useGitHubAppUrl();
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const [org, setOrg] = useState('');
  const [url, setUrl] = useState<string>();
  const connection = connections.data?.[0];

  async function openGitHub() {
    try {
      const { url: raw } = await urlRequest.mutateAsync({ org, baseUrl: connection?.base_url });
      const target = safeHref(raw);
      setUrl(target);
      // Shown as a link too: a browser may block a window that opens after a network call.
      if (target) window.open(target, '_blank', 'noopener,noreferrer');
    } catch {
      // The failure is shown below from urlRequest.error.
    }
  }

  return (
    <div className="oas:space-y-5">
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="The check could not be run" error={error} />
      {admin ? (
        <>
          <section className="oas:space-y-3" aria-labelledby="gh-app-create">
            <h4 id="gh-app-create" className="oas:text-sm oas:font-semibold">
              1. Create the App on GitHub
            </h4>
            <Field>
              <FieldLabel htmlFor="gh-org">Organization (optional)</FieldLabel>
              <Input
                id="gh-org"
                value={org}
                onChange={(e) => setOrg(e.target.value)}
                placeholder="my-organization"
                autoComplete="off"
                spellCheck={false}
                className="oas:max-w-xs"
              />
              <FieldDescription>
                The name of a GitHub organization that should own the App. Leave this empty to create the App under your personal account. The App is private, so it can only be installed on the account that owns it: enter the organization here if your repositories live in one (this needs an owner of the organization or a GitHub App manager). An App already created under your account can be moved later under Advanced &gt; Transfer ownership on GitHub.
              </FieldDescription>
            </Field>
            <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-3">
              <Button type="button" onClick={() => void openGitHub()} disabled={urlRequest.isPending}>
                {urlRequest.isPending ? <LoaderCircleIcon className="oas:animate-spin" aria-hidden /> : <ExternalLinkIcon aria-hidden />}
                Create the GitHub App on GitHub
              </Button>
              {url ? (
                <a href={url} target="_blank" rel="noreferrer" className="oas:text-sm oas:underline">
                  GitHub did not open? Use this link.
                </a>
              ) : null}
            </div>
            <BackendErrorAlert title="Could not prepare the GitHub link" error={urlRequest.error} />
            <p className="oas:text-sm oas:text-muted-foreground">
              GitHub opens in a new tab with everything filled in. Press the green "Create GitHub App" button there.
            </p>
          </section>
          <Separator />
          <section className="oas:space-y-3" aria-labelledby="gh-app-connect">
            <h4 id="gh-app-connect" className="oas:text-sm oas:font-semibold">
              2. Tell OakAssistant about it
            </h4>
            <ConnectionForm
              idPrefix="gh-app"
              connection={connection}
              submitLabel="Save and check"
              onSaved={() => verify()}
            />
          </section>
        </>
      ) : null}
    </div>
  );
}

export function GitHubInstallStep({ step, admin, onDone }: StepProps) {
  const connections = useConnections();
  const connection = connections.data?.[0];
  const discovery = useDiscovery(connection?.id, admin);
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const [busy, setBusy] = useState(false);
  // The step's own action wins: the backend may know a better page than the connection does.
  const action = step.action?.kind === 'github_app_install' ? step.action : undefined;
  const installUrl = action?.url || connection?.install_url || undefined;

  async function checkAgain() {
    setBusy(true);
    try {
      // Reading the repositories refreshes the installations the backend remembers.
      await discovery.refetch();
      await verify();
    } finally {
      setBusy(false);
    }
  }

  const repositories = discovery.data?.repositories ?? [];
  return (
    <div className="oas:space-y-4">
      <StepStatus step={step} checking={busy && pending} />
      <BackendErrorAlert title="The check could not be run" error={error} />
      {admin ? (
        <>
          {connection ? (
            <p className="oas:text-sm">
              <InstallLink installUrl={installUrl} baseUrl={connection.base_url} label={action?.label} />
              <span className="oas:text-muted-foreground">
                {' '}
                {installUrl
                  ? 'Choose the account that owns the App, then the repositories the assistant may read. The App is private, so GitHub only offers that account; installing it on an organization needs an owner of it.'
                  : 'Choose the App, then "Install App" in the left menu. For an App owned by an organization, open the organization\'s settings first.'}
              </span>
            </p>
          ) : null}
          {discovery.isError ? <BackendErrorAlert title="Could not ask GitHub what the App can see" error={discovery.error} /> : null}
          {repositories.length > 0 ? (
            <div className="oas:space-y-1">
              <p className="oas:text-sm oas:font-medium">
                Repositories the App can see{discovery.data?.accounts.length ? ` (${discovery.data.accounts.join(', ')})` : ''}
              </p>
              <ul className="oas:max-h-40 oas:overflow-y-auto oas:rounded-lg oas:border oas:p-2 oas:text-sm" aria-label="Repositories found">
                {repositories.map((r) => (
                  <li key={r.full_name}>{r.full_name}</li>
                ))}
              </ul>
            </div>
          ) : discovery.isSuccess ? (
            <Alert variant="warning">
              <AlertDescription>The App can see no repository yet.</AlertDescription>
            </Alert>
          ) : null}
          <CheckAgainButton pending={busy} onClick={() => void checkAgain()} />
        </>
      ) : null}
    </div>
  );
}
