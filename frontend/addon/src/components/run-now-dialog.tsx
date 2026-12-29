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
  OptionSelect,
  Skeleton,
  ToggleGroup,
  ToggleGroupItem,
} from '@oakestra/ui';
import { useState } from 'react';

import { type RunDetail, useRepositories, useWorkflowCatalog, useWorkflows } from '../api';
import { BulkRun } from './bulk-run';
import { defaultKind, ITEM_NOUN, type ItemKind, RunWorkflowForm, runTargets, SavedVersionNote, usableRepositoriesOf } from './run-workflow-form';

type Scope = 'one' | 'many';

/**
 * "Run now": the open issues or pull requests of a repository to pick from, one or many, which is also how
 * a backlog from before the repository was added gets handled, since the poller never reports those. A run
 * by number stays one link away for what that list cannot offer: something closed, or handled already.
 */
export function RunNowDialog({
  open,
  onOpenChange,
  workflowId,
  enabled,
  unsaved = false,
  onStarted,
  onViewRuns,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  workflowId: string;
  /** Whether the workflow is switched on; the server only accepts a dry run for one that is off. */
  enabled: boolean;
  /** The page has unsaved edits, which the run does not include. */
  unsaved?: boolean;
  onStarted: (run: RunDetail) => void;
  /** After a batch was started: show the runs of that workflow and repository. */
  onViewRuns: (workflowId: string, repositoryId: string) => void;
}) {
  const [chosen, setChosen] = useState<Scope>();
  const [pickedKind, setKind] = useState<ItemKind>();
  // The handled item to run on again; prefills the form.
  const [again, setAgain] = useState<{ repositoryId: string; number: number }>();
  const setScope = (scope: Scope | undefined, item?: { repositoryId: string; number: number }) => {
    setChosen(scope);
    setAgain(item);
  };
  const workflows = useWorkflows();
  const catalog = useWorkflowCatalog();
  const current = workflows.data?.find((w) => w.id === workflowId);
  const kinds = current ? runTargets(current.definition, catalog.data).kinds : undefined;
  // Which view opens depends on the workflow, so nothing is shown before it is known: a form that turns into a list would jump.
  const loading = workflows.isPending || catalog.isPending;
  const canList = !!kinds;
  const kind: ItemKind = pickedKind ?? (current ? defaultKind(current.definition, catalog.data) : 'issue');
  const scope: Scope = canList ? (chosen ?? 'many') : 'one';
  const byNumber = kinds?.length === 1 ? `Run on ${kind === 'pull' ? 'a pull request' : 'an issue'} by its number instead` : 'Run on an issue or pull request by its number instead';
  // Every open starts with the list again.
  const close = () => {
    setScope(undefined);
    setKind(undefined);
    onOpenChange(false);
  };
  return (
    <Dialog open={open} onOpenChange={(next) => (next ? onOpenChange(true) : close())}>
      <DialogContent
        size={scope === 'many' || loading ? 'lg' : undefined}
        className={scope === 'many' && !loading ? 'oas:flex oas:max-h-[min(46rem,calc(100dvh-2rem))] oas:flex-col' : undefined}
      >
        <DialogHeader>
          <DialogTitle>{current ? `Run ${current.name} now` : 'Run now'}</DialogTitle>
          <DialogDescription>
            {scope === 'one'
              ? kinds?.length === 1
                ? `Start one run by hand on ${kinds[0] === 'pull' ? 'a pull request' : 'an issue'}.`
                : 'Start one run by hand on an issue or pull request.'
              : `Pick the open ${ITEM_NOUN[kind]}s to run on, one or many.`}
          </DialogDescription>
        </DialogHeader>
        {unsaved && current ? <SavedVersionNote version={current.version} /> : null}
        {loading ? (
          <DialogBody aria-busy="true">
            <Skeleton className="oas:h-40 oas:w-full" />
          </DialogBody>
        ) : scope === 'one' ? (
          <>
            <RunWorkflowForm
              idPrefix="run-now"
              autoFocusNumber={!again}
              initial={{ kind, ...again }}
              workflowId={workflowId}
              enabled={enabled}
              onStarted={(run) => {
                setScope(undefined);
                onStarted(run);
              }}
              onCancel={close}
            />
            {canList ? (
              <Button type="button" variant="link" size="sm" className="oas:-mt-2 oas:self-start oas:px-0" onClick={() => setScope('many')}>
                Back to the open {ITEM_NOUN[kind]}s
              </Button>
            ) : null}
          </>
        ) : (
          <>
            <ManyItems
              workflowId={workflowId}
              kind={kind}
              onKindChange={kinds && kinds.length > 1 ? setKind : undefined}
              enabled={enabled}
              onCancel={close}
              onRunOne={(repositoryId, number) => setScope('one', number === undefined ? undefined : { repositoryId, number })}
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

function ManyItems({
  workflowId,
  kind,
  onKindChange,
  enabled,
  onCancel,
  onRunOne,
  onViewRuns,
}: {
  workflowId: string;
  kind: ItemKind;
  /** Absent when the workflow is only about one kind, so there is nothing to choose. */
  onKindChange?: (kind: ItemKind) => void;
  enabled: boolean;
  onCancel: () => void;
  onRunOne: (repositoryId: string, number?: number) => void;
  onViewRuns: (workflowId: string, repositoryId: string) => void;
}) {
  const repositories = useRepositories();
  const workflows = useWorkflows();
  const current = workflows.data?.find((w) => w.id === workflowId);
  const usable = usableRepositoriesOf(repositories.data ?? [], current);
  const [picked, setRepository] = useState('');
  // Derived rather than initial state: the list may still be loading when the scope is chosen.
  const repository = picked || (usable.length === 1 ? (usable[0]?.id ?? '') : '');

  return (
    <>
      <div className="oas:flex oas:shrink-0 oas:flex-wrap oas:gap-4">
        <Field className="oas:min-w-56 oas:flex-1">
          <FieldLabel htmlFor="run-many-repository">Repository</FieldLabel>
          <OptionSelect id="run-many-repository" className="oas:w-full" value={repository} options={usable.map((r) => ({ value: r.id, label: r.full_name }))} placeholder="Choose a repository" onValueChange={setRepository} />
        </Field>
        {onKindChange ? (
          <Field className="oas:w-fit">
            <FieldLabel id="run-many-kind-label">Run on</FieldLabel>
            <ToggleGroup
              type="single"
              variant="outline"
              aria-labelledby="run-many-kind-label"
              value={kind}
              // Radix reports '' when the active item is clicked again; a kind always stays set.
              onValueChange={(next) => next && onKindChange(next as ItemKind)}
              className="oas:w-fit"
            >
              <ToggleGroupItem value="issue" className="oas:px-4">
                Issues
              </ToggleGroupItem>
              <ToggleGroupItem value="pull" className="oas:px-4">
                Pull requests
              </ToggleGroupItem>
            </ToggleGroup>
          </Field>
        ) : null}
      </div>
      {repository ? (
        <BulkRun key={`${repository}:${kind}`} kind={kind} workflowId={workflowId} repositoryId={repository} enabled={enabled} onCancel={onCancel} onRunOne={(number) => onRunOne(repository, number)} onViewRuns={onViewRuns} />
      ) : (
        <>
          <DialogBody>
            <p className="oas:text-sm oas:text-muted-foreground">{usable.length === 0 ? 'Every repository of this workflow is paused. Resume one on its page under Integrations to run here.' : `Choose a repository to list its open ${ITEM_NOUN[kind]}s.`}</p>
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
