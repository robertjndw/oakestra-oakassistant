import { Alert, AlertDescription, Button, Input, OptionSelect } from '@oakestra/ui';
import { Trash2Icon } from 'lucide-react';

import type { Json, Match } from '../../api/types';
import { eventOf, ITEMLESS_SOURCES } from '../catalog';
import { useDesigner } from '../context';
import { removeTrigger, updateTrigger } from '../model';
import { fieldProblem } from '../problems';
import { ConditionEditor } from './condition-editor';
import { FieldRow, ListRows, UnknownKeys } from './controls';
import { FieldsEditor } from './fields-editor';
import { InputControl } from './input-control';
import { ScheduleForm } from './schedule-form';

const KNOWN = ['id', 'event', 'command', 'on', 'from', 'once_per', 'with', 'if', 'early', 'of'];

function withKey(m: Match, key: string, value: unknown): Match {
  if (value === undefined) return Object.fromEntries(Object.entries(m).filter(([k]) => k !== key));
  return (key in m ? Object.fromEntries(Object.entries(m).map(([k, v]) => [k, k === key ? value : v])) : { ...m, [key]: value }) as Match;
}

export function TriggerInspector({ index }: { index: number }) {
  const { def, catalog, readOnly, actions, problems } = useDesigner();
  const trigger = def.triggers?.[index];
  if (!trigger) return null;
  const key = `triggers[${index}]`;
  const placed = problems.byNode.get(key);
  const event = eventOf(catalog, trigger.event);
  const set = (fn: (m: Match) => Match, edit?: string) => {
    const next = updateTrigger(def, index, fn);
    if (next) actions.change(next, edit);
  };
  const unknown = Object.keys(trigger).filter((k) => !KNOWN.includes(k));
  const withValues = (trigger.with ?? {});
  const itemless = event !== undefined && ITEMLESS_SOURCES.has(event.source ?? '');
  const setWith = (name: string, v: Json | undefined, edit?: string) =>
    set((m) => {
      const { [name]: _old, ...rest } = withValues;
      const next = v === undefined ? rest : { ...withValues, [name]: v };
      return withKey(m, 'with', Object.keys(next).length === 0 ? undefined : next);
    }, edit);
  return (
    <div className="oas:flex oas:flex-col oas:gap-4" key={key}>
      <p className="oas:text-sm oas:text-muted-foreground">{event?.description ?? (trigger.command ? 'Starts a run when a person writes this command in a comment.' : 'This server does not know this event.')}</p>
      {(placed ?? [])
        .filter((p) => p.field === '')
        .map((p, i) => (
          <Alert key={i} variant="destructive">
            <AlertDescription>{p.message}</AlertDescription>
          </Alert>
        ))}
      {trigger.command !== undefined ? (
        <FieldRow label="Command" htmlFor="trigger-command" description="Written as /oak <command> or @handle <command>." error={fieldProblem(placed, 'command')}>
          <Input id="trigger-command" value={trigger.command} readOnly={readOnly} onChange={(e) => set((m) => ({ ...m, command: e.target.value }), `command:${key}`)} />
        </FieldRow>
      ) : null}
      {trigger.command !== undefined || event?.item === 'any' ? (
        <FieldRow label="On" htmlFor="trigger-on">
          <OptionSelect
            id="trigger-on"
            disabled={readOnly}
            value={trigger.on ?? ''}
            emptyOption={{ label: 'Issues and pull requests' }}
            options={[
              { value: 'issue', label: 'Issues' },
              { value: 'pull', label: 'Pull requests' },
            ]}
            onValueChange={(v) => set((m) => withKey(m, 'on', v === '' ? undefined : v))}
          />
        </FieldRow>
      ) : null}
      {event?.source === 'webhook' ? (
        <Alert variant="info">
          <AlertDescription>
            A webhook has an address and a secret. Once this is saved they are shown on the workflow&apos;s Overview, where the secret is set. Until it is set, every call is refused.
          </AlertDescription>
        </Alert>
      ) : null}
      {event?.source === 'schedule' ? (
        <ScheduleForm
          cron={typeof withValues.cron === 'string' ? withValues.cron : ''}
          timezone={typeof withValues.timezone === 'string' ? withValues.timezone : ''}
          readOnly={readOnly}
          cronError={fieldProblem(placed, 'with.cron')}
          timezoneError={fieldProblem(placed, 'with.timezone')}
          onCron={(c) => setWith('cron', c, `cron:${key}`)}
          onTimezone={(z) => setWith('timezone', z === '' ? undefined : z, `timezone:${key}`)}
        />
      ) : event?.source === 'manual' ? (
        <FieldsEditor value={withValues.fields} readOnly={readOnly} onChange={(f) => setWith('fields', f)} />
      ) : (
        (event?.inputs ?? []).map((input) => (
          <InputControl
            key={input.name}
            idPrefix={`trigger-${index}`}
            input={input}
            value={withValues[input.name]}
            readOnly={readOnly}
            references={[]}
            error={fieldProblem(placed, `with.${input.name}`)}
            onChange={(v) => setWith(input.name, v, `with:${key}:${input.name}`)}
          />
        ))
      )}
      {(trigger.event && !event) || itemless ? null : (
        <FieldRow label="Only from these people" description="Logins. Empty means anyone allowed to start it." error={fieldProblem(placed, 'from')}>
          <ListRows label="Login" value={trigger.from ?? []} readOnly={readOnly} onChange={(next) => set((m) => withKey(m, 'from', next.length === 0 ? undefined : next), `from:${key}`)} />
        </FieldRow>
      )}
      {itemless ? null : (
      <FieldRow label="One run per" htmlFor="trigger-once-per" description="Leave it to use the workflow's own.">
        <OptionSelect
          id="trigger-once-per"
          disabled={readOnly}
          value={trigger.once_per ?? ''}
          emptyOption={{ label: `The workflow's (${def.once_per ?? 'item'})` }}
          options={['item', 'head', 'event'].map((v) => ({ value: v, label: v }))}
          onValueChange={(v) => set((m) => withKey(m, 'once_per', v === '' ? undefined : v))}
        />
      </FieldRow>
      )}
      <FieldRow
        label={event?.needs_id ? 'Id' : 'Id (optional)'}
        htmlFor="trigger-id"
        description={event?.needs_id ? 'Required: the webhook address and secret belong to this id, so they survive edits.' : 'Names the trigger so its address or schedule survives edits.'}
        error={event?.needs_id && !trigger.id ? 'This trigger needs an id.' : fieldProblem(placed, 'id')}
      >
        <Input id="trigger-id" value={trigger.id ?? ''} readOnly={readOnly} onChange={(e) => set((m) => withKey(m, 'id', e.target.value === '' ? undefined : e.target.value), `id:${key}`)} />
      </FieldRow>
      <ConditionEditor label="Only when (settings)" value={trigger.if} readOnly={readOnly} references={[]} onChange={(c) => set((m) => withKey(m, 'if', c))} />
      <UnknownKeys keys={unknown} />
      {readOnly ? null : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="oas:self-start"
          onClick={() => {
            const next = removeTrigger(def, index);
            if (next) {
              actions.change(next);
              actions.select(undefined);
            }
          }}
        >
          <Trash2Icon aria-hidden /> Remove this trigger
        </Button>
      )}
    </div>
  );
}
