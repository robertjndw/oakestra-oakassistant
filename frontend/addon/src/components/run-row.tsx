import { useAddonPath } from '@oakestra/dashboard-sdk';
import { cn, ConfirmDialog, DropdownMenuItem, Item, ItemActions, ItemContent, ItemTitle, MetaList, RelativeTime, RowMenu, stretchedLinkClassName } from '@oakestra/ui';
import { ArrowRightIcon, ExternalLinkIcon, RotateCcwIcon, SquareIcon } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';

import { errorText, isLiveRun, type Run, useCancelRun, useIsAdmin, useRetryRun, useWorkflowCatalog } from '../api';
import { eventOf } from '../designer/catalog';
import { RunStateBadge, safeHref, SubjectTitle, subjectName } from '../lib';
import { useRepositoryWording } from '../platforms/wording';

/** What the backend lets an admin do with a run in each state; the same rules as its 409s. */
export const canRetry = (run: Pick<Run, 'state'>) => run.state === 'failed' || run.state === 'cancelled';
export const canCancel = (run: Pick<Run, 'state'>) => isLiveRun(run.state);

/** The one line that says why a run ended the way it did, or what is wrong with it now. */
export function runReason(run: Run): string | undefined {
  if (run.problem && isLiveRun(run.state)) return run.problem;
  return run.state === 'running' || run.state === 'waiting' || run.state === 'done' ? undefined : run.reason || undefined;
}

/** Asks before a run is cancelled: its finally steps still run, but the rest of it cannot be resumed. */
export function CancelRunDialog({ name, ...props }: { name: string; open: boolean; onOpenChange: (open: boolean) => void; pending: boolean; error?: string; onConfirm: () => void }) {
  return (
    <ConfirmDialog
      {...props}
      title={`Cancel the run of ${name}?`}
      description="The step that is running is stopped and no further step starts; only the steps the workflow runs after a run (finally) still run. A cancelled run can be retried."
      confirmLabel="Cancel run"
      cancelLabel="Keep running"
      pendingLabel="Cancelling..."
      destructive
    />
  );
}

/**
 * A run row, shared by the Runs page and a workflow's Runs tab. Pass `repository` only when the list
 * mixes repositories, and `showWorkflow={false}` where the workflow is obvious.
 */
export function RunRow({ run, repository, showWorkflow = true }: { run: Run; repository?: string; showWorkflow?: boolean }) {
  const admin = useIsAdmin();
  const retry = useRetryRun();
  const cancel = useCancelRun();
  const [confirmCancel, setConfirmCancel] = useState(false);
  const catalog = useWorkflowCatalog().data;
  const path = useAddonPath();
  const { name: forge } = useRepositoryWording(run.repository_id || undefined);
  const href = safeHref(run.item?.url);
  const reason = runReason(run);
  const name = subjectName(run.item, run.workflow_name);
  return (
    <Item size="sm" className="oas:relative oas:flex-nowrap oas:gap-4">
      <ItemContent>
        <ItemTitle className="oas:w-full">
          <Link to={path('runs', run.id)} className={cn('oas:min-w-0 oas:truncate oas:rounded-sm', stretchedLinkClassName)}>
            <SubjectTitle subject={run.item} fallback={run.workflow_name} />
          </Link>
        </ItemTitle>
        <MetaList size="xs">
          {showWorkflow ? <span>{run.workflow_name}</span> : null}
          {repository ? <span>{repository}</span> : null}
          <RelativeTime value={run.created_at} />
          {run.dry_run ? <span>Dry run</span> : null}
          {!run.item && run.trigger_event ? <span>{(catalog && eventOf(catalog, run.trigger_event)?.title) || run.trigger_event}</span> : null}
          {run.automatic ? <span>Automatic</span> : null}
        </MetaList>
        {reason ? <p className={cn('oas:truncate oas:text-xs', run.state === 'failed' || run.problem ? 'oas:text-destructive' : 'oas:text-muted-foreground')}>{reason}</p> : null}
      </ItemContent>
      <span className="oas:w-28 oas:shrink-0">
        <RunStateBadge state={run.state} />
      </span>
      <ItemActions>
        <RowMenu label={`Actions for ${name}`}>
          <DropdownMenuItem asChild>
            <Link to={path('runs', run.id)}>
              <ArrowRightIcon aria-hidden /> Open run
            </Link>
          </DropdownMenuItem>
          {href ? (
            <DropdownMenuItem asChild>
              <a href={href} target="_blank" rel="noreferrer">
                <ExternalLinkIcon aria-hidden /> Open on {forge}
                <span className="oas:sr-only"> (opens in a new tab)</span>
              </a>
            </DropdownMenuItem>
          ) : null}
          {admin && canCancel(run) ? (
            <DropdownMenuItem onSelect={() => setConfirmCancel(true)}>
              <SquareIcon aria-hidden /> Cancel run
            </DropdownMenuItem>
          ) : null}
          {admin && canRetry(run) ? (
            <DropdownMenuItem onSelect={() => retry.mutate(run.id)}>
              <RotateCcwIcon aria-hidden /> Retry run
            </DropdownMenuItem>
          ) : null}
        </RowMenu>
      </ItemActions>
      <CancelRunDialog
        name={name}
        open={confirmCancel}
        onOpenChange={(open) => {
          setConfirmCancel(open);
          if (!open) cancel.reset();
        }}
        pending={cancel.isPending}
        error={cancel.error ? errorText(cancel.error) : undefined}
        onConfirm={() => cancel.mutate(run.id, { onSuccess: () => setConfirmCancel(false) })}
      />
    </Item>
  );
}
