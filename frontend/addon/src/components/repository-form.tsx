import {
  Alert,
  AlertDescription,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
  Input,
  RadioGroup,
  RadioGroupItem,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Skeleton,
  SubmitButton,
} from '@oakestra/ui';
import { useNotify } from '@oakestra/dashboard-sdk';
import { LockIcon } from 'lucide-react';
import { useState } from 'react';

import {
  type Repository,
  useConnections,
  useCreateRepository,
  useCreateWorkflow,
  useDiscovery,
  useWorkflows,
  useWorkflowTemplates,
} from '../api';
import { errorFor, formLevelError } from '../lib';
import { useWording } from '../platforms/wording';
import { BackendErrorAlert } from './backend-error';
import { planTemplates, startsWithoutItem } from '../workflows/templates';
import { WorkflowChoice } from './workflow-choice';

/**
 * Picks one of the repositories the connection can see and the workflows that run on it. The list
 * comes from asking the forge through the connection, so a repository cannot be misspelled.
 */
export function AddRepositoryForm({
  idPrefix,
  submitLabel = 'Add repository',
  onAdded,
  onCancel,
}: {
  idPrefix: string;
  submitLabel?: string;
  onAdded: (repository: Repository) => void | Promise<unknown>;
  onCancel?: () => void;
}) {
  const connections = useConnections();
  const workflows = useWorkflows();
  const templates = useWorkflowTemplates();
  const createWorkflow = useCreateWorkflow({ quiet: true });
  const notify = useNotify();
  const create = useCreateRepository();
  const [connectionId, setConnectionId] = useState<string>();
  const [selected, setSelected] = useState('');
  const [typed, setTyped] = useState('');
  const [filter, setFilter] = useState('');
  const [attach, setAttach] = useState<ReadonlySet<string>>();
  const [fromTemplates, setFromTemplates] = useState<ReadonlySet<string>>();
  const [busy, setBusy] = useState(false);
  const [localError, setLocalError] = useState<string>();

  const connection = connections.data?.find((c) => c.id === connectionId) ?? connections.data?.[0];
  const { name: forge, identity } = useWording(connection?.kind);
  const discovery = useDiscovery(connection?.id, true);
  const available = (discovery.data?.repositories ?? []).filter((r) => !r.added);
  const shown = available.filter((r) => r.full_name.toLowerCase().includes(filter.trim().toLowerCase()));
  const fullName = (typed.trim() || selected).trim();
  const id = (field: string) => `${idPrefix}-${field}`;

  if (connections.isError || workflows.isError || templates.isError) {
    return <BackendErrorAlert title="Could not load the form" error={connections.error ?? workflows.error ?? templates.error} />;
  }
  if (connections.isPending || workflows.isPending || templates.isPending || !workflows.data || !templates.data) return <Skeleton className="oas:h-40 oas:w-full" />;
  if (!connection) {
    return (
      <Alert variant="warning">
        <AlertDescription>Add a connection first. It is the first part of the setup checklist.</AlertDescription>
      </Alert>
    );
  }
  const existing = workflows.data;
  // A template that starts from outside the forge has no repository to attach to; the new workflow dialog offers it.
  const allTemplates = templates.data.filter((t) => !startsWithoutItem(t.definition));
  // Workflows that are switched off would only be attached to do nothing, so they start unchecked.
  const attached = attach ?? new Set(existing.filter((w) => w.enabled).map((w) => w.id));
  // All of them to start with: their settings only comment.
  const fromChosen = fromTemplates ?? new Set(allTemplates.map((t) => t.id));

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    if (!fullName) {
      setLocalError('Choose a repository from the list, or type its name as owner/name.');
      return;
    }
    if (!/^[^/\s]+\/[^/\s]+$/.test(fullName)) {
      setLocalError('Type the name as owner/name, for example oakestra/oakestra.');
      return;
    }
    setBusy(true);
    try {
      const picked = existing.length > 0 ? [...attached] : [];
      const repository = await create.mutateAsync({
        connection_id: (connection as { id: string }).id,
        full_name: fullName,
        workflows: picked,
      });
      if (existing.length === 0) {
        // The repository is added already: a template that fails must not look like a failed add.
        const chosen = allTemplates.filter((t) => fromChosen.has(t.id));
        const ref = `${(connection as { name: string }).name}:${repository.full_name}`;
        const failed: string[] = [];
        for (const plan of planTemplates(chosen, existing.map((w) => w.name), [ref])) {
          try {
            await createWorkflow.mutateAsync({ definition: plan.definition });
          } catch {
            failed.push(plan.name);
          }
        }
        if (failed.length > 0) {
          notify.warning(`${repository.full_name} was added, but these workflows could not be created: ${failed.join(', ')}. Create them on the Workflows page.`);
        }
      }
      await onAdded(repository);
    } catch {
      // Shown from create.error below.
    } finally {
      setBusy(false);
    }
  }

  const nameError = localError ?? errorFor(create.error, 'full_name');

  return (
    <form onSubmit={(event) => void submit(event)} noValidate className="oas:space-y-5">
      <FieldGroup className="oas:gap-5">
        <BackendErrorAlert
          title="Could not add the repository"
          error={formLevelError(create.error, 'full_name')}
        />
        {connections.data.length > 1 ? (
          <Field>
            <FieldLabel htmlFor={id('connection')}>Connection</FieldLabel>
            <Select value={connection.id} onValueChange={setConnectionId}>
              <SelectTrigger id={id('connection')} className="oas:w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {connections.data.map((c) => (
                  <SelectItem key={c.id} value={c.id}>
                    {c.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        ) : null}
        <FieldSet className="oas:gap-3" data-invalid={!!nameError}>
          <FieldLegend variant="label">Repository</FieldLegend>
          <FieldDescription>These are the repositories the {identity} was installed on.</FieldDescription>
          {discovery.isPending ? (
            <Skeleton className="oas:h-24 oas:w-full" />
          ) : discovery.isError ? (
            <BackendErrorAlert title="Could not list the repositories" error={discovery.error} />
          ) : available.length === 0 ? (
            <p className="oas:text-sm oas:text-muted-foreground">
              {discovery.data.repositories.length === 0
                ? `The ${identity} can see no repository yet. Install it on ${forge} first, or type a name below.`
                : `Every repository the ${identity} can see is added already.`}
            </p>
          ) : (
            <>
              {available.length > 8 ? (
                <Input
                  aria-label="Filter repositories"
                  placeholder="Filter by name"
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                />
              ) : null}
              <RadioGroup
                value={selected}
                onValueChange={(v) => {
                  setSelected(v);
                  setTyped('');
                  setLocalError(undefined);
                }}
                className="oas:max-h-56 oas:gap-1 oas:overflow-y-auto oas:rounded-lg oas:border oas:p-2"
                aria-label={`Repositories the ${identity} can see`}
              >
                {shown.map((r, i) => (
                  <div key={r.full_name} className="oas:flex oas:items-center oas:gap-2 oas:px-1 oas:py-1">
                    <RadioGroupItem value={r.full_name} id={`${id('repo')}-${i}`} />
                    <label htmlFor={`${id('repo')}-${i}`} className="oas:flex oas:flex-1 oas:items-center oas:gap-1.5 oas:text-sm">
                      {r.full_name}
                      {r.private ? <LockIcon className="oas:size-3 oas:text-muted-foreground" aria-label="private repository" /> : null}
                    </label>
                  </div>
                ))}
                {shown.length === 0 ? <p className="oas:p-2 oas:text-sm oas:text-muted-foreground">No repository matches.</p> : null}
              </RadioGroup>
              {discovery.data.truncated ? (
                <p className="oas:text-sm oas:text-muted-foreground">The list is cut off. Type the name below to add one that is missing.</p>
              ) : null}
            </>
          )}
          <Field data-invalid={!!nameError}>
            <FieldLabel htmlFor={id('typed')} className="oas:font-normal">
              Or type the name
            </FieldLabel>
            <Input
              id={id('typed')}
              value={typed}
              onChange={(e) => {
                setTyped(e.target.value);
                setLocalError(undefined);
              }}
              placeholder="owner/name"
              autoComplete="off"
              spellCheck={false}
              aria-invalid={!!nameError}
            />
            <FieldError>{nameError}</FieldError>
          </Field>
        </FieldSet>
        <FieldSet className="oas:gap-3">
          <FieldLegend variant="label">What should OakAssistant do here?</FieldLegend>
          <WorkflowChoice
            idPrefix={id('workflow')}
            workflows={existing}
            attached={attached}
            onAttachedChange={setAttach}
            templates={allTemplates}
            fromTemplates={fromChosen}
            onFromTemplatesChange={setFromTemplates}
          />
        </FieldSet>
      </FieldGroup>
      <div className="oas:flex oas:gap-2">
        <SubmitButton pending={busy} pendingLabel="Adding and checking...">
          {submitLabel}
        </SubmitButton>
        {onCancel ? (
          <Button type="button" variant="outline" onClick={onCancel} disabled={busy}>
            Cancel
          </Button>
        ) : null}
      </div>
    </form>
  );
}
