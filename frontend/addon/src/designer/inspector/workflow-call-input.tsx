import { Button, OptionSelect } from '@oakestra/ui';
import { Trash2Icon } from 'lucide-react';

import { useWorkflows, type Workflow } from '../../api';
import type { CatalogInput, Json } from '../../api/types';
import { isRecord } from '../../values';
import { TRIGGER_EVENTS } from '../catalog';
import { useDesigner } from '../context';
import { type DataGroup, FORM_TYPES } from '../data';
import { fieldProblem, type Placed, unclaimed } from '../problems';
import { FieldRow } from './controls';
import { InputControl } from './input-control';

/** Workflow names compare the way the server finds them: ignoring case. */
const same = (a: string, b: string): boolean => a.toLowerCase() === b.toLowerCase();

export interface FormFieldSpec {
  name: string;
  /** The form's own type word (text, choice, ...). */
  kind: string;
  input: CatalogInput;
}

const manualTrigger = (w: Workflow) => (w.definition.triggers ?? []).find((t) => t.event === TRIGGER_EVENTS.manual);

/** The form a workflow's Form trigger declares, required fields first, each field as the input a caller fills. */
export function formFieldsOf(w: Workflow): FormFieldSpec[] {
  const declared = manualTrigger(w)?.with?.fields;
  if (!isRecord(declared)) return [];
  return Object.entries(declared).flatMap(([name, d]): FormFieldSpec[] => {
    if (!isRecord(d)) return [];
    const kind = typeof d.type === 'string' ? d.type : 'text';
    const options = Array.isArray(d.enum) ? d.enum.filter((v): v is string => typeof v === 'string') : [];
    const label = typeof d.label === 'string' && d.label !== '' ? d.label : '';
    const description = typeof d.description === 'string' ? d.description : '';
    // Mirrors the server: the value a field takes is typed by FORM_TYPES, and only a choice carries its options.
    const input: CatalogInput = {
      name,
      type: FORM_TYPES[kind] ?? 'string',
      description: [label !== '' && label !== name ? label : '', description, `A ${kind} field.`].filter(Boolean).join(' '),
      required: d.required === true && d.default === undefined,
      ...(kind === 'choice' && options.length > 0 ? { enum: options } : {}),
      ...(typeof d.min === 'number' ? { min: d.min } : {}),
      ...(typeof d.max === 'number' ? { max: d.max } : {}),
      ...(typeof d.max_length === 'number' ? { max_length: d.max_length } : {}),
    };
    return [{ name, kind, input }];
  }).sort((a, b) => Number(b.input.required ?? false) - Number(a.input.required ?? false));
}

/** The workflows a call can start: those with a Form trigger, never the one being edited. */
export const callableWorkflows = (all: readonly Workflow[], editing: string): Workflow[] => all.filter((w) => manualTrigger(w) !== undefined && !same(w.name, editing));

/**
 * The two inputs of workflow.call: the target chosen from the workflows that have a form, then one row per field of
 * that form.
 */
export function WorkflowCallInputs({
  fallback,
  idPrefix,
  withValues,
  onSet,
  readOnly,
  placed,
  data,
}: {
  /** The generic controls, shown until the workflows are known (or when asking for them failed). */
  fallback: React.ReactNode;
  idPrefix: string;
  withValues: Record<string, Json>;
  onSet: (name: string, value: Json | undefined) => void;
  readOnly: boolean;
  placed: readonly Placed[] | undefined;
  data: readonly DataGroup[];
}) {
  const { def } = useDesigner();
  const workflows = useWorkflows();
  const target = typeof withValues.workflow === 'string' ? withValues.workflow : '';
  const callable = callableWorkflows(workflows.data ?? [], def.name);
  const chosen = callable.find((w) => same(w.name, target));
  const known = chosen !== undefined;
  const options = [...callable.map((w) => ({ value: w.name, label: w.name })), ...(target !== '' && !known ? [{ value: target, label: `${target} (not found)` }] : [])];
  const fields = chosen ? formFieldsOf(chosen) : [];
  const given = isRecord(withValues.inputs) ? (withValues.inputs as Record<string, Json>) : {};
  const stale = Object.keys(given).filter((k) => !fields.some((f) => f.name === k));
  const setInput = (name: string, value: Json | undefined) => {
    const { [name]: _old, ...rest } = given;
    const next = value === undefined ? rest : { ...given, [name]: value };
    onSet('inputs', Object.keys(next).length === 0 ? undefined : next);
  };
  if (!workflows.isSuccess) return <>{fallback}</>;
  return (
    <div className="oas:flex oas:flex-col oas:gap-4">
      <FieldRow label="Workflow" htmlFor={`${idPrefix}-workflow`} description="The workflow to start. It needs a Form trigger; its form says which values it takes." error={fieldProblem(placed, 'with.workflow')}>
        <OptionSelect
          id={`${idPrefix}-workflow`}
          aria-label="Workflow"
          disabled={readOnly || options.length === 0}
          value={target}
          options={options}
          placeholder={callable.length === 0 ? 'No workflow with a form yet' : 'Choose a workflow'}
          onValueChange={(v) => onSet('workflow', v === '' ? undefined : v)}
        />
        {target !== '' && !known ? <p className="oas:text-xs oas:text-destructive">No workflow with a form has this name, so the server will refuse it.</p> : null}
        {target === '' && workflows.isSuccess && callable.length === 0 ? <p className="oas:text-xs oas:text-muted-foreground">Add a Form trigger to another workflow first, then choose it here.</p> : null}
      </FieldRow>
      {chosen && fields.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">{chosen.name} has a form without fields, so it starts right away and takes no values.</p> : null}
      {fields.map((f) => (
        <InputControl
          key={f.name}
          idPrefix={`${idPrefix}-field`}
          input={f.input}
          value={given[f.name]}
          readOnly={readOnly}
          data={data}
          error={fieldProblem(placed, `with.inputs.${f.name}`)}
          onChange={(v) => setInput(f.name, v)}
        />
      ))}
      {unclaimed(placed?.filter((p) => p.field.startsWith('with.inputs')), fields.map((f) => `with.inputs.${f.name}`)).map((p, i) => (
        <p key={i} className="oas:text-sm oas:text-destructive">
          {p.message}
        </p>
      ))}
      {stale.map((k) => (
        <div key={k} role="group" aria-label={`Unknown field ${k}`} className="oas:flex oas:items-start oas:justify-between oas:gap-2 oas:rounded-md oas:border oas:border-destructive/40 oas:p-2">
          <div className="oas:flex oas:flex-col oas:gap-0.5 oas:text-xs">
            <span className="oas:font-mono">{k}</span>
            <span className="oas:text-muted-foreground">The form has no such field, so the server will refuse it. {JSON.stringify(given[k])}</span>
          </div>
          {readOnly ? null : (
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove ${k}`} onClick={() => setInput(k, undefined)}>
              <Trash2Icon aria-hidden />
            </Button>
          )}
        </div>
      ))}
    </div>
  );
}
