import { Alert, AlertDescription, Button, Input } from '@oakestra/ui';
import { Trash2Icon } from 'lucide-react';

import type { Json, Trigger } from '../../api/types';
import { eventOf, ITEMLESS_SOURCES } from '../catalog';
import { useDesigner } from '../context';
import { triggerData } from '../data';
import { DataPanel, InspectorTabs } from './data-tabs';
import { removeTrigger, updateTrigger } from '../model';
import { fieldProblem } from '../problems';
import { settingsData } from './cases-editor';
import { ConditionEditor } from './condition-editor';
import { FieldRow, UnknownKeys } from './controls';
import { FieldsEditor } from './fields-editor';
import { InputControl } from './input-control';
import { ScheduleForm } from './schedule-form';

const KNOWN = ['id', 'event', 'with', 'if'];

/** Sets or drops one key and keeps the others where they were, so the YAML view does not reorder them. */
export function withKey<T extends Record<string, unknown>>(m: T, key: string, value: unknown): T {
  if (value === undefined) return Object.fromEntries(Object.entries(m).filter(([k]) => k !== key)) as T;
  return (key in m ? Object.fromEntries(Object.entries(m).map(([k, v]) => [k, k === key ? value : v])) : { ...m, [key]: value }) as T;
}

/** An event trigger: a webhook, a schedule or a form. Events with an item live inside a Repository trigger. */

function TriggerConfigure({ index }: { index: number }) {
  const { def, catalog, readOnly, actions, problems } = useDesigner();
  const trigger = def.triggers?.[index];
  if (!trigger) return null;
  const key = `triggers[${index}]`;
  const placed = problems.byNode.get(key);
  const event = eventOf(catalog, trigger.event);
  const set = (fn: (m: Trigger) => Trigger, edit?: string) => {
    const next = updateTrigger(def, index, fn);
    if (next) actions.change(next, edit);
  };
  const unknown = Object.keys(trigger).filter((k) => !KNOWN.includes(k));
  const withValues = trigger.with ?? {};
  const itemless = event !== undefined && ITEMLESS_SOURCES.has(event.source ?? '');
  const setWith = (name: string, v: Json | undefined, edit?: string) =>
    set((m) => {
      const { [name]: _old, ...rest } = withValues;
      const next = v === undefined ? rest : { ...withValues, [name]: v };
      return withKey(m, 'with', Object.keys(next).length === 0 ? undefined : next);
    }, edit);
  return (
    <div className="oas:flex oas:flex-col oas:gap-4" key={key}>
      <p className="oas:text-sm oas:text-muted-foreground">{event?.description ?? 'This server does not know this event.'}</p>
      {(placed ?? [])
        .filter((p) => p.field === '')
        .map((p, i) => (
          <Alert key={i} variant="destructive">
            <AlertDescription>{p.message}</AlertDescription>
          </Alert>
        ))}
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
            data={settingsData(def)}
            error={fieldProblem(placed, `with.${input.name}`)}
            onChange={(v) => setWith(input.name, v, `with:${key}:${input.name}`)}
          />
        ))
      )}
      {event && !itemless ? (
        <Alert variant="warning">
          <AlertDescription>This event is about an issue or pull request, so it belongs inside a Repository trigger. Add a Repository trigger and choose it there.</AlertDescription>
        </Alert>
      ) : null}
      <FieldRow
        label={event?.needs_id ? 'Id' : 'Id (optional)'}
        htmlFor="trigger-id"
        description={event?.needs_id ? 'Required: the webhook address and secret belong to this id, so they survive edits.' : 'Names the trigger so its address or schedule survives edits.'}
        error={event?.needs_id && !trigger.id ? 'This trigger needs an id.' : fieldProblem(placed, 'id')}
      >
        <Input id="trigger-id" value={trigger.id ?? ''} readOnly={readOnly} onChange={(e) => set((m) => withKey(m, 'id', e.target.value === '' ? undefined : e.target.value), `id:${key}`)} />
      </FieldRow>
      <ConditionEditor label="Only when (settings)" value={trigger.if} readOnly={readOnly} data={settingsData(def)} onChange={(c) => set((m) => withKey(m, 'if', c))} />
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

/** The trigger's views: its configuration, and what starting the workflow hands to the steps. */
export function TriggerInspector({ index }: { index: number }) {
  const { def, catalog, samples } = useDesigner();
  return (
    <InspectorTabs
      key={index}
      configure={<TriggerConfigure index={index} />}
      output={
        <DataPanel
          groups={triggerData(def, catalog)}
          samples={samples}
          intro="Data every step gets from this trigger. Click a field to copy its template."
          empty="This trigger passes no data to the steps."
        />
      }
    />
  );
}
