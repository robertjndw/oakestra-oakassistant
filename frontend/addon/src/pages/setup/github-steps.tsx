import {
  Alert,
  AlertDescription,
  Button,
  Field,
  FieldDescription,
  FieldLabel,
  Inline,
  Input,
  QueryErrorAlert,
  Separator,
  Stack,
  Subsection,
} from '@oakestra/ui';
import { ExternalLinkIcon } from 'lucide-react';
import { useState } from 'react';

import { useConnections, useDiscovery, useGitHubAppUrl } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { ConnectionForm } from '../../components/connection-form';
import { InstallLink } from '../../components/install-link';
import { inlineLinkClassName, safeHref } from '../../lib';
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
    <Stack gap="lg">
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      {admin ? (
        <>
          <Subsection title="1. Create the App on GitHub" headingLevel={3} className="oas:gap-3">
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
            <Inline gap="sm">
              <Button type="button" onClick={() => void openGitHub()} loading={urlRequest.isPending}>
                <ExternalLinkIcon aria-hidden />
                Create the GitHub App on GitHub
              </Button>
              {url ? (
                <a href={url} target="_blank" rel="noreferrer" className={`oas:text-sm ${inlineLinkClassName}`}>
                  GitHub did not open? Use this link.
                </a>
              ) : null}
            </Inline>
            <BackendErrorAlert title="Could not prepare the GitHub link" error={urlRequest.error} />
            <p className="oas:text-sm oas:text-muted-foreground">
              GitHub opens in a new tab with everything filled in. Press the green "Create GitHub App" button there.
            </p>
          </Subsection>
          <Separator />
          <Subsection title="2. Tell OakAssistant about it" headingLevel={3} className="oas:gap-3">
            <ConnectionForm
              idPrefix="gh-app"
              connection={connection}
              submitLabel="Save and check"
              onSaved={() => verify()}
            />
          </Subsection>
        </>
      ) : null}
    </Stack>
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
    <Stack>
      <StepStatus step={step} checking={busy && pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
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
          {discovery.isError ? (
            <QueryErrorAlert
              title="Could not load the repositories the App can see"
              error={discovery.error}
              onRetry={() => void discovery.refetch()}
              retrying={discovery.isFetching}
            />
          ) : null}
          {repositories.length > 0 ? (
            <Subsection
              headingLevel={3}
              title="Repositories the App can see"
              description={discovery.data?.accounts.length ? `Installed on ${discovery.data.accounts.join(', ')}.` : undefined}
            >
              <ul className="oas:max-h-40 oas:overflow-y-auto oas:rounded-lg oas:border oas:p-2 oas:text-sm" aria-label="Repositories found">
                {repositories.map((r) => (
                  <li key={r.full_name}>{r.full_name}</li>
                ))}
              </ul>
            </Subsection>
          ) : discovery.isSuccess ? (
            <Alert variant="warning">
              <AlertDescription>The App can see no repository yet.</AlertDescription>
            </Alert>
          ) : null}
          <CheckAgainButton pending={busy} onClick={() => void checkAgain()} />
        </>
      ) : null}
    </Stack>
  );
}
