import { Alert, AlertDescription, Button, Checkbox, Input, OptionSelect, Switch, Textarea } from '@oakestra/ui';

import { useConnections, useRepositories } from '../../api';
import type { Condition, WorkflowDefinition } from '../../api/types';
import { lacksItem, referencesAt } from '../catalog';
import { useDesigner } from '../context';
import { fieldProblem } from '../problems';
import { casesEditable, CasesEditor } from './cases-editor';
import { ConditionEditor } from './condition-editor';
import { FieldRow, ReadOnlyValue, UnknownKeys } from './controls';
import { SettingsEditor } from './settings-editor';

const KNOWN = ['name', 'description', 'repositories', 'triggers', 'once_per', 'if_running', 'cancel_on', 'if', 'steps', 'finally', 'allow_private_to_public', 'settings'];

function withKey(d: WorkflowDefinition, key: string, value: unknown): WorkflowDefinition {
  if (value === undefined) return Object.fromEntries(Object.entries(d).filter(([k]) => k !== key)) as WorkflowDefinition;
  return (key in d ? Object.fromEntries(Object.entries(d).map(([k, v]) => [k, k === key ? value : v])) : { ...d, [key]: value }) as WorkflowDefinition;
}

function Repositories({ value, onChange, readOnly }: { value: string[]; onChange: (next: string[]) => void; readOnly: boolean }) {
  const repositories = useRepositories();
  const connections = useConnections();
  const options = (repositories.data ?? []).flatMap((r) => {
    const c = connections.data?.find((x) => x.id === r.connection_id);
    return c ? [`${c.name}:${r.full_name}`] : [];
  });
  // A reference the server no longer lists stays visible, so saving never drops it unseen.
  const all = [...options, ...value.filter((v) => !options.includes(v))];
  return (
    <div role="group" aria-label="Repositories" className="oas:flex oas:flex-col oas:gap-1.5">
      {all.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">No repository is added yet.</p> : null}
      {all.map((ref) => (
        <label key={ref} className="oas:flex oas:items-center oas:gap-2 oas:text-sm">
          <Checkbox
            checked={value.includes(ref)}
            disabled={readOnly}
            onCheckedChange={(on) => onChange(on === true ? [...value, ref] : value.filter((v) => v !== ref))}
            aria-label={ref}
          />
          {ref}
        </label>
      ))}
    </div>
  );
}

/** What nothing selected shows: the workflow itself. */
export function WorkflowPanel() {
  const { def, catalog, readOnly, actions, problems } = useDesigner();
  const set = (key: string, value: unknown, edit?: string) => actions.change(withKey(def, key, value), edit);
  const placed = problems.general;
  const unknown = Object.keys(def).filter((k) => !KNOWN.includes(k));
  const error = (field: string) => fieldProblem(placed, field);
  // A workflow started from outside has no repository of its own and one run per event.
  const itemless = lacksItem(def, catalog);
  return (
    <div className="oas:flex oas:flex-col oas:gap-4">
      {placed.filter((p) => !['name', 'description', 'repositories', 'once_per', 'if_running'].includes(p.field.split(/[.[]/)[0] ?? '')).map((p, i) => (
        <Alert key={i} variant="destructive">
          <AlertDescription>
            {p.field ? `${p.field}: ` : ''}
            {p.message}
          </AlertDescription>
        </Alert>
      ))}
      <FieldRow label="Name" htmlFor="wf-name" error={error('name')}>
        <Input id="wf-name" value={def.name ?? ''} readOnly={readOnly} onChange={(e) => set('name', e.target.value, 'name')} />
      </FieldRow>
      <FieldRow label="Description" htmlFor="wf-description" error={error('description')}>
        <Textarea id="wf-description" rows={3} value={def.description ?? ''} readOnly={readOnly} onChange={(e) => set('description', e.target.value === '' ? undefined : e.target.value, 'description')} />
      </FieldRow>
      {itemless ? (
        <p className="oas:text-sm oas:text-muted-foreground">
          These triggers are about no issue or pull request, so the workflow listens to no repository and every event starts its own run. A step that needs a repository names it in its own repository input.
        </p>
      ) : null}
      {!itemless || (def.repositories ?? []).length > 0 ? (
        <FieldRow label="Repositories" description={itemless ? 'The server refuses repositories here. Remove them.' : 'Where the workflow listens. Triggers without an item need none.'} error={error('repositories')}>
          <Repositories value={def.repositories ?? []} readOnly={readOnly} onChange={(next) => set('repositories', next)} />
        </FieldRow>
      ) : null}
      {!itemless || (def.once_per !== undefined && def.once_per !== 'event') ? (
        <FieldRow label="One run per" htmlFor="wf-once-per" description={itemless ? 'Without an item each event starts its own run; the server refuses anything but event.' : undefined} error={error('once_per')}>
          <OptionSelect id="wf-once-per" disabled={readOnly} value={def.once_per ?? 'item'} options={(itemless ? ['event', def.once_per ?? 'event'].filter((v, i, all) => all.indexOf(v) === i) : ['item', 'head', 'event']).map((v) => ({ value: v, label: v }))} onValueChange={(v) => set('once_per', v)} />
        </FieldRow>
      ) : null}
      <FieldRow label="When a run is already going" htmlFor="wf-if-running" description={itemless ? 'Skip drops a new call while a run is going, replace cancels the old run, allow runs both (the default here).' : 'Skip drops the new one, replace cancels the old one, allow runs both.'} error={error('if_running')}>
        <OptionSelect id="wf-if-running" disabled={readOnly} value={def.if_running ?? (itemless ? 'allow' : 'skip')} options={['skip', 'replace', 'allow'].map((v) => ({ value: v, label: v }))} onValueChange={(v) => set('if_running', v)} />
      </FieldRow>
      <ConditionEditor label="Only when" allowAsk value={def.if} readOnly={readOnly} references={referencesAt(def, catalog, undefined)} onChange={(c: Condition | undefined) => set('if', c, 'if')} />
      {itemless && def.cancel_on === undefined ? null : def.cancel_on !== undefined && !casesEditable(def.cancel_on) ? (
        <ReadOnlyValue label="Cancel on" value={def.cancel_on} />
      ) : (
        <>
          {itemless ? <p className="oas:text-sm oas:text-destructive">Cancel conditions match events on the run&apos;s item and these runs have none, so the server refuses them.</p> : null}
          <CasesEditor label="Cancel the run when" kind="cancel" def={def} catalog={catalog} path={undefined} readOnly={readOnly} value={def.cancel_on} onChange={(c) => set('cancel_on', c)} />
          {itemless && !readOnly ? (
            <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => set('cancel_on', undefined)}>
              Remove the cancel conditions
            </Button>
          ) : null}
        </>
      )}
      <div className="oas:flex oas:items-center oas:gap-2">
        <Switch id="wf-private" checked={def.allow_private_to_public === true} disabled={readOnly} onCheckedChange={(on) => set('allow_private_to_public', on ? true : undefined)} />
        <label htmlFor="wf-private" className="oas:text-sm">
          Allow private content to reach a public repository
        </label>
      </div>
      <SettingsEditor def={def} readOnly={readOnly} onChange={(block) => set('settings', block)} />
      <UnknownKeys keys={unknown} />
    </div>
  );
}
