import { Alert, AlertDescription, Input, OptionSelect, Switch } from '@oakestra/ui';
import { ContainerIcon, ServerIcon } from 'lucide-react';
import { useState } from 'react';

import type { Cases, WorkflowStep } from '../../api/types';
import { CONTAINER_TEXT, isFilter, runsInContainer, stepType } from '../catalog';
import { useDesigner } from '../context';
import { dataAt } from '../data';
import { ID_PATTERN, renameStep, stepAt, stepKind, updateStep, withKey } from '../model';
import { fieldProblem } from '../problems';
import { BranchForm, ParallelForm } from './container-forms';
import { casesEditable, CasesEditor } from './cases-editor';
import { ConditionEditor } from './condition-editor';
import { FieldRow, ReadOnlyValue, UnknownKeys } from './controls';
import { DelayField } from './delay-field';
import { InputsForm } from './inputs-form';
import { InputControl } from './input-control';

// on_failure only goes with uses: the server refuses it on control steps, so there it is listed as a key this form does not know.
const KNOWN: Record<string, string[]> = {
  step: ['id', 'if', 'on_failure', 'uses', 'with'],
  wait: ['id', 'if', 'wait'],
  delay: ['id', 'if', 'delay'],
  repeat: ['id', 'if', 'repeat'],
  end: ['id', 'if', 'end'],
  branch: ['id', 'if', 'branch'],
  parallel: ['id', 'if', 'parallel'],
};

/** The cases of a wait an admin answers with a button on the run's page; the message shows above those buttons. */
const hasButton = (cases: Cases | undefined) => Object.values(cases ?? {}).some((list) => Array.isArray(list) && list.some((m) => m?.event === 'dashboard.answered'));

const END_STATES = [
  { value: 'done', label: 'Done' },
  { value: 'failed', label: 'Failed' },
  { value: 'cancelled', label: 'Cancelled' },
];

function IdField({ path, step }: { path: string; step: WorkflowStep }) {
  const { def, readOnly, actions, problems } = useDesigner();
  const current = step.id ?? '';
  const [text, setText] = useState(current);
  const [error, setError] = useState<string>();
  // Undo or the YAML can change the id under the field; then it shows the new one.
  const [seen, setSeen] = useState(current);
  if (current !== seen) {
    setSeen(current);
    setText(current);
    setError(undefined);
  }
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
  const { def, catalog, readOnly, actions, problems } = useDesigner();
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
  const filter = isFilter(step);

  return (
    <div className="oas:flex oas:flex-col oas:gap-4">
      {type ? <p className="oas:text-sm oas:text-muted-foreground">{type.description}</p> : null}
      {kind !== 'step' || type ? (
        <p className="oas:-mt-2 oas:flex oas:items-center oas:gap-1.5 oas:text-xs oas:text-muted-foreground">
          {runsInContainer(catalog, step) ? <ContainerIcon aria-hidden className="oas:size-3.5 oas:shrink-0" /> : <ServerIcon aria-hidden className="oas:size-3.5 oas:shrink-0" />}
          {runsInContainer(catalog, step) ? `${CONTAINER_TEXT} on Oakestra.` : 'Runs inside the server, as part of the run.'}
        </p>
      ) : null}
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
            addLabel="Add a stop condition"
            value={step.repeat?.until}
            readOnly={readOnly}
            data={data}
            onChange={(c) => set((s) => ({ ...s, repeat: withKey(s.repeat!, 'until', c) }), `until:${path}`)}
          />
          {step.repeat?.cancel_on !== undefined && !casesEditable(step.repeat.cancel_on) ? (
            <ReadOnlyValue label="Cancel the run when" value={step.repeat.cancel_on} />
          ) : (
            <CasesEditor
              label="Cancel the run when"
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
          {hasButton(step.wait?.for) || step.wait?.message ? (
            <InputControl
              idPrefix="wait"
              input={{ name: 'message', type: 'string', max_length: 1000, description: "Shown on the run's page above the buttons, as plain text. It may read earlier steps." }}
              value={step.wait?.message}
              readOnly={readOnly}
              data={data}
              error={
                hasButton(step.wait?.for)
                  ? fieldProblem(placed, 'wait.message')
                  : "The message only shows with a button: add a case answered on the run's page, or clear the message."
              }
              onChange={(v) => set((s) => ({ ...s, wait: withKey(s.wait!, 'message', v === '' ? undefined : v) }), `message:${path}`)}
            />
          ) : null}
        </>
      ) : null}
      {kind === 'delay' ? (
        <DelayField
          value={typeof step.delay === 'string' ? step.delay : String(step.delay ?? '')}
          readOnly={readOnly}
          problem={fieldProblem(placed, 'delay')}
          onChange={(v) => set((s) => ({ ...s, delay: v }), `delay:${path}`)}
        />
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
              options={END_STATES}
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
      {kind === 'parallel' ? <ParallelForm step={step} readOnly={readOnly} onStep={(next, key) => set(() => next, key)} /> : null}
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
    </div>
  );
}
