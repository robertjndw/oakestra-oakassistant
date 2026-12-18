import {
  Button,
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Field,
  FieldLabel,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Skeleton,
} from '@oakestra/ui';
import { useState } from 'react';

import { type RunDetail, useRepositories, useWorkflows } from '../api';
import { BulkRun } from './bulk-run';
import { RunWorkflowForm, runTargets } from './run-workflow-form';

type Scope = 'one' | 'many';

/**
 * "Run now": the open issues of a repository to pick from, one or many, which is also how a backlog from
 * before the repository was added gets handled, since the poller never reports those issues. A run by
 * number stays one link away for what that list cannot offer: a pull request, a closed issue, or an
 * issue the workflow handled already.
 */
export function RunNowDialog({
  open,
  onOpenChange,
  workflowId,
  repositoryId,
  title = 'Run now',
  onStarted,
  onViewRuns,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Fixes the workflow, as on a workflow's own page. */
  workflowId?: string;
  /** Fixes the repository, as on a repository's own page. */
  repositoryId?: string;
  title?: string;
  onStarted: (run: RunDetail) => void;
  /** After a batch was started: show the runs of that workflow and repository. */
  onViewRuns: (workflowId: string, repositoryId: string) => void;
}) {
  const [chosen, setScope] = useState<Scope>();
  const workflows = useWorkflows();
  const fixed = workflowId ? workflows.data?.find((w) => w.id === workflowId) : undefined;
  const kinds = fixed ? runTargets(fixed.definition).kinds : undefined;
  // Which view opens depends on the workflow, so nothing is shown before it is known: a form that turns into a list would jump.
  const loading = !!workflowId && !workflows.data && !workflows.isError;
  // The list holds open issues, so a workflow that can only be about pull requests has nothing to offer it.
  const canList = workflowId ? !!kinds?.includes('issue') : true;
  const scope: Scope = canList ? (chosen ?? 'many') : 'one';
  const byNumber = kinds?.length === 1 ? 'Run on an issue by its number instead' : 'Run on an issue or pull request by its number instead';
  // Every open starts with the list again.
  const close = () => {
    setScope(undefined);
    onOpenChange(false);
  };
  return (
    <Dialog open={open} onOpenChange={(next) => (next ? onOpenChange(true) : close())}>
      <DialogContent
        size={scope === 'many' || loading ? 'lg' : undefined}
        className={scope === 'many' && !loading ? 'oas:flex oas:max-h-[min(46rem,calc(100dvh-2rem))] oas:flex-col' : undefined}
      >
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {scope === 'one'
              ? kinds?.length === 1
                ? `Start one run by hand on ${kinds[0] === 'pull' ? 'a pull request' : 'an issue'}.`
                : 'Start one run by hand on an issue or pull request.'
              : 'Pick the open issues to run on, one or many.'}
          </DialogDescription>
        </DialogHeader>
        {loading ? (
          <DialogBody aria-busy="true">
            <Skeleton className="oas:h-40 oas:w-full" />
          </DialogBody>
        ) : scope === 'one' ? (
          <>
            <RunWorkflowForm
              idPrefix="run-now"
              autoFocusNumber
              workflowId={workflowId}
              repositoryId={repositoryId}
              onStarted={(run) => {
                setScope(undefined);
                onStarted(run);
              }}
              onCancel={close}
            />
            {canList ? (
              <Button type="button" variant="link" size="sm" className="oas:-mt-2 oas:self-start oas:px-0" onClick={() => setScope('many')}>
                Back to the open issues
              </Button>
            ) : null}
          </>
        ) : (
          <>
            <ManyIssues
              workflowId={workflowId}
              repositoryId={repositoryId}
              onCancel={close}
              onViewRuns={(w, r) => {
                setScope(undefined);
                onViewRuns(w, r);
              }}
            />
            <Button type="button" variant="link" size="sm" className="oas:-mt-2 oas:self-start oas:px-0" onClick={() => setScope('one')}>
              {byNumber}
            </Button>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}

function ManyIssues({ workflowId, repositoryId, onCancel, onViewRuns }: { workflowId?: string; repositoryId?: string; onCancel: () => void; onViewRuns: (workflowId: string, repositoryId: string) => void }) {
  const repositories = useRepositories();
  const workflows = useWorkflows();
  const usableWorkflows = workflows.data?.filter((w) => w.enabled && w.repository_ids.length > 0) ?? [];
  const [pickedWorkflow, setWorkflow] = useState('');
  // Derived rather than initial state: the lists may still be loading when the scope is chosen.
  const workflow = workflowId ?? (pickedWorkflow || (usableWorkflows.length === 1 ? (usableWorkflows[0]?.id ?? '') : ''));
  const current = workflows.data?.find((w) => w.id === workflow);
  const usable = repositories.data?.filter((r) => r.enabled && (!current || current.repository_ids.includes(r.id))) ?? [];
  const [picked, setRepository] = useState('');
  const repository = repositoryId ?? (picked || (usable.length === 1 ? (usable[0]?.id ?? '') : ''));

  return (
    <>
      <div className="oas:flex oas:shrink-0 oas:flex-wrap oas:gap-4">
        {workflowId ? null : (
          <Field className="oas:min-w-56 oas:flex-1">
            <FieldLabel htmlFor="run-many-workflow">Workflow</FieldLabel>
            <Select
              value={workflow}
              onValueChange={(next) => {
                setWorkflow(next);
                setRepository('');
              }}
            >
              <SelectTrigger id="run-many-workflow" className="oas:w-full">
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
          </Field>
        )}
        {repositoryId ? null : (
          <Field className="oas:min-w-56 oas:flex-1">
            <FieldLabel htmlFor="run-many-repository">Repository</FieldLabel>
            <Select value={repository} onValueChange={setRepository}>
              <SelectTrigger id="run-many-repository" className="oas:w-full">
                <SelectValue placeholder="Choose a repository" />
              </SelectTrigger>
              <SelectContent>
                {usable.map((r) => (
                  <SelectItem key={r.id} value={r.id}>
                    {r.full_name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        )}
      </div>
      {repository && workflow ? (
        <BulkRun key={`${workflow}/${repository}`} workflowId={workflow} repositoryId={repository} workflowName={current?.name} onCancel={onCancel} onViewRuns={onViewRuns} />
      ) : (
        <>
          <DialogBody>
            <p className="oas:text-sm oas:text-muted-foreground">
              {usableWorkflows.length === 0 ? 'No workflow with a Repository trigger is switched on yet.' : 'Choose a workflow and a repository to list its open issues.'}
            </p>
          </DialogBody>
          <DialogFooter>
            <Button variant="outline" onClick={onCancel}>
              Cancel
            </Button>
          </DialogFooter>
        </>
      )}
    </>
  );
}
