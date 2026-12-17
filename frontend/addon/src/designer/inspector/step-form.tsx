import { Alert, AlertDescription, Button, Input, OptionSelect, Switch } from '@oakestra/ui';
import { useState } from 'react';

import type { WorkflowStep } from '../../api/types';
import { isFilter, stepType, switchedOff, switchedOffBy, titleOf } from '../catalog';
import { useDesigner } from '../context';
import { dataAt, outputsOf } from '../data';
import { ID_PATTERN, renameStep, stepAt, stepKind, updateStep } from '../model';
import { fieldProblem } from '../problems';
import { BranchForm, ParallelForm } from './container-forms';
import { casesEditable, CasesEditor } from './cases-editor';
import { ConditionEditor } from './condition-editor';
import { FieldRow, ReadOnlyValue, UnknownKeys } from './controls';
import { InputsForm } from './inputs-form';
import { InputControl } from './input-control';
import { DataPanel, InspectorTabs } from './data-tabs';
import { requestSetting } from './setting-request';

const KNOWN: Record<string, string[]> = {
  step: ['id', 'if', 'on_failure', 'uses', 'with'],
  wait: ['id', 'if', 'on_failure', 'wait'],
  repeat: ['id', 'if', 'on_failure', 'repeat'],
  end: ['id', 'if', 'on_failure', 'end'],
  branch: ['id', 'if', 'on_failure', 'branch'],
  parallel: ['id', 'if', 'on_failure', 'parallel'],
};

function IdField({ path, step }: { path: string; step: WorkflowStep }) {
  const { def, readOnly, actions, problems } = useDesigner();
  const current = step.id ?? '';
  const [text, setText] = useState(current);
  const [error, setError] = useState<string>();
  // Renaming rewrites every reference to the step, so it happens once the id is finished, not per keystroke.
  const commit = () => {
    if (text === current) return setError(undefined);
    if (!ID_PATTERN.test(text)) return setError('Use lowercase letters, digits and underscores, starting with a letter (at most 64).');
    const renamed = renameStep(def, path, text);
    if (!renamed) return setError('Another step or trigger already has this id.');
    setError(undefined);
    actions.change(renamed, `id:${path}`);
  };
  return (
    <FieldRow label="Id" htmlFor="step-id" description="Other steps read this one as steps.<id>. Renaming rewrites those references." error={error ?? fieldProblem(problems.byNode.get(path), 'id')}>
      <Input
        id="step-id"
        value={text}
        readOnly={readOnly}
        aria-invalid={error ? true : undefined}
        onChange={(e) => setText(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault();
            commit();
          } else if (e.key === 'Escape') {
            // The designer's own Escape handling must not also run.
            e.stopPropagation();
            setText(current);
            setError(undefined);
          }
        }}
        autoComplete="off"
      />
    </FieldRow>
  );
}

export function StepInspector({ path }: { path: string }) {
  const { def, catalog, readOnly, actions, problems, samples } = useDesigner();
  const step = stepAt(def, path);
  if (!step) return null;
  const kind = stepKind(step);
  const placed = problems.byNode.get(path);
  const data = dataAt(def, catalog, path);
  const set = (fn: (s: WorkflowStep) => WorkflowStep, key?: string) => {
    const next = updateStep(def, path, fn);
    if (next) actions.change(next, key);
  };
  const type = stepType(catalog, step);
  const unknown = Object.keys(step).filter((k) => !KNOWN[kind]!.includes(k));
  const t = titleOf(catalog, step);
  const filter = isFilter(step);

  const configure = (
    <div className="oas:flex oas:flex-col oas:gap-4">
      {type ? <p className="oas:text-sm oas:text-muted-foreground">{type.description}</p> : null}
      {switchedOff(def, step) ? <SwitchedOff by={switchedOffBy(def, step)} onOpen={(name) => {
        requestSetting(name);
        actions.select(undefined);
      }} /> : null}
      {step.uses && !type ? (
        <Alert variant="warning">
          <AlertDescription>This server has no step type {step.uses}. It is kept as it is.</AlertDescription>
        </Alert>
      ) : null}
      {(placed ?? [])
        .filter((p) => p.field === '')
        .map((p, i) => (
          <Alert key={i} variant="destructive">
            <AlertDescription>{p.message}</AlertDescription>
          </Alert>
        ))}
      <IdField path={path} step={step} />
      {kind === 'step' && type ? (
        <InputsForm type={type} step={step} readOnly={readOnly} placed={placed} data={data} onWith={(w) => set((s) => withKey(s, 'with', w), `with:${path}`)} />
      ) : null}
      {kind === 'step' && !type && step.with ? <ReadOnlyValue label="with" value={step.with} /> : null}
      {kind === 'repeat' ? (
        <>
          <InputControl
            idPrefix="repeat"
            input={{ name: 'max', type: 'integer', description: 'The most rounds. The run stops repeating at this number even if the condition never holds.', required: true, min: 1, max: 100 }}
            value={step.repeat?.max}
            readOnly={readOnly}
            data={[]}
            error={step.repeat?.max === undefined ? 'Enter how many rounds, from 1 to 100.' : fieldProblem(placed, 'repeat.max')}
            onChange={(v) => set((s) => ({ ...s, repeat: withKey(s.repeat!, 'max', typeof v === 'number' ? v : undefined) }), `max:${path}`)}
          />
          <ConditionEditor
            label="Stop when"
            value={step.repeat?.until}
            readOnly={readOnly}
            data={data}
            onChange={(c) => set((s) => ({ ...s, repeat: withKey(s.repeat!, 'until', c) }), `until:${path}`)}
          />
          {step.repeat?.cancel_on !== undefined && !casesEditable(step.repeat.cancel_on) ? (
            <ReadOnlyValue label="Cancel on" value={step.repeat.cancel_on} />
          ) : (
            <CasesEditor
              label="Stop the run when"
              kind="cancel"
              def={def}
              catalog={catalog}
              path={path}
              readOnly={readOnly}
              value={step.repeat?.cancel_on}
              onChange={(c) => set((s) => ({ ...s, repeat: withKey(s.repeat!, 'cancel_on', c) }))}
            />
          )}
        </>
      ) : null}
      {kind === 'wait' ? (
        <>
          <FieldRow label="Timeout" htmlFor="wait-timeout" description="How long to wait, such as 30m, 12h or 7d." error={fieldProblem(placed, 'wait.timeout')}>
            <Input id="wait-timeout" value={step.wait?.timeout ?? ''} readOnly={readOnly} onChange={(e) => set((s) => ({ ...s, wait: { ...s.wait!, timeout: e.target.value } }), `timeout:${path}`)} />
          </FieldRow>
          <FieldRow label="When it times out" htmlFor="wait-timeout-end">
            <OptionSelect
              id="wait-timeout-end"
              disabled={readOnly}
              value={step.wait?.on_timeout ?? ''}
              emptyOption={{ label: 'End the run (default)' }}
              options={[{ value: 'continue', label: 'Continue with the next step' }]}
              onValueChange={(v) => set((s) => ({ ...s, wait: withKey(s.wait!, 'on_timeout', v === '' ? undefined : v) }))}
            />
          </FieldRow>
          {casesEditable(step.wait?.for) ? (
            <CasesEditor
              label="Events it waits for"
              kind="wait"
              def={def}
              catalog={catalog}
              path={path}
              readOnly={readOnly}
              value={step.wait?.for}
              onChange={(c) => set((s) => ({ ...s, wait: { ...s.wait!, for: c ?? {} } }))}
            />
          ) : (
            <ReadOnlyValue label="Events it waits for" value={step.wait?.for} />
          )}
        </>
      ) : null}
      {filter ? (
        <>
          <ConditionEditor
            label="Continue only when"
            removable={false}
            value={step.if?.not}
            readOnly={readOnly}
            data={data}
            // The filter's own condition sits inside its not, which is written exactly as it is, never folded.
            onChange={(c) => c && set((s) => ({ ...s, if: { not: c } }), `if:${path}`)}
          />
          <InputControl
            idPrefix="end"
            input={{ name: 'reason', type: 'string', description: 'Shown on the run as the reason it stopped.' }}
            value={step.end?.reason}
            readOnly={readOnly}
            data={data}
            error={fieldProblem(placed, 'end.reason')}
            onChange={(v) => set((s) => ({ ...s, end: withKey(s.end!, 'reason', v) }), `reason:${path}`)}
          />
        </>
      ) : null}
      {kind === 'end' && !filter ? (
        <>
          <FieldRow label="State" htmlFor="end-state">
            <OptionSelect
              id="end-state"
              disabled={readOnly}
              value={step.end?.state ?? 'done'}
              options={['done', 'failed', 'cancelled'].map((v) => ({ value: v, label: v }))}
              onValueChange={(v) => set((s) => ({ ...s, end: { ...s.end!, state: v } }))}
            />
          </FieldRow>
          {(['outcome', 'reason'] as const).map((k) => (
            <InputControl
              key={k}
              idPrefix="end"
              input={{ name: k, type: 'string', description: k === 'outcome' ? 'A short word that says how the run ended.' : 'A sentence for the people who read the run.' }}
              value={step.end?.[k]}
              readOnly={readOnly}
              data={data}
              error={fieldProblem(placed, `end.${k}`)}
              onChange={(v) => set((s) => ({ ...s, end: withKey(s.end!, k, v) }), `${k}:${path}`)}
            />
          ))}
        </>
      ) : null}
      {kind === 'branch' ? <BranchForm step={step} readOnly={readOnly} data={data} onStep={(next, key) => set(() => next, key)} /> : null}
      {kind === 'parallel' ? <ParallelForm step={step} readOnly={readOnly} data={data} onStep={(next, key) => set(() => next, key)} /> : null}
      {filter ? null : <ConditionEditor label="Run only if" value={step.if} readOnly={readOnly} data={data} onChange={(c) => set((s) => withKey(s, 'if', c), `if:${path}`)} />}
      {kind === 'step' ? (
        <div className="oas:flex oas:items-center oas:gap-2">
          <Switch id="continue-on-failure" checked={step.on_failure === 'continue'} disabled={readOnly} onCheckedChange={(on) => set((s) => withKey(s, 'on_failure', on ? 'continue' : undefined))} />
          <label htmlFor="continue-on-failure" className="oas:text-sm">
            Carry on if this step fails
          </label>
        </div>
      ) : null}
      <UnknownKeys keys={unknown} />
      <span className="oas:sr-only">{t.title}</span>
    </div>
  );
  const id = step.id ?? '';
  return (
    <InspectorTabs
      key={path}
      configure={configure}
      input={<DataPanel groups={data} samples={samples} intro="Data this step can read, nearest step first. Click a field to copy its template." empty="No data available to this step yet." />}
      output={
        <DataPanel
          groups={step.end ? [] : [{ id: `step:${id}`, title: `${t.title} (${id})`, icon: t.icon, nodes: outputsOf(catalog, step) }]}
          samples={samples}
          intro={`Data later steps can read as steps.${id}. Click a field to copy its template.`}
          empty="Ending the run, this step gives nothing to read."
        />
      }
    />
  );
}

/** Names the settings that switch the step off, with the way to them. */
function SwitchedOff({ by, onOpen }: { by: { name: string; label: string }[]; onOpen: (name: string) => void }) {
  const words = by.map((s) => `"${s.label}"`);
  const list = words.length <= 1 ? (words[0] ?? 'The settings') : `${words.slice(0, -1).join(', ')} and ${words[words.length - 1]}`;
  return (
    <Alert variant="info">
      <AlertDescription className="oas:flex oas:flex-col oas:items-start oas:gap-2">
        <span>
          {by.length === 0 ? 'The settings switch this step off' : `Switched off by the setting${by.length === 1 ? '' : 's'} ${list}`}, so it never runs. It stays in the workflow and runs once the setting{by.length === 1 ? ' is' : 's are'} changed.
        </span>
        {by.length > 0 ? (
          <Button type="button" variant="outline" size="sm" onClick={() => onOpen(by[0]!.name)}>
            Go to the setting{by.length === 1 ? '' : 's'}
          </Button>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

/** A copy of `obj` with `key` set in place, or left out when the value is undefined, so nothing is written as null. */
function withKey<T extends object>(obj: T, key: string, value: unknown): T {
  if (value === undefined) return Object.fromEntries(Object.entries(obj).filter(([k]) => k !== key)) as T;
  return (key in obj ? Object.fromEntries(Object.entries(obj).map(([k, v]) => [k, k === key ? value : v])) : { ...obj, [key]: value }) as T;
}
