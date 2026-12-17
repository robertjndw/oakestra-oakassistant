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
  FieldSet,
  RadioGroup,
  RadioGroupItem,
  Skeleton,
  SubmitButton,
} from '@oakestra/ui';
import { Form, FormServerAlert, TextField, useSchemaForm } from '@oakestra/ui/form';
import { useMemo, useState } from 'react';
import { z } from 'zod';

import { type Connection, type Repository, type Workflow, type WorkflowDefinition, type WorkflowTemplate, useConnections, useCreateWorkflow, useRepositories, useWorkflows, useWorkflowTemplates } from '../api';
import { errorFor } from '../lib';
import { applySettings, formSchema, formValues, problemFields, readSettings, settingOf, withFieldErrors } from '../workflows/settings';
import { linkEnrichment, uniqueName } from '../workflows/templates';
import { BackendErrorAlert } from './backend-error';
import { ProblemList, problemsOf } from './problem-list';
import { SettingFields } from './workflow-settings';

const BLANK = '__blank';

/** What a blank workflow starts as: valid, and obviously a placeholder to edit in the Definition tab. */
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

function Fields({ templates, workflows, repositories, connections, onCreated, onCancel }: Loaded & { onCreated: (workflow: Workflow) => void; onCancel: () => void }) {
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

  const form = useSchemaForm({
    schema,
    values,
    onSubmit: async (next) => {
      const known = refs.flatMap((r) => {
        const connection = connections.find((c) => c.id === r.connection_id);
        return connection ? [`${connection.name}:${r.full_name}`] : [];
      });
      const definition = structuredClone(base);
      definition.name = next.name.trim();
      definition.repositories = known;
      try {
        const saved = await create.mutateAsync({ definition: applySettings(definition, next.settings) });
        onCreated(saved);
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
                {chosen === BLANK ? <span className="oas:block oas:text-muted-foreground">One agent step with a task of your own. You write the rest in the YAML.</span> : null}
              </label>
            </div>
          </RadioGroup>
        </FieldSet>
        <TextField name="name" label="Name" description="Must differ from the names of the other workflows." autoComplete="off" layout="stack" />
        <FieldSet className="oas:gap-2">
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
        </FieldSet>
        {settings.length > 0 ? <SettingFields settings={settings} /> : null}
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

function Body({ onCreated, onCancel }: { onCreated: (workflow: Workflow) => void; onCancel: () => void }) {
  const templates = useWorkflowTemplates();
  const workflows = useWorkflows();
  const repositories = useRepositories();
  const connections = useConnections();
  if (templates.isError || workflows.isError || repositories.isError || connections.isError) {
    return (
      <DialogBody>
        <BackendErrorAlert title="Could not load the form" error={templates.error ?? workflows.error ?? repositories.error ?? connections.error} />
      </DialogBody>
    );
  }
  if (!templates.data || !workflows.data || !repositories.data || !connections.data) {
    return (
      <DialogBody>
        <Skeleton className="oas:h-40 oas:w-full" />
      </DialogBody>
    );
  }
  return <Fields templates={templates.data} workflows={workflows.data} repositories={repositories.data} connections={connections.data} onCreated={onCreated} onCancel={onCancel} />;
}

export function NewWorkflowDialog({ open, onOpenChange, onCreated }: { open: boolean; onOpenChange: (open: boolean) => void; onCreated: (workflow: Workflow) => void }) {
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
