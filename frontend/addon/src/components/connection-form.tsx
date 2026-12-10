import { Button, Field, FieldDescription, FieldError, FieldGroup, FieldLabel, Input, Textarea } from '@oakestra/ui';
import { LoaderCircleIcon } from 'lucide-react';
import { useRef, useState } from 'react';

import { type Connection, useSaveConnection } from '../api';
import { errorFor, formLevelError, readFileText } from '../lib';
import { BackendErrorAlert } from './backend-error';

const looksLikeKey = (text: string) => /-----BEGIN [A-Z ]*PRIVATE KEY-----/.test(text);

/**
 * The fields of a GitHub App connection, used by the first-start checklist and the Connections
 * page. A stored private key is never sent back by the backend, so editing leaves the key field
 * empty and an empty key keeps the stored one.
 */
export function ConnectionForm({
  connection,
  idPrefix,
  submitLabel = 'Save',
  onSaved,
  onCancel,
}: {
  connection?: Connection;
  idPrefix: string;
  submitLabel?: string;
  /** Called after the save; the button keeps spinning until the returned promise settles. */
  onSaved: (connection: Connection) => void | Promise<unknown>;
  onCancel?: () => void;
}) {
  const [name, setName] = useState(connection?.name ?? 'GitHub App');
  const [appId, setAppId] = useState(connection?.app_id ?? '');
  const [baseUrl, setBaseUrl] = useState(connection?.base_url ?? '');
  const [key, setKey] = useState('');
  const [fileName, setFileName] = useState('');
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const [busy, setBusy] = useState(false);
  const save = useSaveConnection();
  const fileInput = useRef<HTMLInputElement>(null);
  const id = (field: string) => `${idPrefix}-${field}`;
  const error = (field: string) =>
    localError?.field === field ? localError.message : errorFor(save.error, field);

  async function pickFile(file: File | undefined) {
    if (!file) return;
    try {
      const text = await readFileText(file);
      setKey(text);
      setFileName(file.name);
      setLocalError(undefined);
    } catch {
      setLocalError({ field: 'private_key', message: 'That file could not be read. Paste its content below instead.' });
    }
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    const trimmedKey = key.trim();
    if (!name.trim()) return fail('name', 'Enter a name, for example "GitHub App".');
    if (!appId.trim()) return fail('app_id', 'Enter the App ID. It is a number shown at the top of the App\'s page on GitHub.');
    if (!connection && !trimmedKey) return fail('private_key', 'Add the private key file you downloaded from GitHub.');
    if (trimmedKey && !looksLikeKey(trimmedKey)) {
      return fail(
        'private_key',
        'This does not look like a private key. The file ends in .pem and starts with "-----BEGIN RSA PRIVATE KEY-----".',
      );
    }
    setBusy(true);
    try {
      const saved = await save.mutateAsync({
        id: connection?.id,
        input: {
          name: name.trim(),
          app_id: appId.trim(),
          ...(baseUrl.trim() ? { base_url: baseUrl.trim() } : {}),
          ...(trimmedKey ? { private_key: trimmedKey } : {}),
        },
      });
      // The key is not needed in the browser any more; an empty field keeps the stored one.
      setKey('');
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

  return (
    <form onSubmit={(event) => void submit(event)} noValidate className="oas:space-y-4">
      <FieldGroup className="oas:gap-4">
        <BackendErrorAlert
          title="Could not save the connection"
          error={formLevelError(save.error, 'name', 'app_id', 'base_url', 'private_key')}
        />
        <Field data-invalid={!!error('name')}>
          <FieldLabel htmlFor={id('name')}>Connection name</FieldLabel>
          <Input
            id={id('name')}
            value={name}
            onChange={(e) => setName(e.target.value)}
            autoComplete="off"
            aria-invalid={!!error('name')}
            aria-describedby={id('name-hint')}
          />
          <FieldDescription id={id('name-hint')}>Only a label for you, so you can tell several Apps apart.</FieldDescription>
          <FieldError>{error('name')}</FieldError>
        </Field>
        <Field data-invalid={!!error('app_id')}>
          <FieldLabel htmlFor={id('app_id')}>App ID</FieldLabel>
          <Input
            id={id('app_id')}
            value={appId}
            onChange={(e) => setAppId(e.target.value)}
            inputMode="numeric"
            autoComplete="off"
            placeholder="123456"
            aria-invalid={!!error('app_id')}
            aria-describedby={id('app_id-hint')}
          />
          <FieldDescription id={id('app_id-hint')}>
            On GitHub: Settings &gt; Developer settings &gt; GitHub Apps &gt; your app. The App ID is near the top, under "About".
          </FieldDescription>
          <FieldError>{error('app_id')}</FieldError>
        </Field>
        <Field data-invalid={!!error('private_key')}>
          <FieldLabel htmlFor={id('private_key_file')}>Private key</FieldLabel>
          <Input
            id={id('private_key_file')}
            ref={fileInput}
            type="file"
            accept=".pem,text/plain"
            onChange={(e) => void pickFile(e.target.files?.[0])}
            aria-describedby={id('private_key-hint')}
          />
          <FieldDescription id={id('private_key-hint')}>
            {connection
              ? 'A key is stored already. Choose a new file only to replace it.'
              : 'On the same GitHub App, open "Credentials" in the sidebar, switch to "Key pairs" and press "New key". Choose the .pem file that downloads. The file is read in your browser and sent to OakAssistant, which stores it encrypted.'}
            {fileName ? ` Loaded ${fileName}.` : ''}
          </FieldDescription>
          <FieldLabel htmlFor={id('private_key')} className="oas:mt-2 oas:font-normal">
            Or paste the content of the file
          </FieldLabel>
          <Textarea
            id={id('private_key')}
            value={key}
            onChange={(e) => {
              setKey(e.target.value);
              setFileName('');
            }}
            rows={4}
            spellCheck={false}
            autoComplete="off"
            className="oas:font-mono oas:text-xs"
            placeholder="-----BEGIN RSA PRIVATE KEY-----"
            aria-invalid={!!error('private_key')}
          />
          <FieldError>{error('private_key')}</FieldError>
        </Field>
        <details className="oas:text-sm" // A base_url error must not hide in a closed section.
        open={(!!connection && baseUrl !== '' && !baseUrl.startsWith('https://api.github.com')) || !!error('base_url')}>
          <summary className="oas:cursor-pointer oas:font-medium">Using GitHub Enterprise Server?</summary>
          <Field className="oas:mt-3" data-invalid={!!error('base_url')}>
            <FieldLabel htmlFor={id('base_url')}>API address</FieldLabel>
            <Input
              id={id('base_url')}
              value={baseUrl}
              onChange={(e) => setBaseUrl(e.target.value)}
              placeholder="https://api.github.com"
              autoComplete="off"
              aria-invalid={!!error('base_url')}
              aria-describedby={id('base_url-hint')}
            />
            <FieldDescription id={id('base_url-hint')}>
              Leave empty for github.com. For Enterprise Server use https://your-host/api/v3.
            </FieldDescription>
            <FieldError>{error('base_url')}</FieldError>
          </Field>
        </details>
      </FieldGroup>
      <div className="oas:flex oas:gap-2">
        <Button type="submit" disabled={busy}>
          {busy ? <LoaderCircleIcon className="oas:animate-spin" aria-hidden /> : null}
          {busy ? 'Saving and checking...' : submitLabel}
        </Button>
        {onCancel ? (
          <Button type="button" variant="outline" onClick={onCancel} disabled={busy}>
            Cancel
          </Button>
        ) : null}
      </div>
    </form>
  );
}
