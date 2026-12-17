import {
  Button,
  Checkbox,
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  FieldDescription,
  FieldLegend,
  FieldError,
  FieldLabel,
  FieldSet,
  OptionSelect,
  RadioGroup,
  RadioGroupItem,
  Skeleton,
  SubmitButton,
} from '@oakestra/ui';
import { Form, FormServerAlert, TextField, useSchemaForm } from '@oakestra/ui/form';
import { useAddonPath } from '@oakestra/dashboard-sdk';
import { useMemo, useState } from 'react';
import { Link } from 'react-router';
import { z } from 'zod';

import { type Connection, type Integration, type Repository, type Workflow, type WorkflowDefinition, type WorkflowTemplate, useConnections, useCreateWorkflow, useIntegrations, useRepositories, useWorkflows, useWorkflowTemplates } from '../api';
import { errorFor } from '../lib';
import { applyNeeds, choicesFor, type Need, needKey, needsOf } from '../workflows/needs';
import { applySettings, formSchema, formValues, problemFields, readSettings, settingOf, withFieldErrors } from '../workflows/settings';
import { linkEnrichment, startsWithoutItem, uniqueName } from '../workflows/templates';
import { BackendErrorAlert } from './backend-error';
import { ProblemList, problemsOf } from './problem-list';
import { SettingFields } from './workflow-settings';

const BLANK = '__blank';

/** What a blank workflow starts as: valid, and obviously a placeholder to edit in the designer. */
const BLANK_DEFINITION: WorkflowDefinition = {
  name: 'New workflow',
  description: '',
  repositories: [],
  triggers: [{ command: 'run', on: 'issue' }],
  steps: [{ id: 'write', uses: 'agent', with: { prompt: 'Describe what the assistant should do here.' } }],
};

interface Loaded {
  templates: WorkflowTemplate[];
  workflows: Workflow[];
  repositories: Repository[];
  connections: Connection[];
  integrations: Integration[];
}

/** The definition a template starts from: its own, with a triage's enrichment workflow made to point at one that exists. */
function startOf(templates: readonly WorkflowTemplate[], taken: readonly string[], id: string): WorkflowDefinition {
  const definition = structuredClone(templates.find((t) => t.id === id)?.definition ?? BLANK_DEFINITION);
  linkEnrichment(definition, new Map(), taken);
  return definition;
}

function initialOf(templates: readonly WorkflowTemplate[], taken: readonly string[], id: string) {
  const name = templates.find((t) => t.id === id)?.name ?? BLANK_DEFINITION.name;
  return { name: uniqueName(name, taken), settings: formValues(readSettings(startOf(templates, taken, id))) };
}

/** What the template cannot know: asked for, with nothing chosen on the person's behalf. */
function NeedFields({
  labels,
  needs,
  chosen,
  missing,
  integrations,
  repositories,
  connections,
  onChoose,
}: {
  labels: Record<string, string>;
  needs: Need[];
  chosen: Record<string, string>;
  missing: ReadonlySet<string>;
  integrations: Integration[];
  repositories: Repository[];
  connections: Connection[];
  onChoose: (key: string, value: string) => void;
}) {
  const path = useAddonPath();
  return (
    <FieldSet className="oas:gap-3">
      <FieldLegend variant="label">To fill in</FieldLegend>
      {needs.map((n) => {
        const key = needKey(n);
        const options = choicesFor(n, integrations, repositories, connections);
        const noun = n.input === 'integration' ? 'integration' : 'repository';
        const label = n.setting ? (labels[n.setting] ?? n.setting) : `The ${noun} for ${n.stepId}`;
        return (
          <div key={key} className="oas:space-y-1.5" data-invalid={missing.has(key) || undefined}>
            <FieldLabel htmlFor={`need-${key}`}>{label}</FieldLabel>
            <OptionSelect id={`need-${key}`} aria-label={label} value={chosen[key] ?? ''} options={options} placeholder={`Choose ${n.input === 'integration' ? 'an' : 'a'} ${noun}`} disabled={options.length === 0} onValueChange={(v) => onChoose(key, v)} />
            {options.length === 0 ? (
              <FieldDescription>
                {n.input === 'integration' ? (
                  <>
                    There is no fitting integration yet.{' '}
                    <Link to={path('integrations')} className="oas:underline oas:underline-offset-2">
                      Add one under Integrations
                    </Link>{' '}
                    first.
                  </>
                ) : (
                  'No repository is added yet.'
                )}
              </FieldDescription>
            ) : null}
            {missing.has(key) ? <FieldError>{`Choose ${n.input === 'integration' ? 'an' : 'a'} ${noun}.`}</FieldError> : null}
          </div>
        );
      })}
    </FieldSet>
  );
}

function Fields({ templates, workflows, repositories, connections, integrations, onCreated, onCancel }: Loaded & { onCreated: (workflow: Workflow, blank: boolean) => void; onCancel: () => void }) {
  const create = useCreateWorkflow();
  const [source, setSource] = useState<string>();
  const [attach, setAttach] = useState<ReadonlySet<string>>(new Set());
  const taken = useMemo(() => workflows.map((w) => w.name), [workflows]);
  const chosen = source ?? templates[0]?.id ?? BLANK;

  const base = useMemo(() => startOf(templates, taken, chosen), [templates, taken, chosen]);
  const settings = useMemo(() => readSettings(base), [base]);
  const schema = useMemo(() => z.object({ name: z.string().trim().min(1, 'Give the workflow a name.') }).extend(formSchema(settings).shape), [settings]);
  const fields = useMemo(() => new Set(settings.filter((s) => s.editable).map((s) => s.name)), [settings]);
  const values = useMemo(() => initialOf(templates, taken, chosen), [templates, taken, chosen]);
  const refs = repositories.filter((r) => attach.has(r.id));
  // A template for events from outside the forge listens to no repository.
  const itemless = startsWithoutItem(base);
  const needs = useMemo(() => needsOf(base), [base]);
  // A setting that is only a placeholder for something the person picks is asked for above, not as text.
  const asked = useMemo(() => settings.filter((s) => !needs.some((n) => n.setting === s.name)), [settings, needs]);
  const [chosenNeeds, setChosenNeeds] = useState<Record<string, string>>({});
  const [missing, setMissing] = useState<ReadonlySet<string>>(new Set());

  const form = useSchemaForm({
    schema,
    values,
    onSubmit: async (next) => {
      const known = refs.flatMap((r) => {
        const connection = connections.find((c) => c.id === r.connection_id);
        return connection ? [`${connection.name}:${r.full_name}`] : [];
      });
      const absent = needs.filter((n) => !chosenNeeds[needKey(n)]);
      setMissing(new Set(absent.map(needKey)));
      if (absent.length > 0) return;
      const definition = applyNeeds(applySettings(structuredClone(base), next.settings), needs, chosenNeeds);
      definition.name = next.name.trim();
      definition.repositories = itemless ? [] : known;
      try {
        const saved = await create.mutateAsync({ definition });
        onCreated(saved, chosen === BLANK);
      } catch (error) {
        const placed = problemFields(problemsOf(error), fields);
        const nameError = errorFor(error, 'name');
        if (nameError) placed.name = nameError;
        throw Object.keys(placed).length > 0 ? withFieldErrors(error, placed) : error;
      }
    },
  });

  const unplaced = problemsOf(create.error).filter((p) => !fields.has(settingOf(p.path) ?? ''));

  return (
    <Form form={form} guard={false} layout="row" className="oas:contents">
      <DialogBody className="oas:flex oas:flex-col oas:gap-5">
        <FormServerAlert title="Could not create the workflow" />
        {unplaced.length > 1 ? <ProblemList problems={unplaced} title="The server refused the workflow" /> : null}
        <FieldSet className="oas:gap-3">
          <FieldLegend variant="label">Start from</FieldLegend>
          <RadioGroup
            value={chosen}
            onValueChange={(next) => {
              setSource(next);
              setChosenNeeds({});
              setMissing(new Set());
              // The next template's fields replace these, whatever was typed into them.
              form.reset(initialOf(templates, taken, next), { keepDirtyValues: false });
            }}
            aria-label="Start from"
            className="oas:gap-1.5"
          >
            {templates.map((t) => (
              <div key={t.id} className="oas:flex oas:items-start oas:gap-2 oas:rounded-lg oas:border oas:px-3 oas:py-2">
                <RadioGroupItem value={t.id} id={`new-workflow-${t.id}`} className="oas:mt-0.5" />
                <label htmlFor={`new-workflow-${t.id}`} className="oas:flex-1 oas:text-sm">
                  <span className="oas:block oas:font-medium">{t.name}</span>
                  {chosen === t.id ? <span className="oas:block oas:text-muted-foreground">{t.description}</span> : null}
                </label>
              </div>
            ))}
            <div className="oas:flex oas:items-start oas:gap-2 oas:rounded-lg oas:border oas:px-3 oas:py-2">
              <RadioGroupItem value={BLANK} id="new-workflow-blank" className="oas:mt-0.5" />
              <label htmlFor="new-workflow-blank" className="oas:flex-1 oas:text-sm">
                <span className="oas:block oas:font-medium">Blank</span>
                {chosen === BLANK ? <span className="oas:block oas:text-muted-foreground">One agent step with a task of your own, which opens in the designer.</span> : null}
              </label>
            </div>
          </RadioGroup>
        </FieldSet>
        <TextField name="name" label="Name" description="Must differ from the names of the other workflows." autoComplete="off" layout="stack" />
        {needs.length > 0 ? <NeedFields labels={Object.fromEntries(settings.map((x) => [x.name, x.label]))} needs={needs} chosen={chosenNeeds} missing={missing} integrations={integrations} repositories={repositories} connections={connections} onChoose={(k, v) => setChosenNeeds((cur) => ({ ...cur, [k]: v }))} /> : null}
        {itemless ? <p className="oas:text-sm oas:text-muted-foreground">This workflow is started from outside the forge, so it listens to no repository.</p> : <FieldSet className="oas:gap-2">
          <FieldLegend variant="label">Repositories</FieldLegend>
          <FieldDescription>Where it runs. You can change this later.</FieldDescription>
          {repositories.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">No repository is added yet.</p> : null}
          {repositories.map((r) => (
            <div key={r.id} className="oas:flex oas:items-center oas:gap-2 oas:text-sm">
              <Checkbox
                id={`new-workflow-repo-${r.id}`}
                checked={attach.has(r.id)}
                onCheckedChange={(on) =>
                  setAttach((prev) => {
                    const next = new Set(prev);
                    if (on === true) next.add(r.id);
                    else next.delete(r.id);
                    return next;
                  })
                }
              />
              <label htmlFor={`new-workflow-repo-${r.id}`}>{r.full_name}</label>
            </div>
          ))}
        </FieldSet>}
        {asked.length > 0 ? <SettingFields settings={asked} /> : null}
      </DialogBody>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onCancel} disabled={create.isPending}>
          Cancel
        </Button>
        <SubmitButton pending={create.isPending} pendingLabel="Creating...">
          Create workflow
        </SubmitButton>
      </DialogFooter>
    </Form>
  );
}

function Body({ onCreated, onCancel }: { onCreated: (workflow: Workflow, blank: boolean) => void; onCancel: () => void }) {
  const templates = useWorkflowTemplates();
  const workflows = useWorkflows();
  const repositories = useRepositories();
  const connections = useConnections();
  const integrations = useIntegrations();
  if (templates.isError || workflows.isError || repositories.isError || connections.isError || integrations.isError) {
    return (
      <DialogBody>
        <BackendErrorAlert title="Could not load the form" error={templates.error ?? workflows.error ?? repositories.error ?? connections.error ?? integrations.error} />
      </DialogBody>
    );
  }
  if (!templates.data || !workflows.data || !repositories.data || !connections.data || !integrations.data) {
    return (
      <DialogBody>
        <Skeleton className="oas:h-40 oas:w-full" />
      </DialogBody>
    );
  }
  return <Fields templates={templates.data} workflows={workflows.data} repositories={repositories.data} connections={connections.data} integrations={integrations.data} onCreated={onCreated} onCancel={onCancel} />;
}

export function NewWorkflowDialog({ open, onOpenChange, onCreated }: { open: boolean; onOpenChange: (open: boolean) => void; onCreated: (workflow: Workflow, blank: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>New workflow</DialogTitle>
          <DialogDescription>Start from a built-in template or from a blank one, then change it in its own page.</DialogDescription>
        </DialogHeader>
        <Body onCreated={onCreated} onCancel={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}
