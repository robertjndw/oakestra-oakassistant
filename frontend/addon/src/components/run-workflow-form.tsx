import {
  Alert,
  AlertDescription,
  Button,
  DisabledReason,
  DialogFooter,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  OptionSelect,
  Skeleton,
  SubmitButton,
  Switch,
  ToggleGroup,
  ToggleGroupItem,
} from '@oakestra/ui';
import { InfoIcon } from 'lucide-react';
import { useState } from 'react';

import { type Catalog, type Match, type Repository, type RunDetail, useRepositories, useStartRun, useWorkflowCatalog, useWorkflows, type Workflow, type WorkflowDefinition } from '../api';
import { errorFor, formLevelError } from '../lib';
import { eventOf } from '../designer/catalog';
import { repositoryEvents } from '../designer/model';
import { BackendErrorAlert } from './backend-error';

export type ItemKind = 'issue' | 'pull';

/** What a run is about, in words. */
export const ITEM_NOUN: Record<ItemKind, string> = { issue: 'issue', pull: 'pull request' };

/** The item a matcher is about: its `on`, else what the catalog says its event brings. */
const itemOf = (match: Match, catalog: Catalog | undefined): string | undefined => match.on ?? (catalog ? eventOf(catalog, match.event)?.item : undefined);

/** Whether a workflow is about pull requests or issues, from what starts it. Issues when it cannot tell. */
export function defaultKind(definition: WorkflowDefinition, catalog: Catalog | undefined): ItemKind {
  const first = repositoryEvents(definition).map((e) => e.match).find((m) => m.event || m.on);
  return first && itemOf(first, catalog) === 'pull' ? 'pull' : 'issue';
}

const BOTH_KINDS: ItemKind[] = ['issue', 'pull'];

/**
 * The item kinds a manual run of the workflow can be about, from its repository events. Comments, starts by a
 * workflow and anything unknown (all of it without a catalog) fit either kind, since offering a kind the workflow
 * cannot use is cheaper than hiding one it can.
 */
export function runTargets(definition: WorkflowDefinition, catalog: Catalog | undefined): { kinds: ItemKind[] } {
  const found = new Set<ItemKind>();
  for (const { match } of repositoryEvents(definition)) {
    const item = itemOf(match, catalog);
    if (item === 'issue' || item === 'pull') found.add(item);
    else BOTH_KINDS.forEach((k) => found.add(k));
  }
  return { kinds: found.size === 0 ? BOTH_KINDS : BOTH_KINDS.filter((k) => found.has(k)) };
}

/** The repositories a run of the workflow can go to: not paused, and listened to by the workflow when it is known. */
export function usableRepositoriesOf(repositories: Repository[], workflow: Workflow | undefined): Repository[] {
  return repositories.filter((r) => r.enabled && (!workflow || workflow.repository_ids.includes(r.id)));
}

const DRY_RUN_ONLY = 'The workflow is switched off, so only a dry run can start.';

/** The dry-run switch of every manual run form. A switched-off workflow only accepts a dry run, so there it stays on and cannot be changed. */
export function DryRunSwitch({ id, checked, onCheckedChange, locked = false, className }: { id: string; checked: boolean; onCheckedChange: (on: boolean) => void; locked?: boolean; className?: string }) {
  const on = locked || checked;
  const control = <Switch id={id} checked={on} onCheckedChange={onCheckedChange} disabled={locked} />;
  return (
    <Field orientation="horizontal" className={className}>
      {locked ? <DisabledReason reason={DRY_RUN_ONLY}>{control}</DisabledReason> : control}
      <div className="oas:space-y-1">
        <FieldLabel htmlFor={id}>Dry run</FieldLabel>
        <FieldDescription>{locked ? DRY_RUN_ONLY : on ? 'Nothing is written. You only see what would have been done.' : 'The workflow acts as its steps say.'}</FieldDescription>
      </div>
    </Field>
  );
}

/** Shown when the page has unsaved edits: a run always takes the saved version. */
export function SavedVersionNote({ version }: { version: number }) {
  return (
    <Alert variant="info">
      <InfoIcon aria-hidden />
      <AlertDescription>You have unsaved changes. This runs the saved version {version}.</AlertDescription>
    </Alert>
  );
}

/** Starts one run of a workflow by hand on an issue or pull request. */
export function RunWorkflowForm({
  idPrefix,
  workflowId,
  enabled = true,
  forceDryRun = false,
  submitLabel = 'Start run',
  autoFocusNumber = false,
  initial,
  onStarted,
  onCancel,
}: {
  idPrefix: string;
  /** Fixes the workflow, as on a workflow's own page. */
  workflowId?: string;
  /** Whether the workflow is switched on; the server only accepts a dry run for one that is off. */
  enabled?: boolean;
  /** The checklist's test run never posts, so it has no switch. */
  forceDryRun?: boolean;
  submitLabel?: string;
  /** Puts the cursor in the number field; for a form that is the point of its dialog. */
  autoFocusNumber?: boolean;
  /** What was picked elsewhere, to start from. */
  initial?: { kind: ItemKind; repositoryId?: string; number?: number };
  onStarted: (run: RunDetail) => void;
  onCancel?: () => void;
}) {
  const repositories = useRepositories();
  const workflows = useWorkflows();
  // The catalog only narrows the kinds on offer, so the form still works when it fails to load.
  const catalog = useWorkflowCatalog();
  const start = useStartRun();
  const [workflow, setWorkflow] = useState(workflowId ?? '');
  const [repository, setRepository] = useState(initial?.repositoryId ?? '');
  const [kind, setKind] = useState<ItemKind | undefined>(initial?.kind);
  const [number, setNumber] = useState(initial?.number === undefined ? '' : String(initial.number));
  const [dryRun, setDryRun] = useState(true);
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const id = (field: string) => `${idPrefix}-${field}`;
  const error = (field: string, ...backend: string[]) => (localError?.field === field ? localError.message : errorFor(start.error, ...backend));

  if (repositories.isPending || workflows.isPending || catalog.isPending) return <Skeleton className="oas:h-32 oas:w-full" />;
  if (repositories.isError || workflows.isError) {
    return <BackendErrorAlert title="Could not load the form" error={repositories.error ?? workflows.error} />;
  }
  // A disabled workflow refuses runs, and a repository can only run what listens there.
  const usableWorkflows = workflows.data.filter((w) => w.enabled && w.repository_ids.length > 0);
  const chosenWorkflow = workflowId ?? (workflow || (usableWorkflows.length === 1 ? (usableWorkflows[0]?.id ?? '') : ''));
  const current = workflows.data.find((w) => w.id === chosenWorkflow);
  const usableRepositories = usableRepositoriesOf(repositories.data, current);
  const chosenRepository = repository || (usableRepositories.length === 1 ? (usableRepositories[0]?.id ?? '') : '');
  const kinds = current ? runTargets(current.definition, catalog.data).kinds : BOTH_KINDS;
  // With one possible kind the label and the kind sent come from the same place; defaultKind only preselects between two.
  const kindFixed = kinds.length === 1;
  const chosenKind: ItemKind = kindFixed ? (kinds[0] ?? 'issue') : kind ?? (current ? defaultKind(current.definition, catalog.data) : 'issue');
  // On a workflow's own page the repository it runs on is no question when there is only one.
  const silentRepository = workflowId && usableRepositories.length === 1 ? usableRepositories[0] : undefined;
  const noun = kindFixed ? (chosenKind === 'pull' ? "pull request's" : "issue's") : 'number of the issue or pull request';
  const numberLabel = kindFixed ? (chosenKind === 'pull' ? 'Pull request number' : 'Issue number') : 'Number';

  // A repository is paused from its own page (stored as enabled: false), so that is where the way back is.
  const noRepository = current ? 'Every repository of this workflow is paused. Resume one on its page under Integrations to run here.' : 'Every repository is paused or none is added yet. Resume or add one under Integrations.';

  function fail(field: string, message: string) {
    setLocalError({ field, message });
    document.getElementById(id(field))?.focus();
  }

  function send(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    const n = Number(number);
    if (!chosenWorkflow) return fail('workflow', 'Choose a workflow.');
    if (!chosenRepository) return fail('repository', 'Choose a repository.');
    if (!/^\d+$/.test(number.trim()) || !Number.isInteger(n) || n <= 0) {
      return fail('number', `Enter the ${noun}${kindFixed ? ' number' : ''}, for example 42. It is shown after the # in its title.`);
    }
    start.mutate({ workflowId: chosenWorkflow, repository_id: chosenRepository, kind: chosenKind, number: n, dry_run: forceDryRun || !enabled || dryRun }, { onSuccess: onStarted });
  }

  const submitButton = (
    <DisabledReason className="oas:w-fit" reason={usableRepositories.length === 0 ? noRepository : undefined}>
      <SubmitButton pending={start.isPending} pendingLabel="Starting..." disabled={usableRepositories.length === 0}>
        {submitLabel}
      </SubmitButton>
    </DisabledReason>
  );

  return (
    <form onSubmit={send} noValidate className="oas:space-y-4">
      <FieldGroup className="oas:gap-4">
        <BackendErrorAlert title="Could not start the run" error={formLevelError(start.error, 'repository_id', 'kind', 'number')} />
        {silentRepository ? <p className="oas:text-sm oas:text-muted-foreground">Runs on {silentRepository.full_name}.</p> : null}
        {workflowId ? null : (
          <Field data-invalid={!!error('workflow')}>
            <FieldLabel htmlFor={id('workflow')}>Workflow</FieldLabel>
            <OptionSelect
              id={id('workflow')}
              className="oas:w-full"
              aria-invalid={!!error('workflow')}
              value={chosenWorkflow}
              options={usableWorkflows.map((w) => ({ value: w.id, label: w.name }))}
              placeholder="Choose a workflow"
              onValueChange={(next) => {
                setWorkflow(next);
                setKind(undefined);
                setRepository('');
              }}
            />
            {usableWorkflows.length === 0 ? <FieldDescription>No workflow with a Repository trigger is switched on yet. Create one on the Workflows page.</FieldDescription> : <FieldDescription>{current?.description}</FieldDescription>}
            <FieldError>{error('workflow')}</FieldError>
          </Field>
        )}
        {silentRepository ? (
          <FieldError>{error('repository', 'repository_id')}</FieldError>
        ) : (
          <Field data-invalid={!!error('repository', 'repository_id')}>
            <FieldLabel htmlFor={id('repository')}>Repository</FieldLabel>
            <OptionSelect
              id={id('repository')}
              className="oas:w-full"
              aria-invalid={!!error('repository', 'repository_id')}
              value={chosenRepository}
              options={usableRepositories.map((r) => ({ value: r.id, label: r.full_name }))}
              placeholder="Choose a repository"
              onValueChange={setRepository}
            />
            {usableRepositories.length === 0 ? <FieldDescription>{noRepository}</FieldDescription> : null}
            <FieldError>{error('repository', 'repository_id')}</FieldError>
          </Field>
        )}
        {kindFixed ? (
          <FieldError>{errorFor(start.error, 'kind')}</FieldError>
        ) : (
          <Field>
            <FieldLabel id={id('kind-label')}>It is a</FieldLabel>
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              aria-labelledby={id('kind-label')}
              value={chosenKind}
              // Radix reports '' when the active item is clicked again; a kind always stays set.
              onValueChange={(next) => next && setKind(next as ItemKind)}
              className="oas:w-fit"
            >
              <ToggleGroupItem value="issue" className="oas:px-4">
                Issue
              </ToggleGroupItem>
              <ToggleGroupItem value="pull" className="oas:px-4">
                Pull request
              </ToggleGroupItem>
            </ToggleGroup>
            <FieldError>{errorFor(start.error, 'kind')}</FieldError>
          </Field>
        )}
        <Field data-invalid={!!error('number')}>
          <FieldLabel htmlFor={id('number')}>{numberLabel}</FieldLabel>
          <Input
            id={id('number')}
            inputMode="numeric"
            value={number}
            onChange={(e) => setNumber(e.target.value)}
            placeholder="42"
            autoComplete="off"
            // The form is a dialog's whole point, so the cursor belongs in its one required field.
            // eslint-disable-next-line jsx-a11y/no-autofocus
            autoFocus={autoFocusNumber}
            aria-invalid={!!error('number')}
          />
          <FieldError>{error('number')}</FieldError>
        </Field>
        {forceDryRun ? null : <DryRunSwitch id={id('dry-run')} checked={dryRun} onCheckedChange={setDryRun} locked={!enabled} />}
      </FieldGroup>
      {/* In a dialog the buttons sit in its footer, Cancel first; on a page (the setup's test run) the one button stays with the form. */}
      {onCancel ? (
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onCancel} disabled={start.isPending}>
            Cancel
          </Button>
          {submitButton}
        </DialogFooter>
      ) : (
        submitButton
      )}
    </form>
  );
}
