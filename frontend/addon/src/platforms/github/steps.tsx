import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  cn,
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldLabel,
  FieldLegend,
  FieldSet,
  focusRingClassName,
  Inline,
  Input,
  RadioGroup,
  RadioGroupItem,
  Separator,
  Stack,
} from '@oakestra/ui';
import { ExternalLinkIcon, LoaderCircleIcon, RefreshCwIcon } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { useSearchParams } from 'react-router';

import { type Connection, useCompleteRegistration, useConnections, useRegistration, useRegistrationUrl, useVerifyStep } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { ConnectionForm, HandleField } from '../../components/connection-form';
import { errorFor, formLevelError, inlineLinkClassName, postForm, safeHref } from '../../lib';
import { type StepProps, StepStatus, useStepVerifier } from '../../pages/setup/parts';
import { MAX_APP_NAME, suggestedAppName } from './lib';

const KIND = 'github';
const WORDING = { name: 'GitHub', identity: 'GitHub App' };

type AppOwner = 'bot_account' | 'organization' | 'personal';

const appOwners: { value: AppOwner; label: string; description: string }[] = [
  {
    value: 'organization',
    label: 'The organization that holds the repositories (recommended)',
    description:
      'The App is private and can only be installed on that organization, and no extra GitHub account is needed (one helps if people should request the assistant as a reviewer). Creating it needs an owner of the organization or a GitHub App manager.',
  },
  {
    value: 'bot_account',
    label: 'A GitHub account made for the assistant',
    description:
      'For one App that serves several organizations. Sign in to GitHub as that account before you press the button, and give the App the account\'s name: GitHub only lets you use an existing account name for an App when the account is yours. People then request that account as a reviewer to reach the App. The App is created public so that other organizations and users can install it; nothing runs on a repository until a workflow\'s Repository trigger names it.',
  },
  {
    value: 'personal',
    label: 'My personal account',
    description: 'The App is private and can only be installed on your own repositories.',
  },
];

/** What a GitHub login looks like: letters, digits and single hyphens inside. */
const LOGIN = /^[A-Za-z0-9](?:-?[A-Za-z0-9])*$/;

/** Where GitHub sends the browser back to: this page, without the query GitHub adds itself. */
const returnUrl = () => `${window.location.origin}${window.location.pathname}`;

/**
 * Creating the App on GitHub (or entering an existing one by hand), shared by the setup step and
 * the Add account dialog under Integrations. GitHub sends the browser back to the page this was
 * started on, where `GitHubAppReturn` finishes the registration.
 *
 * `replace` is the account whose App a new one takes the place of. The caller names it on purpose:
 * the Add account dialog passes none, so adding a second account never swaps the App of the first.
 */
export function GitHubAppSetup({
  admin,
  replace: connection,
  needsAttention = false,
  onSaved,
}: {
  admin: boolean;
  replace?: Connection;
  needsAttention?: boolean;
  onSaved: (connection: Connection) => void | Promise<unknown>;
}) {
  const manifest = useRegistration();
  const urlRequest = useRegistrationUrl();
  const [owner, setOwner] = useState<AppOwner>('organization');
  const [org, setOrg] = useState('');
  // What the person typed as the App's name; until then an organization's App gets the suggestion.
  const [typedName, setTypedName] = useState<string>();
  // Until the person types one, an assistant account that owns the App under its own name is the
  // handle too.
  const [typedHandle, setTypedHandle] = useState<string>();
  const [baseUrl, setBaseUrl] = useState('');
  const [leaving, setLeaving] = useState(false);
  const [url, setUrl] = useState<string>();
  const orgMissing = owner === 'organization' && !org.trim();
  const name = typedName ?? (owner === 'organization' ? suggestedAppName(org) : '');
  const incomplete = orgMissing || !name.trim();
  // An App name with spaces is no account's login, so it is not offered as one.
  const ownHandle = owner === 'bot_account' && LOGIN.test(name.trim()) ? name.trim() : '';
  const handle = typedHandle ?? (connection?.handle || ownHandle);
  const registration = {
    org: owner === 'organization' ? org.trim() : '',
    name: name.trim(),
    isPublic: owner === 'bot_account',
    baseUrl: connection?.base_url ?? (baseUrl.trim() || undefined),
  };

  async function createOnGitHub() {
    try {
      const form = await manifest.mutateAsync({
        kind: KIND,
        org: registration.org,
        name: registration.name,
        public: registration.isPublic,
        base_url: registration.baseUrl,
        redirect_url: returnUrl(),
        connection_id: connection?.id,
        handle: handle.trim(),
      });
      const target = safeHref(form.url);
      if (!target) return;
      // The page is about to unload; the button keeps spinning until it does.
      setLeaving(true);
      postForm(target, { manifest: form.manifest });
    } catch {
      // The failure is shown below from manifest.error.
    }
  }

  async function openByHand() {
    try {
      const { url: raw } = await urlRequest.mutateAsync({ kind: KIND, ...registration });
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
      {admin ? (
        <>
          <Stack gap="sm">
            <FieldSet>
              <FieldLegend variant="label">Who should own the App?</FieldLegend>
              <RadioGroup value={owner} onValueChange={(v) => setOwner(v as AppOwner)}>
                {appOwners.map((o) => (
                  <Field key={o.value} orientation="horizontal">
                    <RadioGroupItem id={`gh-owner-${o.value}`} value={o.value} aria-describedby={`gh-owner-${o.value}-description`} />
                    <FieldContent>
                      <FieldLabel htmlFor={`gh-owner-${o.value}`} className="oas:font-normal">
                        {o.label}
                      </FieldLabel>
                      <FieldDescription id={`gh-owner-${o.value}-description`}>{o.description}</FieldDescription>
                    </FieldContent>
                  </Field>
                ))}
              </RadioGroup>
              <FieldDescription>
                An App that already exists can be moved to another account on GitHub under Advanced &gt; Transfer ownership; its App ID and key stay the same.
              </FieldDescription>
            </FieldSet>
            {owner === 'organization' ? (
              <Field>
                <FieldLabel htmlFor="gh-org">Organization</FieldLabel>
                <Input
                  id="gh-org"
                  value={org}
                  onChange={(e) => setOrg(e.target.value)}
                  placeholder="my-organization"
                  autoComplete="off"
                  spellCheck={false}
                  className="oas:max-w-xs"
                />
              </Field>
            ) : null}
            <Field data-invalid={!!errorFor(manifest.error, 'name')}>
              <FieldLabel htmlFor="gh-app-name">App name</FieldLabel>
              <Input
                id="gh-app-name"
                value={name}
                onChange={(e) => setTypedName(e.target.value)}
                maxLength={MAX_APP_NAME}
                placeholder={owner === 'organization' ? 'my-organization-oakassistant' : 'my-name-oakassistant'}
                autoComplete="off"
                spellCheck={false}
                className="oas:max-w-xs"
                aria-invalid={!!errorFor(manifest.error, 'name')}
                aria-describedby="gh-app-name-hint"
              />
              <FieldDescription id="gh-app-name-hint">
                App names are unique across all of GitHub, so pick one of your own. What the App posts appears under this name. GitHub tells you on
                its page if the name is taken, and you can still change it there.
              </FieldDescription>
              <FieldError>{errorFor(manifest.error, 'name')}</FieldError>
            </Field>
            <HandleField
              id="gh-app-create-handle"
              wording={WORDING}
              value={handle}
              onChange={setTypedHandle}
              error={errorFor(manifest.error, 'handle')}
            />
            {connection ? null : (
              <details className="oas:text-sm" open={!!errorFor(manifest.error, 'base_url') || undefined}>
                <summary className={cn('oas:w-fit oas:cursor-pointer oas:rounded-sm oas:font-medium', focusRingClassName)}>
                  Using GitHub Enterprise Server?
                </summary>
                <Field className="oas:mt-3" data-invalid={!!errorFor(manifest.error, 'base_url')}>
                  <FieldLabel htmlFor="gh-app-create-base_url">Address</FieldLabel>
                  <Input
                    id="gh-app-create-base_url"
                    value={baseUrl}
                    onChange={(e) => setBaseUrl(e.target.value)}
                    placeholder="https://api.github.com"
                    autoComplete="off"
                    className="oas:max-w-md"
                    aria-invalid={!!errorFor(manifest.error, 'base_url')}
                    aria-describedby="gh-app-create-base_url-hint"
                  />
                  <FieldDescription id="gh-app-create-base_url-hint">
                    Leave empty for github.com. For Enterprise Server use https://your-host/api/v3.
                  </FieldDescription>
                  <FieldError>{errorFor(manifest.error, 'base_url')}</FieldError>
                </Field>
              </details>
            )}
            {connection ? (
              <p className="oas:text-sm oas:text-muted-foreground">
                OakAssistant already uses the App with ID {connection.config.app_id}. A new App replaces it in the account "{connection.name}" and has to
                be installed on your repositories again; the old App stays on GitHub until you delete it there.
              </p>
            ) : null}
            <Inline gap="sm">
              <Button
                type="button"
                variant={connection ? 'outline' : 'default'}
                onClick={() => void createOnGitHub()}
                loading={manifest.isPending || leaving}
                disabled={incomplete}
              >
                <ExternalLinkIcon aria-hidden />
                {connection ? 'Create a new GitHub App on GitHub' : 'Create the GitHub App on GitHub'}
              </Button>
            </Inline>
            <BackendErrorAlert title="Could not prepare the GitHub App" error={formLevelError(manifest.error, 'base_url', 'name', 'handle')} />
            <p className="oas:text-sm oas:text-muted-foreground">
              GitHub opens in this tab with everything filled in. Press the green "Create GitHub App" button there; GitHub then brings you back
              and OakAssistant fetches the App ID and the key itself.
            </p>
          </Stack>
          <Separator />
          <details className="oas:text-sm" open={(!!connection && needsAttention) || undefined}>
            <summary className={cn('oas:w-fit oas:cursor-pointer oas:rounded-sm oas:font-medium', focusRingClassName)}>
              {connection ? 'Edit the App ID and key by hand' : 'Have an App already, or prefer to enter the App ID and key by hand?'}
            </summary>
            <Stack className="oas:mt-3">
              {connection ? null : (
                <>
                  <p className="oas:text-muted-foreground">
                    Use the App ID and a private key of an App you have. To create one by hand instead, open GitHub's form with everything filled
                    in, press "Create GitHub App", copy the App ID from the page that follows and make a key under Credentials &gt; Key pairs &gt; New key.
                  </p>
                  <Inline gap="sm">
                    <Button type="button" variant="outline" onClick={() => void openByHand()} loading={urlRequest.isPending} disabled={incomplete}>
                      <ExternalLinkIcon aria-hidden />
                      Open GitHub's form in a new tab
                    </Button>
                    {url ? (
                      <a href={url} target="_blank" rel="noreferrer" className={inlineLinkClassName}>
                        GitHub did not open? Use this link.
                      </a>
                    ) : null}
                  </Inline>
                  <BackendErrorAlert title="Could not prepare the GitHub link" error={urlRequest.error} />
                </>
              )}
              <ConnectionForm idPrefix="gh-app" kind={KIND} connection={connection} submitLabel="Save and check" onSaved={onSaved} />
            </Stack>
          </details>
        </>
      ) : null}
    </Stack>
  );
}

export function GitHubAppStep({ step, admin, onDone }: StepProps) {
  const { verify, pending, error } = useStepVerifier(step, onDone);
  // The checklist is about the one GitHub account; a new App made here takes its place.
  const existing = useConnections().data?.find((c) => c.kind === KIND);
  return (
    <Stack gap="lg">
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      <GitHubAppSetup admin={admin} replace={existing} needsAttention={step.status !== 'done'} onSaved={() => verify()} />
    </Stack>
  );
}

// States already handed to the backend. A state buys one App, and React runs a mount effect twice
// in development, so the guard has to outlive the component.
const handedIn = new Set<string>();

/**
 * Finishes a GitHub App registration: GitHub sent the browser back to the page it was started on
 * (the setup page or Integrations) with a one-time code, which the backend exchanges for the App's
 * ID and key. It sits at the top of the page, not in the step or dialog that started it, because
 * those are not open again when the browser comes back.
 */
export function GitHubAppReturn({ admin }: { admin: boolean }) {
  const [params, setParams] = useSearchParams();
  const { mutateAsync: complete, isPending, error } = useCompleteRegistration();
  const { mutateAsync: verifyStep } = useVerifyStep();
  const code = params.get('code');
  const state = params.get('state');

  const finish = useCallback(
    async (code: string, state: string) => {
      const forget = () =>
        setParams(
          (prev) => {
            const next = new URLSearchParams(prev);
            next.delete('code');
            next.delete('state');
            return next;
          },
          { replace: true },
        );
      try {
        await complete({ code, state });
      } catch (err) {
        // A 422 means the code or the state is spent for good. Anything else may pass, and the
        // backend keeps the registration for it, so the address stays as it is for a reload.
        if ((err as { status?: unknown }).status === 422) forget();
        return;
      }
      forget();
      // The checklist moves on from the step's verification, as after a save by hand.
      await verifyStep('forge_connection').catch(() => undefined);
    },
    [complete, setParams, verifyStep],
  );

  useEffect(() => {
    if (!admin || !code || !state || handedIn.has(state)) return;
    handedIn.add(state);
    void finish(code, state);
  }, [admin, code, state, finish]);

  if (isPending) {
    return (
      <Alert variant="info" role="status">
        <LoaderCircleIcon className="oas:animate-spin" aria-hidden />
        <AlertTitle>Finishing the GitHub App</AlertTitle>
        <AlertDescription>OakAssistant is fetching the App ID and the key from GitHub.</AlertDescription>
      </Alert>
    );
  }
  if (!error) return null;
  return (
    <Stack gap="sm">
      <BackendErrorAlert title="Could not finish the GitHub App" error={error} />
      {code && state ? (
        <div>
          <Button type="button" variant="outline" onClick={() => void finish(code, state)}>
            <RefreshCwIcon aria-hidden />
            Try again
          </Button>
        </div>
      ) : null}
    </Stack>
  );
}
