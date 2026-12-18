import {
  Button,
  cn,
  DialogFooter,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  focusRingClassName,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Skeleton,
  SubmitButton,
  Textarea,
} from '@oakestra/ui';
import { useRef, useState } from 'react';

import { type Connection, type Platform, usePlatforms, useSaveConnection } from '../api';
import { errorFor, formLevelError, readFileText } from '../lib';
import { uiFor } from '../platforms/ui';
import { type Wording } from '../platforms/wording';
import { BackendErrorAlert } from './backend-error';

const capitalize = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/**
 * The fields of an account, drawn from the backend's description of its platform. Used by the
 * first-start checklist and the Integrations page. A stored secret is never sent back by the
 * backend, so editing leaves the secret field empty and an empty one keeps the stored secret.
 */
export function ConnectionForm({
  connection,
  kind,
  idPrefix,
  submitLabel = 'Save',
  onSaved,
  onCancel,
}: {
  connection?: Connection;
  /** The platform to start on when adding; an edit keeps the account's own. */
  kind?: string;
  idPrefix: string;
  submitLabel?: string;
  /** Called after the save; the button keeps spinning until the returned promise settles. */
  onSaved: (connection: Connection) => void | Promise<unknown>;
  /** Given inside a dialog, which then gets the dialog's footer with Cancel next to the submit button. */
  onCancel?: () => void;
}) {
  const platforms = usePlatforms();
  const [picked, setPicked] = useState<string>();
  if (platforms.isPending) return <Skeleton className="oas:h-40 oas:w-full" />;
  if (platforms.isError) return <BackendErrorAlert title="Could not load the platforms" error={platforms.error} />;
  const kinds = platforms.data;
  const wanted = connection?.kind ?? picked ?? kind;
  const platform = kinds.find((p) => p.kind === wanted) ?? kinds[0];
  if (!platform) return <BackendErrorAlert title="No platform is available" error="The backend offers no platform to connect to." />;
  const pickable = !connection && kinds.length > 1;
  return (
    <div className="oas:space-y-4">
      {pickable ? (
        <Field>
          <FieldLabel htmlFor={`${idPrefix}-kind`}>Platform</FieldLabel>
          <Select value={platform.kind} onValueChange={setPicked}>
            <SelectTrigger id={`${idPrefix}-kind`} className="oas:w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {kinds.map((p) => (
                <SelectItem key={p.kind} value={p.kind}>
                  {p.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
      ) : null}
      {/* Keyed by kind so that switching the platform starts its form from scratch. */}
      <PlatformFields
        key={platform.kind}
        platform={platform}
        connection={connection}
        idPrefix={idPrefix}
        submitLabel={submitLabel}
        onSaved={onSaved}
        onCancel={onCancel}
      />
    </div>
  );
}

function PlatformFields({
  platform,
  connection,
  idPrefix,
  submitLabel,
  onSaved,
  onCancel,
}: {
  platform: Platform;
  connection?: Connection;
  idPrefix: string;
  submitLabel: string;
  onSaved: (connection: Connection) => void | Promise<unknown>;
  onCancel?: () => void;
}) {
  const extras = uiFor(platform.kind);
  const secret = platform.secret;
  const [name, setName] = useState(connection?.name ?? capitalize(platform.identity));
  const [config, setConfig] = useState<Record<string, string>>(() =>
    Object.fromEntries(platform.fields.map((f) => [f.key, connection?.config[f.key] ?? ''])),
  );
  const [baseUrl, setBaseUrl] = useState(connection?.base_url ?? '');
  const [handle, setHandle] = useState(connection?.handle ?? '');
  const [secretText, setSecretText] = useState('');
  const [fileName, setFileName] = useState('');
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const [busy, setBusy] = useState(false);
  const save = useSaveConnection();
  const fileInput = useRef<HTMLInputElement>(null);
  const id = (field: string) => `${idPrefix}-${field}`;
  const error = (field: string) => (localError?.field === field ? localError.message : errorFor(save.error, field));
  const fieldKeys = ['name', 'base_url', 'handle', secret.key, ...platform.fields.map((f) => f.key)];
  const hasDefaultAddress = platform.default_base_url !== '';
  const wording: Wording = { name: platform.name, identity: platform.identity };

  async function pickFile(file: File | undefined) {
    if (!file) return;
    try {
      const text = await readFileText(file);
      setSecretText(text);
      setFileName(file.name);
      setLocalError(undefined);
    } catch {
      setLocalError({ field: secret.key, message: 'That file could not be read. Paste its content below instead.' });
    }
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    const trimmedSecret = secretText.trim();
    if (!name.trim()) return fail('name', `Enter a name, for example "${capitalize(platform.identity)}".`);
    for (const field of platform.fields) {
      if (field.required && !config[field.key]?.trim()) return fail(field.key, `Enter the ${field.label}.`);
    }
    if (secret.required && !connection?.has_secret && !trimmedSecret) {
      return fail(secret.key, secret.multiline ? `Add the ${secret.label.toLowerCase()} file.` : `Enter the ${secret.label.toLowerCase()}.`);
    }
    const problem = trimmedSecret ? extras?.validateSecret?.(trimmedSecret) : undefined;
    if (problem) return fail(secret.key, problem);
    setBusy(true);
    try {
      const saved = await save.mutateAsync({
        id: connection?.id,
        kind: platform.kind,
        input: {
          name: name.trim(),
          config: Object.fromEntries(platform.fields.map((f) => [f.key, (config[f.key] ?? '').trim()])),
          ...(platform.handle ? { handle: handle.trim() } : {}),
          ...(baseUrl.trim() ? { base_url: baseUrl.trim() } : {}),
          ...(trimmedSecret ? { secret: trimmedSecret } : {}),
        },
      });
      // The secret is not needed in the browser any more; an empty field keeps the stored one.
      setSecretText('');
      setFileName('');
      if (fileInput.current) fileInput.current.value = '';
      await onSaved(saved);
    } catch {
      // The failed save is on save.error and shown below; a failure in onSaved belongs to the caller.
    } finally {
      setBusy(false);
    }
  }

  function fail(field: string, message: string) {
    setLocalError({ field, message });
    document.getElementById(id(field))?.focus();
  }

  const baseUrlField = (
    <Field className={hasDefaultAddress ? 'oas:mt-3' : undefined} data-invalid={!!error('base_url')}>
      <FieldLabel htmlFor={id('base_url')}>Address</FieldLabel>
      <Input
        id={id('base_url')}
        value={baseUrl}
        onChange={(e) => setBaseUrl(e.target.value)}
        placeholder={platform.default_base_url || undefined}
        autoComplete="off"
        aria-invalid={!!error('base_url')}
        aria-describedby={id('base_url-hint')}
      />
      {platform.base_url_help ? <FieldDescription id={id('base_url-hint')}>{platform.base_url_help}</FieldDescription> : null}
      <FieldError>{error('base_url')}</FieldError>
    </Field>
  );

  return (
    <form onSubmit={(event) => void submit(event)} noValidate className="oas:space-y-4">
      <FieldGroup className="oas:gap-4">
        <BackendErrorAlert title="Could not save the account" error={formLevelError(save.error, ...fieldKeys)} />
        <Field data-invalid={!!error('name')}>
          <FieldLabel htmlFor={id('name')}>Name</FieldLabel>
          <Input
            id={id('name')}
            value={name}
            onChange={(e) => setName(e.target.value)}
            autoComplete="off"
            aria-invalid={!!error('name')}
            aria-describedby={id('name-hint')}
          />
          <FieldDescription id={id('name-hint')}>Only a label for you, so you can tell several accounts apart.</FieldDescription>
          <FieldError>{error('name')}</FieldError>
        </Field>
        {platform.fields.map((field) => (
          <Field key={field.key} data-invalid={!!error(field.key)}>
            <FieldLabel htmlFor={id(field.key)}>{field.label}</FieldLabel>
            <Input
              id={id(field.key)}
              value={config[field.key] ?? ''}
              onChange={(e) => setConfig((prev) => ({ ...prev, [field.key]: e.target.value }))}
              maxLength={field.max_len || undefined}
              autoComplete="off"
              aria-invalid={!!error(field.key)}
              aria-describedby={field.help ? id(`${field.key}-hint`) : undefined}
            />
            {field.help ? <FieldDescription id={id(`${field.key}-hint`)}>{field.help}</FieldDescription> : null}
            <FieldError>{error(field.key)}</FieldError>
          </Field>
        ))}
        {secret.multiline ? (
          <Field data-invalid={!!error(secret.key)}>
            <FieldLabel htmlFor={id(`${secret.key}_file`)}>{secret.label}</FieldLabel>
            <Input
              id={id(`${secret.key}_file`)}
              ref={fileInput}
              type="file"
              accept=".pem,text/plain"
              onChange={(e) => void pickFile(e.target.files?.[0])}
              aria-describedby={id(`${secret.key}-hint`)}
            />
            <FieldDescription id={id(`${secret.key}-hint`)}>
              {connection?.has_secret ? `A ${secret.label.toLowerCase()} is stored already. Choose a new file only to replace it.` : secret.help}
              {fileName ? ` Loaded ${fileName}.` : ''}
            </FieldDescription>
            <FieldLabel htmlFor={id(secret.key)} className="oas:mt-2 oas:font-normal">
              Or paste the content of the file
            </FieldLabel>
            <Textarea
              id={id(secret.key)}
              value={secretText}
              onChange={(e) => {
                setSecretText(e.target.value);
                setFileName('');
              }}
              rows={4}
              spellCheck={false}
              autoComplete="off"
              className="oas:font-mono oas:text-xs"
              aria-invalid={!!error(secret.key)}
            />
            <FieldError>{error(secret.key)}</FieldError>
          </Field>
        ) : (
          <Field data-invalid={!!error(secret.key)}>
            <FieldLabel htmlFor={id(secret.key)}>{secret.label}</FieldLabel>
            <Input
              id={id(secret.key)}
              type="password"
              value={secretText}
              onChange={(e) => setSecretText(e.target.value)}
              maxLength={secret.max_len || undefined}
              spellCheck={false}
              autoComplete="off"
              aria-invalid={!!error(secret.key)}
              aria-describedby={id(`${secret.key}-hint`)}
            />
            <FieldDescription id={id(`${secret.key}-hint`)}>
              {connection?.has_secret ? `A ${secret.label.toLowerCase()} is stored already. Leave this empty to keep it.` : secret.help}
            </FieldDescription>
            <FieldError>{error(secret.key)}</FieldError>
          </Field>
        )}
        {platform.handle ? <HandleField id={id('handle')} value={handle} onChange={setHandle} error={error('handle')} wording={wording} /> : null}
        {hasDefaultAddress ? (
          <details
            className="oas:text-sm"
            // A base_url error must not hide in a closed section.
            open={(!!connection && baseUrl !== '' && baseUrl !== platform.default_base_url) || !!error('base_url')}
          >
            <summary className={cn('oas:w-fit oas:cursor-pointer oas:rounded-sm oas:font-medium', focusRingClassName)}>
              {extras?.baseUrlSummary ?? `Not using the usual ${platform.name} address?`}
            </summary>
            {baseUrlField}
          </details>
        ) : (
          baseUrlField
        )}
      </FieldGroup>
      {onCancel ? (
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onCancel} disabled={busy}>
            Cancel
          </Button>
          <SubmitButton pending={busy} pendingLabel="Saving and checking...">
            {submitLabel}
          </SubmitButton>
        </DialogFooter>
      ) : (
        <SubmitButton pending={busy} pendingLabel="Saving and checking...">
          {submitLabel}
        </SubmitButton>
      )}
    </form>
  );
}

/**
 * The optional login that stands in for the assistant's bot. Where a forge lets nobody request
 * a review from an app, people request (or mention) this account instead.
 */
export function HandleField({
  id,
  value,
  onChange,
  error,
  placeholder = 'OakAssistant',
  wording,
}: {
  id: string;
  value: string;
  onChange: (value: string) => void;
  error?: string;
  placeholder?: string;
  wording: Wording;
}) {
  return (
    <Field data-invalid={!!error}>
      <FieldLabel htmlFor={id}>Reviewer login (optional)</FieldLabel>
      <Input
        id={id}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        autoComplete="off"
        spellCheck={false}
        placeholder={placeholder}
        className="oas:max-w-xs"
        aria-invalid={!!error}
        aria-describedby={`${id}-hint`}
      />
      <FieldDescription id={`${id}-hint`}>
        The login of a normal {wording.name} account people can request as a reviewer, or mention with "@name review", to reach the assistant. A
        review cannot be requested from the assistant itself, so this account stands in for it. Give it read access to the repositories.
        OakAssistant only stores the name and never signs in as the account. Use an account made for this, never a person's: after each review
        OakAssistant takes this account's review request off the pull request. Leave empty if you have none.
      </FieldDescription>
      <FieldError>{error}</FieldError>
    </Field>
  );
}
