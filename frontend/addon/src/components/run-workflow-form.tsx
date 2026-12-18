import {
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Skeleton,
  SubmitButton,
  Switch,
  ToggleGroup,
  ToggleGroupItem,
} from '@oakestra/ui';
import { useState } from 'react';

import { type RunDetail, useRepositories, useStartRun, useWorkflows, type WorkflowDefinition } from '../api';
import { errorFor, formLevelError } from '../lib';
import { repositoryEvents } from '../designer/model';
import { useRepositoryWording } from '../platforms/wording';
import { BackendErrorAlert } from './backend-error';

export type ItemKind = 'issue' | 'pull';

/** Whether a workflow is about pull requests or issues, from what starts it. Issues when it cannot tell. */
export function defaultKind(definition: WorkflowDefinition): ItemKind {
  const first = repositoryEvents(definition).map((e) => e.match).find((m) => m.event || m.on);
  if (!first) return 'issue';
  if (first.on === 'pull' || first.event?.startsWith('pull.')) return 'pull';
  return 'issue';
}

const BOTH_KINDS: ItemKind[] = ['issue', 'pull'];

/**
 * The item kinds a manual run of the workflow can be about, from its repository events. A matcher's `on` wins, then the
 * event's prefix; comments, assignments to a workflow and anything unknown fit either kind, since offering a kind the
 * workflow cannot use is cheaper than hiding one it can.
 */
export function runTargets(definition: WorkflowDefinition): { kinds: ItemKind[] } {
  const found = new Set<ItemKind>();
  for (const { match } of repositoryEvents(definition)) {
    if (match.on === 'issue' || match.on === 'pull') found.add(match.on);
    else if (match.event?.startsWith('issue.')) found.add('issue');
    else if (match.event?.startsWith('pull.')) found.add('pull');
    else BOTH_KINDS.forEach((k) => found.add(k));
  }
  return { kinds: found.size === 0 ? BOTH_KINDS : BOTH_KINDS.filter((k) => found.has(k)) };
}

/** Starts one run of a workflow by hand on an issue or pull request. */
export function RunWorkflowForm({
  idPrefix,
  workflowId,
  repositoryId,
  forceDryRun = false,
  submitLabel = 'Start run',
  autoFocusNumber = false,
  onStarted,
  onCancel,
}: {
  idPrefix: string;
  /** Fixes the workflow, as on a workflow's own page. */
  workflowId?: string;
  /** Preselects the repository. */
  repositoryId?: string;
  /** The checklist's test run never posts, so it has no switch. */
  forceDryRun?: boolean;
  submitLabel?: string;
  /** Puts the cursor in the number field; for a form that is the point of its dialog. */
  autoFocusNumber?: boolean;
  onStarted: (run: RunDetail) => void;
  onCancel?: () => void;
}) {
  const repositories = useRepositories();
  const workflows = useWorkflows();
  const start = useStartRun();
  const [workflow, setWorkflow] = useState(workflowId ?? '');
  const [repository, setRepository] = useState(repositoryId ?? '');
  const [kind, setKind] = useState<ItemKind>();
  const [number, setNumber] = useState('');
  const [dryRun, setDryRun] = useState(true);
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const id = (field: string) => `${idPrefix}-${field}`;
  const error = (field: string, ...backend: string[]) => (localError?.field === field ? localError.message : errorFor(start.error, ...backend));
  const { name: forge } = useRepositoryWording(repository || undefined);

  if (repositories.isPending || workflows.isPending) return <Skeleton className="oas:h-32 oas:w-full" />;
  if (repositories.isError || workflows.isError) {
    return <BackendErrorAlert title="Could not load the form" error={repositories.error ?? workflows.error} />;
  }
  // A disabled workflow refuses runs, and a repository can only run what listens there.
  const usableWorkflows = workflows.data.filter((w) => w.enabled && w.repository_ids.length > 0);
  const chosenWorkflow = workflowId ?? (workflow || (usableWorkflows.length === 1 ? (usableWorkflows[0]?.id ?? '') : ''));
  const current = workflows.data.find((w) => w.id === chosenWorkflow);
  const usableRepositories = repositories.data.filter((r) => r.enabled && (!current || current.repository_ids.includes(r.id)));
  const chosenRepository = repository || (usableRepositories.length === 1 ? (usableRepositories[0]?.id ?? '') : '');
  const kinds = current ? runTargets(current.definition).kinds : BOTH_KINDS;
  // With one possible kind the label and the kind sent come from the same place; defaultKind only preselects between two.
  const kindFixed = kinds.length === 1;
  const chosenKind: ItemKind = kindFixed ? (kinds[0] ?? 'issue') : kind ?? (current ? defaultKind(current.definition) : 'issue');
  // On a workflow's own page the repository it runs on is no question when there is only one.
  const silentRepository = workflowId && usableRepositories.length === 1 ? usableRepositories[0] : undefined;
  const noun = kindFixed ? (chosenKind === 'pull' ? "pull request's" : "issue's") : 'number of the issue or pull request';
  const numberLabel = kindFixed ? (chosenKind === 'pull' ? 'Pull request number' : 'Issue number') : 'Number';

  function fail(field: string, message: string) {
    setLocalError({ field, message });
    document.getElementById(id(field))?.focus();
  }

  function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    const n = Number(number);
    if (!chosenWorkflow) return fail('workflow', 'Choose a workflow.');
    if (!chosenRepository) return fail('repository', 'Choose a repository.');
    if (!/^\d+$/.test(number.trim()) || !Number.isInteger(n) || n <= 0) {
      return fail('number', `Enter the ${noun}${kindFixed ? ' number' : ''}, for example 42. It is shown after the # in its title.`);
    }
    start.mutate({ workflowId: chosenWorkflow, repository_id: chosenRepository, kind: chosenKind, number: n, dry_run: forceDryRun || dryRun }, { onSuccess: onStarted });
  }

  return (
    <form onSubmit={submit} noValidate className="oas:space-y-4">
      <FieldGroup className="oas:gap-4">
        <BackendErrorAlert title="Could not start the run" error={formLevelError(start.error, 'repository_id', 'kind', 'number')} />
        {silentRepository ? <p className="oas:text-sm oas:text-muted-foreground">Runs on {silentRepository.full_name}.</p> : null}
        {workflowId ? null : (
          <Field data-invalid={!!error('workflow')}>
            <FieldLabel htmlFor={id('workflow')}>Workflow</FieldLabel>
            <Select
              value={chosenWorkflow}
              onValueChange={(next) => {
                setWorkflow(next);
                setKind(undefined);
                setRepository('');
              }}
            >
              <SelectTrigger id={id('workflow')} className="oas:w-full" aria-invalid={!!error('workflow')}>
                <SelectValue placeholder="Choose a workflow" />
              </SelectTrigger>
              <SelectContent>
                {usableWorkflows.map((w) => (
                  <SelectItem key={w.id} value={w.id}>
                    {w.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {usableWorkflows.length === 0 ? <FieldDescription>No workflow with a Repository trigger is switched on yet. Create one on the Workflows page.</FieldDescription> : <FieldDescription>{current?.description}</FieldDescription>}
            <FieldError>{error('workflow')}</FieldError>
          </Field>
        )}
        {silentRepository ? (
          <FieldError>{error('repository', 'repository_id')}</FieldError>
        ) : (
          <Field data-invalid={!!error('repository', 'repository_id')}>
            <FieldLabel htmlFor={id('repository')}>Repository</FieldLabel>
            <Select value={chosenRepository} onValueChange={setRepository}>
              <SelectTrigger id={id('repository')} className="oas:w-full" aria-invalid={!!error('repository', 'repository_id')}>
                <SelectValue placeholder="Choose a repository" />
              </SelectTrigger>
              <SelectContent>
                {usableRepositories.map((r) => (
                  <SelectItem key={r.id} value={r.id}>
                    {r.full_name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {usableRepositories.length === 0 ? <FieldDescription>{current ? 'This workflow runs on no repository that is switched on.' : 'No repository is switched on yet. Add one first.'}</FieldDescription> : null}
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
        {forceDryRun ? null : (
          <Field orientation="horizontal">
            <Switch id={id('dry-run')} checked={dryRun} onCheckedChange={setDryRun} />
            <div className="oas:space-y-1">
              <FieldLabel htmlFor={id('dry-run')}>Dry run</FieldLabel>
              <FieldDescription>
                {dryRun
                  ? `Nothing is posted to ${forge}. You only see what would have been written.`
                  : `The workflow writes to ${forge} as its steps say.`}
              </FieldDescription>
            </div>
          </Field>
        )}
      </FieldGroup>
      <div className="oas:flex oas:gap-2">
        <SubmitButton pending={start.isPending} pendingLabel="Starting..." disabled={usableRepositories.length === 0}>
          {submitLabel}
        </SubmitButton>
        {onCancel ? (
          <Button type="button" variant="outline" onClick={onCancel} disabled={start.isPending}>
            Cancel
          </Button>
        ) : null}
      </div>
    </form>
  );
}
