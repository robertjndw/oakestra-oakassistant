import { Alert, AlertDescription, AlertTitle, Button, ConfirmDialog, CopyButton, Field, FieldError, FieldLabel, InlineCode, Input, SectionCard, StatusBadge } from '@oakestra/ui';
import { CircleAlertIcon, KeyRoundIcon } from 'lucide-react';
import { useState } from 'react';

import { type TriggerInfo, useSetTriggerSecret, useWorkflowCatalog, type Workflow } from '../api';
import { errorFor, formatRelative, formatTime } from '../lib';
import { curlExample, formatInZone, generateSecret } from '../workflows/secret';
import { BackendErrorAlert } from './backend-error';

/** The trigger of the definition that a server-side key names: its id, else its event and place. */
export function definitionTrigger(workflow: Workflow, key: string) {
  return workflow.definition.triggers.find((t, i) => (t.id || `${t.event}#${i}`) === key);
}

const NO_URL = "The server does not know the address it is reachable at. Set OAS_WEBHOOK_URL (or OAS_PUBLIC_URL) and the address shows here; the path is /hooks/<address>.";

/**
 * The secret, once. It lives in this component's state only: it is never put in a query, a mutation,
 * the URL or storage, and is gone when the card closes it or the page is left.
 */
function Revealed({ secret, onDone }: { secret: string; onDone: () => void }) {
  return (
    <Alert variant="warning" role="alert">
      <KeyRoundIcon aria-hidden />
      <AlertTitle>Copy this secret now</AlertTitle>
      <AlertDescription>
        <p>It is shown only this once and cannot be shown again. If you lose it, generate a new one.</p>
        <div className="oas:mt-2 oas:flex oas:flex-wrap oas:items-center oas:gap-2">
          <InlineCode className="oas:break-all" data-testid="revealed-secret">
            {secret}
          </InlineCode>
          <CopyButton value={secret} label="Copy secret" size="icon-xs" />
        </div>
        <div className="oas:mt-3">
          <Button size="sm" variant="outline" onClick={onDone}>
            I have copied it
          </Button>
        </div>
      </AlertDescription>
    </Alert>
  );
}

function WebhookSecret({ workflow, trigger, admin }: { workflow: Workflow; trigger: TriggerInfo; admin: boolean }) {
  const setSecret = useSetTriggerSecret();
  const [revealed, setRevealed] = useState<string>();
  const [own, setOwn] = useState<string>();
  const [confirm, setConfirm] = useState<'generate' | 'own'>();
  const min = trigger.min_secret ?? 32;

  const apply = async (secret: string, show: boolean) => {
    if (await setSecret.set(workflow.id, trigger.key, secret)) {
      setRevealed(show ? secret : undefined);
      setOwn(undefined);
    }
  };
  const generate = () => void apply(generateSecret(min), true);
  const ask = (what: 'generate' | 'own') => (trigger.has_secret ? setConfirm(what) : what === 'generate' ? generate() : setOwn(''));
  const error = errorFor(setSecret.error, 'secret');

  return (
    <div className="oas:space-y-3">
      {trigger.has_secret ? (
        <p className="oas:text-sm">
          <StatusBadge tone="success">Secret set</StatusBadge> <span className="oas:text-muted-foreground">It cannot be read back.</span>
        </p>
      ) : (
        <Alert variant="warning">
          <CircleAlertIcon aria-hidden />
          <AlertTitle>No secret is set, so every call is refused</AlertTitle>
          <AlertDescription>The address answers as if it did not exist until a secret is set.</AlertDescription>
        </Alert>
      )}
      {revealed ? <Revealed secret={revealed} onDone={() => setRevealed(undefined)} /> : null}
      {admin ? (
        <>
          <div className="oas:flex oas:flex-wrap oas:gap-2">
            <Button size="sm" variant="outline" loading={setSecret.pending && own === undefined} onClick={() => ask('generate')}>
              {trigger.has_secret ? 'Generate a new secret' : 'Generate secret'}
            </Button>
            <Button size="sm" variant="outline" onClick={() => ask('own')}>
              Set your own
            </Button>
          </div>
          {own !== undefined ? (
            <form
              className="oas:space-y-2"
              onSubmit={(e) => {
                e.preventDefault();
                void apply(own, false);
              }}
            >
              <Field data-invalid={!!error}>
                <FieldLabel htmlFor={`secret-${trigger.key}`}>Your secret</FieldLabel>
                <Input id={`secret-${trigger.key}`} type="password" autoComplete="off" value={own} onChange={(e) => setOwn(e.target.value)} aria-invalid={!!error} />
                <p className="oas:text-xs oas:text-muted-foreground">At least {min} characters. The sender uses it as a Bearer token or to sign the body.</p>
                <FieldError>{error}</FieldError>
              </Field>
              <div className="oas:flex oas:gap-2">
                <Button size="sm" type="submit" loading={setSecret.pending}>
                  Set secret
                </Button>
                <Button size="sm" type="button" variant="ghost" onClick={() => setOwn(undefined)}>
                  Cancel
                </Button>
              </div>
            </form>
          ) : null}
          {setSecret.error && !error ? <BackendErrorAlert title="Could not set the secret" error={setSecret.error} /> : null}
          <ConfirmDialog
            open={confirm !== undefined}
            onOpenChange={(open) => !open && setConfirm(undefined)}
            title="Replace the secret?"
            description="Everything that calls this address with the old secret is refused from now on, until it is given the new one."
            confirmLabel="Replace"
            destructive
            onConfirm={() => {
              const what = confirm;
              setConfirm(undefined);
              if (what === 'generate') generate();
              else setOwn('');
            }}
          />
        </>
      ) : null}
    </div>
  );
}

function Webhook({ workflow, trigger, admin }: { workflow: Workflow; trigger: TriggerInfo; admin: boolean }) {
  return (
    <div className="oas:space-y-3">
      {trigger.url ? (
        <div className="oas:space-y-1">
          <span className="oas:text-sm oas:font-medium">Address</span>
          <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-2">
            <InlineCode className="oas:break-all">POST {trigger.url}</InlineCode>
            <CopyButton value={trigger.url} label="Copy address" size="icon-xs" />
          </div>
        </div>
      ) : (
        <p className="oas:text-sm oas:text-muted-foreground">{NO_URL}</p>
      )}
      <WebhookSecret workflow={workflow} trigger={trigger} admin={admin} />
      {trigger.url ? (
        <div className="oas:space-y-1">
          <span className="oas:text-sm oas:font-medium">Try it</span>
          <pre className="oas:overflow-auto oas:rounded-md oas:bg-muted oas:p-2 oas:text-xs" aria-label="curl example">
            {curlExample(trigger.url)}
          </pre>
          <p className="oas:text-xs oas:text-muted-foreground">Replace YOUR_SECRET with the secret. A body signed with it in X-Hub-Signature-256 works too.</p>
        </div>
      ) : null}
    </div>
  );
}

function Schedule({ workflow, trigger }: { workflow: Workflow; trigger: TriggerInfo }) {
  const declared = definitionTrigger(workflow, trigger.key)?.with?.timezone;
  const zone = typeof declared === 'string' && declared !== '' ? declared : 'UTC';
  const mine = trigger.next_due_at === undefined ? undefined : formatTime(trigger.next_due_at);
  const there = trigger.next_due_at === undefined ? undefined : formatInZone(trigger.next_due_at, zone);
  return (
    <p className="oas:text-sm">
      {trigger.next_due_at === undefined ? (
        <span className="oas:text-muted-foreground">No run is due: the workflow is switched off.</span>
      ) : (
        <>
          Next run <strong>{there ?? mine}</strong> {there ? `(${zone})` : ''}
          {there && mine && there !== mine ? <span className="oas:text-muted-foreground"> - for you {mine}</span> : null}
        </>
      )}
    </p>
  );
}

/** What a workflow without an item is started by: each trigger with its address, secret or next due time, and how it last went. */
export function TriggersCard({ workflow, admin }: { workflow: Workflow; admin: boolean }) {
  const triggers = workflow.triggers ?? [];
  const catalog = useWorkflowCatalog();
  const titleOf = (event: string) => catalog.data?.events.find((e) => e.name === event)?.title ?? event;
  if (triggers.length === 0) return null;
  return (
    <SectionCard title="Triggers" description="These start runs from outside the forge, so a run has no issue or pull request.">
      <ul aria-label="Triggers" className="oas:divide-y">
        {triggers.map((t) => (
          <li key={t.key} className="oas:space-y-3 oas:py-3 oas:first:pt-0 oas:last:pb-0">
            <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-2">
              <span className="oas:text-sm oas:font-medium">{titleOf(t.event)}</span>
              <InlineCode>{t.key}</InlineCode>
            </div>
            {t.event === 'webhook.received' ? <Webhook workflow={workflow} trigger={t} admin={admin} /> : null}
            {t.event === 'schedule.due' ? <Schedule workflow={workflow} trigger={t} /> : null}
            {t.event === 'manual.started' ? <p className="oas:text-sm oas:text-muted-foreground">Started by hand with Run now.</p> : null}
            <p className="oas:text-sm oas:text-muted-foreground">{t.last_fired_at === undefined ? 'Never fired.' : `Last fired ${formatRelative(t.last_fired_at)}.`}</p>
            {t.last_error ? (
              <Alert variant="destructive">
                <CircleAlertIcon aria-hidden />
                <AlertTitle>The last attempt failed</AlertTitle>
                <AlertDescription>{t.last_error}</AlertDescription>
              </Alert>
            ) : null}
          </li>
        ))}
      </ul>
    </SectionCard>
  );
}
