import { Alert, AlertDescription, QueryErrorAlert, Stack, Subsection } from '@oakestra/ui';
import { useState } from 'react';

import { useConnections, useDiscovery } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { ConnectionForm } from '../../components/connection-form';
import { InstallLink } from '../../components/install-link';
import { uiFor } from '../../platforms/ui';
import { useWording } from '../../platforms/wording';
import { upperFirst } from '../../values';
import { CheckAgainButton, type StepProps, StepStatus, useStepVerifier } from './parts';

/** The account a step is about: the one of its platform, else the first. */
function useStepConnection(platform: string | undefined) {
  const connections = useConnections();
  return connections.data?.find((c) => c.kind === platform) ?? connections.data?.[0];
}

/** The `forge_connection` step for a platform without a module of its own: the generic form. */
export function ForgeConnectionStep({ step, admin, onDone }: StepProps) {
  const connection = useStepConnection(step.platform);
  const { verify, pending, error } = useStepVerifier(step, onDone);
  return (
    <Stack gap="lg">
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      {admin ? (
        <ConnectionForm
          idPrefix="forge"
          kind={step.platform}
          connection={connection}
          submitLabel="Save and check"
          onSaved={() => verify()}
        />
      ) : null}
    </Stack>
  );
}

/** The `forge_access` step: where to install, and which repositories the account can see now. */
export function ForgeAccessStep({ step, admin, onDone }: StepProps) {
  const connection = useStepConnection(step.platform);
  const wording = useWording(connection?.kind ?? step.platform);
  const discovery = useDiscovery(connection?.id, admin);
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const [busy, setBusy] = useState(false);
  // The step's own action wins: the backend may know a better page than the account does.
  const action = step.action?.kind === 'install' ? step.action : undefined;
  const installUrl = action?.url || connection?.install_url || undefined;
  const help = uiFor(connection?.kind)?.installHelp;

  async function checkAgain() {
    setBusy(true);
    try {
      // Reading the repositories refreshes the accounts the backend remembers.
      await discovery.refetch();
      await verify();
    } finally {
      setBusy(false);
    }
  }

  const repositories = discovery.data?.repositories ?? [];
  const subject = connection ? `the ${wording.identity}` : 'the account';
  return (
    <Stack>
      <StepStatus step={step} checking={busy && pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      {admin ? (
        <>
          {connection ? (
            <p className="oas:text-sm">
              <InstallLink kind={connection.kind} installUrl={installUrl} baseUrl={connection.base_url} label={action?.label} />
              {help ? <span className="oas:text-muted-foreground"> {installUrl ? help.known : help.unknown}</span> : null}
            </p>
          ) : null}
          {discovery.isError ? (
            <QueryErrorAlert
              title={`Could not load the repositories ${subject} can see`}
              error={discovery.error}
              onRetry={() => void discovery.refetch()}
              retrying={discovery.isFetching}
            />
          ) : null}
          {repositories.length > 0 ? (
            <Subsection
              headingLevel={3}
              title={`Repositories ${subject} can see`}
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
              <AlertDescription>{`${upperFirst(subject)} can see no repository yet.`}</AlertDescription>
            </Alert>
          ) : null}
          <CheckAgainButton pending={busy} onClick={() => void checkAgain()} />
        </>
      ) : null}
    </Stack>
  );
}
