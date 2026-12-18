import { Button, Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DisabledReason, Field, FieldDescription, FieldError, FieldGroup, FieldLabel, Input, OptionSelect, SubmitButton, Switch, Textarea } from '@oakestra/ui';
import { useState } from 'react';

import { type Catalog, fieldProblemsOf, type FieldProblem, type Json, type RunDetail, useStartItemLessRun, useWorkflowCatalog, type Workflow } from '../api';
import { triggerTitle } from '../designer/catalog';
import { BackendErrorAlert } from './backend-error';
import { DryRunSwitch } from './run-workflow-form';
import { definitionTrigger } from '../designer/live';

interface FormField {
  name: string;
  type: string;
  label: string;
  description?: string;
  required: boolean;
  options: string[];
  def?: string | number | boolean;
  min?: number;
  max?: number;
}

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

/** The fields a manual trigger declares, in the order written. */
function fieldsOfTrigger(workflow: Workflow, key: string): FormField[] {
  const declared = definitionTrigger(workflow, key)?.with?.fields;
  if (!isRecord(declared)) return [];
  return Object.entries(declared).flatMap(([name, d]): FormField[] => {
    if (!isRecord(d)) return [];
    return [
      {
        name,
        type: typeof d.type === 'string' ? d.type : 'text',
        label: typeof d.label === 'string' && d.label !== '' ? d.label : name,
        description: typeof d.description === 'string' ? d.description : undefined,
        required: d.required === true,
        options: Array.isArray(d.enum) ? d.enum.filter((v): v is string => typeof v === 'string') : [],
        def: typeof d.default === 'string' || typeof d.default === 'number' || typeof d.default === 'boolean' ? d.default : undefined,
        min: typeof d.min === 'number' ? d.min : undefined,
        max: typeof d.max === 'number' ? d.max : undefined,
      },
    ];
  });
}

type Values = Record<string, string | boolean>;

/** The values as the server wants them: numbers as numbers, empty fields left out so their defaults apply. */
function inputsOf(fields: FormField[], values: Values): { inputs: Record<string, Json>; problems: FieldProblem[] } {
  const inputs: Record<string, Json> = {};
  const problems: FieldProblem[] = [];
  for (const f of fields) {
    const v = values[f.name];
    if (f.type === 'boolean') {
      if (v !== undefined) inputs[f.name] = v === true;
      continue;
    }
    const text = typeof v === 'string' ? v.trim() : '';
    if (text === '') {
      if (f.required && f.def === undefined) problems.push({ field: `inputs.${f.name}`, message: `${f.label} is required.` });
      continue;
    }
    if (f.type === 'number' || f.type === 'integer') {
      const n = Number(text);
      if (Number.isNaN(n) || (f.type === 'integer' && !Number.isInteger(n))) problems.push({ field: `inputs.${f.name}`, message: `${f.label} must be ${f.type === 'integer' ? 'a whole number' : 'a number'}.` });
      else inputs[f.name] = n;
    } else inputs[f.name] = typeof v === 'string' ? v : text;
  }
  return { inputs, problems };
}

const NO_MANUAL_TRIGGER = 'Schedules start on their own and cannot be started by hand here.';

/** What each trigger is called in the designer, with a counter when two share a name; the key is not words anyone reads. */
function triggerLabels(catalog: Catalog | undefined, triggers: { key: string; event: string }[]): { value: string; label: string }[] {
  const titles = triggers.map((t) => (catalog ? triggerTitle(catalog, { event: t.event }) : t.event));
  const seen = new Map<string, number>();
  return triggers.map((t, i) => {
    const title = titles[i] ?? t.event;
    const n = (seen.get(title) ?? 0) + 1;
    seen.set(title, n);
    return { value: t.key, label: titles.filter((x) => x === title).length > 1 ? `${title} ${n}` : title };
  });
}

/** Starts one run of a workflow that has no issue or pull request: a form of the declared fields, or a JSON body for a webhook. */
function RunItemLessForm({ workflow, enabled, onStarted, onCancel }: { workflow: Workflow; enabled: boolean; onStarted: (run: RunDetail) => void; onCancel: () => void }) {
  const catalog = useWorkflowCatalog().data;
  const triggers = (workflow.triggers ?? []).filter((t) => t.event === 'manual.started' || t.event === 'webhook.received');
  const [key, setKey] = useState(triggers[0]?.key ?? '');
  const trigger = triggers.find((t) => t.key === key);
  const fields = trigger?.event === 'manual.started' ? fieldsOfTrigger(workflow, trigger.key) : [];
  const [values, setValues] = useState<Values>({});
  const [body, setBody] = useState('{}');
  const [dryRun, setDryRun] = useState(true);
  const [local, setLocal] = useState<FieldProblem[]>([]);
  const start = useStartItemLessRun();
  const problems = [...local, ...fieldProblemsOf(start.error)];
  const at = (field: string) => problems.find((p) => p.field === field)?.message;
  // Problems the server names for fields the form has no control for still need to be seen.
  const shown = new Set(['body', 'trigger', ...fields.map((f) => `inputs.${f.name}`)]);
  const loose = problems.filter((p) => !shown.has(p.field));

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const base = { workflowId: workflow.id, trigger: triggers.length > 1 ? key : undefined, dry_run: !enabled || dryRun };
    if (trigger?.event === 'webhook.received') {
      let parsed: Json;
      try {
        parsed = JSON.parse(body) as Json;
      } catch {
        setLocal([{ field: 'body', message: 'This is not valid JSON.' }]);
        return;
      }
      setLocal([]);
      start.mutate({ ...base, body: parsed }, { onSuccess: onStarted });
      return;
    }
    const { inputs, problems: found } = inputsOf(fields, values);
    setLocal(found);
    if (found.length > 0) return;
    start.mutate({ ...base, inputs }, { onSuccess: onStarted });
  };

  const set = (name: string, v: string | boolean) => setValues((cur) => ({ ...cur, [name]: v }));
  return (
    <form onSubmit={submit} noValidate className="oas:space-y-4">
      <FieldGroup className="oas:gap-4">
        <BackendErrorAlert title="Could not start the run" error={start.error && problems.length === 0 ? start.error : undefined} />
        {loose.length > 0 ? (
          <ul className="oas:text-sm oas:text-destructive">
            {loose.map((p) => (
              <li key={`${p.field}-${p.message}`}>{p.message}</li>
            ))}
          </ul>
        ) : null}
        {triggers.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">This workflow has no trigger that can be started by hand. {NO_MANUAL_TRIGGER}</p> : null}
        {triggers.length > 1 ? (
          <Field data-invalid={!!at('trigger')}>
            <FieldLabel htmlFor="run-trigger">Start it as</FieldLabel>
            <OptionSelect id="run-trigger" value={key} options={triggerLabels(catalog, triggers)} onValueChange={(v) => setKey(v)} />
            <FieldError>{at('trigger')}</FieldError>
          </Field>
        ) : null}
        {trigger?.event === 'webhook.received' ? (
          <Field data-invalid={!!at('body')}>
            <FieldLabel htmlFor="run-body">Body (JSON)</FieldLabel>
            <Textarea id="run-body" rows={6} className="oas:font-mono oas:text-sm" value={body} onChange={(e) => setBody(e.target.value)} aria-invalid={!!at('body')} />
            <FieldDescription>What a sender would post. The run reads it as event.body. No secret is needed for a run started here.</FieldDescription>
            <FieldError>{at('body')}</FieldError>
          </Field>
        ) : null}
        {trigger?.event === 'manual.started' && fields.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">This trigger has no form. Start the run.</p> : null}
        {fields.map((f) => {
          const id = `run-field-${f.name}`;
          const err = at(`inputs.${f.name}`);
          const v = values[f.name];
          return (
            <Field key={f.name} data-invalid={!!err} orientation={f.type === 'boolean' ? 'horizontal' : undefined}>
              {f.type === 'boolean' ? (
                <>
                  <Switch id={id} checked={v === undefined ? f.def === true : v === true} onCheckedChange={(on) => set(f.name, on)} />
                  <div className="oas:space-y-1">
                    <FieldLabel htmlFor={id}>{f.label}</FieldLabel>
                    {f.description ? <FieldDescription>{f.description}</FieldDescription> : null}
                    <FieldError>{err}</FieldError>
                  </div>
                </>
              ) : (
                <>
                  <FieldLabel htmlFor={id}>
                    {f.label}
                    {f.required ? <span aria-hidden> *</span> : null}
                  </FieldLabel>
                  {f.type === 'choice' ? (
                    <OptionSelect
                      id={id}
                      value={typeof v === 'string' ? v : ''}
                      options={f.options.map((o) => ({ value: o, label: o }))}
                      emptyOption={f.required ? undefined : { label: f.def !== undefined ? `Default (${String(f.def)})` : 'Not set' }}
                      onValueChange={(o) => set(f.name, o)}
                      aria-required={f.required}
                    />
                  ) : f.type === 'longtext' ? (
                    <Textarea id={id} rows={4} value={typeof v === 'string' ? v : ''} onChange={(e) => set(f.name, e.target.value)} aria-invalid={!!err} aria-required={f.required} />
                  ) : (
                    <Input
                      id={id}
                      type={f.type === 'number' || f.type === 'integer' ? 'number' : 'text'}
                      min={f.min}
                      max={f.max}
                      step={f.type === 'integer' ? 1 : 'any'}
                      placeholder={f.def === undefined ? undefined : String(f.def)}
                      value={typeof v === 'string' ? v : ''}
                      onChange={(e) => set(f.name, e.target.value)}
                      aria-invalid={!!err}
                      aria-required={f.required}
                    />
                  )}
                  {f.description ? <FieldDescription>{f.description}</FieldDescription> : null}
                  <FieldError>{err}</FieldError>
                </>
              )}
            </Field>
          );
        })}
        <DryRunSwitch id="run-itemless-dry" checked={dryRun} onCheckedChange={setDryRun} locked={!enabled} />
      </FieldGroup>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onCancel} disabled={start.isPending}>
          Cancel
        </Button>
        <DisabledReason className="oas:w-fit" reason={triggers.length === 0 ? NO_MANUAL_TRIGGER : undefined}>
          <SubmitButton pending={start.isPending} pendingLabel="Starting..." disabled={triggers.length === 0}>
            Start run
          </SubmitButton>
        </DisabledReason>
      </DialogFooter>
    </form>
  );
}

export function RunItemLessDialog({ open, onOpenChange, workflow, enabled, onStarted }: { open: boolean; onOpenChange: (open: boolean) => void; workflow: Workflow; /** Whether the workflow is switched on; the server only accepts a dry run for one that is off. */ enabled: boolean; onStarted: (run: RunDetail) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Run {workflow.name} now</DialogTitle>
          <DialogDescription>Start one run by hand, as its manual or webhook trigger would.</DialogDescription>
        </DialogHeader>
        <RunItemLessForm workflow={workflow} enabled={enabled} onStarted={onStarted} onCancel={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}
