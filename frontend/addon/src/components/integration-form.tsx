import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  Checkbox,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  InlineCode,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  SubmitButton,
} from '@oakestra/ui';
import { TriangleAlertIcon } from 'lucide-react';
import { useState } from 'react';

import { type Integration, type IntegrationAuth, type IntegrationInput, type IntegrationKind, useSaveIntegration } from '../api';
import { errorFor, formLevelError } from '../lib';
import { BackendErrorAlert } from './backend-error';

export const KIND_LABELS: Record<IntegrationKind, string> = {
  http: 'HTTP service',
  slack: 'Slack',
  mattermost: 'Mattermost',
  discord: 'Discord',
};

const AUTH_LABELS: Record<IntegrationAuth, string> = {
  none: 'None',
  bearer: 'Bearer token',
  basic: 'Basic (user name and password)',
  header: 'Custom header',
};

const WEBHOOK_EXAMPLES: Record<Exclude<IntegrationKind, 'http'>, string> = {
  slack: 'https://hooks.slack.com/services/T000/B000/XXXX',
  mattermost: 'https://chat.example.com/hooks/xxxxxxxx',
  discord: 'https://discord.com/api/webhooks/123/xxxx',
};

/** The part of an address a stored secret is tied to; the backend asks for the secret again when it changes. */
function originOf(address: string): string {
  try {
    return new URL(address).origin;
  } catch {
    return address.trim();
  }
}

/**
 * Create or edit an integration. The kind is chosen once; the fields follow it. A chat service is
 * only a webhook URL, which is the credential and so entered as the secret (the address shown is
 * derived from it by the backend).
 */
export function IntegrationForm({
  integration,
  idPrefix = 'integration',
  onSaved,
  onCancel,
}: {
  integration?: Integration;
  idPrefix?: string;
  onSaved: (integration: Integration) => void;
  onCancel: () => void;
}) {
  const [kind, setKind] = useState<IntegrationKind>(integration?.kind ?? 'http');
  const [name, setName] = useState(integration?.name ?? '');
  const [baseUrl, setBaseUrl] = useState(integration?.base_url ?? '');
  const [auth, setAuth] = useState<IntegrationAuth>(integration?.auth ?? 'none');
  const [username, setUsername] = useState(integration?.username ?? '');
  const [headerName, setHeaderName] = useState(integration?.header_name ?? '');
  const [secret, setSecret] = useState('');
  const [allowPrivate, setAllowPrivate] = useState(integration?.allow_private_network ?? false);
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const save = useSaveIntegration();
  const chat = kind !== 'http';
  // Slack and Discord are only ever on the Internet; a Mattermost is often self-hosted inside the network.
  const canAllowPrivate = kind === 'http' || kind === 'mattermost';
  const id = (field: string) => `${idPrefix}-${field}`;
  const error = (field: string) => (localError?.field === field ? localError.message : errorFor(save.error, field));

  // A stored secret only stays valid for the address and authentication it was entered for.
  const secretStale =
    !!integration?.has_secret &&
    !chat &&
    (originOf(baseUrl) !== originOf(integration.base_url) || (auth !== integration.auth && auth !== 'none'));
  const needsSecret = chat ? !integration?.has_secret : auth !== 'none' && (!integration?.has_secret || secretStale);

  function clearError(field: string) {
    if (localError?.field === field) setLocalError(undefined);
    if (errorFor(save.error, field)) save.reset();
  }

  function fail(field: string, message: string) {
    setLocalError({ field, message });
    document.getElementById(id(field))?.focus();
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    if (!name.trim()) return fail('name', 'Enter a name. Workflows use it to refer to the integration.');
    if (!chat && !/^https?:\/\/\S+$/.test(baseUrl.trim())) {
      return fail('base_url', 'Enter the address, starting with http:// or https://, for example https://api.example.com/v1');
    }
    if (needsSecret && !secret.trim()) {
      return fail('secret', chat ? 'Enter the webhook URL.' : `Enter the ${auth === 'basic' ? 'password' : 'secret'} for this authentication.`);
    }
    const typed = secret.trim() ? { secret: secret.trim() } : {};
    let input: IntegrationInput;
    if (chat) {
      input = { name: name.trim(), kind, ...(canAllowPrivate ? { allow_private_network: allowPrivate } : {}), ...typed };
    } else {
      input = {
        name: name.trim(),
        kind,
        base_url: baseUrl.trim(),
        auth,
        username: auth === 'basic' ? username.trim() : '',
        header_name: auth === 'header' ? headerName.trim() : '',
        allow_private_network: allowPrivate,
        ...(auth === 'none' ? {} : typed),
      };
    }
    try {
      onSaved(await save.mutateAsync({ id: integration?.id, input }));
    } catch {
      // Shown from save.error below.
    }
  }

  const secretLabel = chat ? 'Webhook URL' : auth === 'basic' ? 'Password' : auth === 'header' ? 'Header value' : 'Token';

  return (
    <form onSubmit={(event) => void submit(event)} noValidate className="oas:space-y-4">
      <FieldGroup className="oas:gap-4">
        <BackendErrorAlert
          title="Could not save the integration"
          error={formLevelError(save.error, 'name', 'kind', 'base_url', 'auth', 'username', 'header_name', 'secret')}
        />
        <Field data-invalid={!!error('kind')}>
          <FieldLabel htmlFor={id('kind')}>Type</FieldLabel>
          <Select
            value={kind}
            onValueChange={(v) => {
              setKind(v as IntegrationKind);
              clearError('kind');
            }}
            disabled={!!integration}
          >
            <SelectTrigger id={id('kind')} className="oas:w-full" aria-invalid={!!error('kind')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {(Object.keys(KIND_LABELS) as IntegrationKind[]).map((k) => (
                <SelectItem key={k} value={k}>
                  {KIND_LABELS[k]}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <FieldDescription>
            {integration ? 'The type cannot be changed after the integration was created.' : 'Choose the kind of service. This cannot be changed later.'}
          </FieldDescription>
          <FieldError>{error('kind')}</FieldError>
        </Field>
        <Field data-invalid={!!error('name')}>
          <FieldLabel htmlFor={id('name')}>Name</FieldLabel>
          <Input
            id={id('name')}
            value={name}
            onChange={(e) => {
              setName(e.target.value);
              clearError('name');
            }}
            autoComplete="off"
            spellCheck={false}
            placeholder={chat ? 'team-chat' : 'ticket-system'}
            aria-invalid={!!error('name')}
            aria-describedby={id('name-hint')}
          />
          <FieldDescription id={id('name-hint')}>
            Letters, digits, dots, hyphens and underscores. Workflows use this name, so a name in use by a workflow cannot be changed.
          </FieldDescription>
          <FieldError>{error('name')}</FieldError>
        </Field>
        {chat ? (
          <Field data-invalid={!!error('secret')}>
            <FieldLabel htmlFor={id('secret')}>{secretLabel}</FieldLabel>
            <Input
              id={id('secret')}
              type="password"
              value={secret}
              onChange={(e) => {
                setSecret(e.target.value);
                clearError('secret');
              }}
              autoComplete="new-password"
              spellCheck={false}
              placeholder={integration?.has_secret ? 'Leave empty to keep the stored webhook' : WEBHOOK_EXAMPLES[kind]}
              aria-invalid={!!error('secret')}
              aria-describedby={id('secret-hint')}
            />
            <FieldDescription id={id('secret-hint')}>
              The incoming webhook of your {KIND_LABELS[kind]} channel. The URL itself is the credential, so it is stored encrypted and never shown
              again.
              {integration ? ` The address ${integration.base_url} is taken from it.` : ''}
            </FieldDescription>
            <FieldError>{error('secret')}</FieldError>
          </Field>
        ) : (
          <>
            <Field data-invalid={!!error('base_url')}>
              <FieldLabel htmlFor={id('base_url')}>Base URL</FieldLabel>
              <Input
                id={id('base_url')}
                value={baseUrl}
                onChange={(e) => {
                  setBaseUrl(e.target.value);
                  clearError('base_url');
                }}
                autoComplete="off"
                spellCheck={false}
                placeholder="https://api.example.com/v1"
                aria-invalid={!!error('base_url')}
              />
              <FieldDescription>Requests can only go to this address and below it.</FieldDescription>
              <FieldError>{error('base_url')}</FieldError>
            </Field>
            <Field data-invalid={!!error('auth')}>
              <FieldLabel htmlFor={id('auth')}>Authentication</FieldLabel>
              <Select
                value={auth}
                onValueChange={(v) => {
                  setAuth(v as IntegrationAuth);
                  clearError('auth');
                }}
              >
                <SelectTrigger id={id('auth')} className="oas:w-full" aria-invalid={!!error('auth')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {(Object.keys(AUTH_LABELS) as IntegrationAuth[]).map((a) => (
                    <SelectItem key={a} value={a}>
                      {AUTH_LABELS[a]}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <FieldError>{error('auth')}</FieldError>
            </Field>
            {auth === 'basic' ? (
              <Field data-invalid={!!error('username')}>
                <FieldLabel htmlFor={id('username')}>User name</FieldLabel>
                <Input
                  id={id('username')}
                  value={username}
                  onChange={(e) => {
                    setUsername(e.target.value);
                    clearError('username');
                  }}
                  autoComplete="off"
                  aria-invalid={!!error('username')}
                />
                <FieldError>{error('username')}</FieldError>
              </Field>
            ) : null}
            {auth === 'header' ? (
              <Field data-invalid={!!error('header_name')}>
                <FieldLabel htmlFor={id('header_name')}>Header name</FieldLabel>
                <Input
                  id={id('header_name')}
                  value={headerName}
                  onChange={(e) => {
                    setHeaderName(e.target.value);
                    clearError('header_name');
                  }}
                  autoComplete="off"
                  spellCheck={false}
                  placeholder="X-API-Key"
                  aria-invalid={!!error('header_name')}
                />
                <FieldError>{error('header_name')}</FieldError>
              </Field>
            ) : null}
            {auth !== 'none' ? (
              <Field data-invalid={!!error('secret')}>
                <FieldLabel htmlFor={id('secret')}>{secretLabel}</FieldLabel>
                <Input
                  id={id('secret')}
                  type="password"
                  value={secret}
                  onChange={(e) => {
                    setSecret(e.target.value);
                    clearError('secret');
                  }}
                  autoComplete="new-password"
                  spellCheck={false}
                  placeholder={integration?.has_secret && !secretStale ? 'Leave empty to keep the stored secret' : undefined}
                  aria-invalid={!!error('secret')}
                  aria-describedby={id('secret-hint')}
                />
                <FieldDescription id={id('secret-hint')}>
                  {secretStale
                    ? 'The address or the authentication changed, so the stored secret is no longer used. Enter it again.'
                    : integration?.has_secret
                      ? 'Stored encrypted and never shown. Leave empty to keep it. It has to be entered again when the address (scheme, host or port) or the authentication type changes.'
                      : 'Stored encrypted and never shown again.'}
                </FieldDescription>
                <FieldError>{error('secret')}</FieldError>
              </Field>
            ) : null}
          </>
        )}
        {canAllowPrivate ? (
          <>
            <Field orientation="horizontal" data-invalid={!!error('allow_private_network')}>
              <Checkbox
                id={id('allow_private_network')}
                checked={allowPrivate}
                onCheckedChange={(on) => setAllowPrivate(on === true)}
                className="oas:mt-0.5"
              />
              <div className="oas:space-y-1">
                <FieldLabel htmlFor={id('allow_private_network')}>Allow private network addresses</FieldLabel>
                <FieldDescription>
                  Off by default: private and loopback addresses (such as <InlineCode>10.0.0.5</InlineCode> or{' '}
                  <InlineCode>localhost</InlineCode>) are refused. Link-local and cloud metadata addresses are refused either way.
                </FieldDescription>
              </div>
            </Field>
            {allowPrivate ? (
              <Alert>
                <TriangleAlertIcon aria-hidden />
                <AlertTitle>Reaches into your network</AlertTitle>
                <AlertDescription>
                  Workflows will be able to send requests to services inside your network through this integration, including ones that were never
                  meant to be reachable from a workflow. Turn this on only for a service you trust workflows with.
                </AlertDescription>
              </Alert>
            ) : null}
          </>
        ) : null}
      </FieldGroup>
      <div className="oas:flex oas:gap-2">
        <SubmitButton pending={save.isPending} pendingLabel="Saving...">
          Save
        </SubmitButton>
        <Button type="button" variant="outline" onClick={onCancel} disabled={save.isPending}>
          Cancel
        </Button>
      </div>
    </form>
  );
}
