import { useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  Checkbox,
  cn,
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
  DialogBody,
  DialogFooter,
  EmptyState,
  FilterChips,
  plural,
  RelativeTime,
  Skeleton,
  StatusBadge,
} from '@oakestra/ui';
import { ArrowRightIcon, ChevronDownIcon, CircleCheckIcon, ExternalLinkIcon, InboxIcon, InfoIcon, TriangleAlertIcon } from 'lucide-react';
import { useMemo, useState } from 'react';
import { Link } from 'react-router';

import { type BackfillItem, type BackfillPlan, type BackfillResult, useBackfill, useBackfillPlan, useSettings } from '../api';
import { safeHref } from '../lib';
import { useRepositoryWording } from '../platforms';
import { upperFirst } from '../values';
import { BackendErrorAlert } from './backend-error';
import { LabelNames, LabelsRepository } from './label-picker';
import { DryRunSwitch, ITEM_NOUN, type ItemKind } from './run-workflow-form';

type Filter = 'todo' | 'unlabeled' | 'ready';

const queueable = (item: BackfillItem) => item.status === 'new' || item.status === 'failed';

/** Newest first, since people still look at the recent ones. */
const QUICK_PICKS = [10, 25, 50] as const;

/**
 * Runs a workflow on many open issues or pull requests of one repository at once, mostly to catch up on the ones
 * that existed before the repository was added: the poller never reports those. Lists what the forge
 * has open, greys out what was handled already, and starts the picked ones in one batch. Renders
 * the body and footer of the dialog it sits in.
 */
export function BulkRun({
  kind,
  workflowId,
  repositoryId,
  enabled,
  onCancel,
  onRunOne,
  onViewRuns,
}: {
  kind: ItemKind;
  workflowId: string;
  repositoryId: string;
  /** Whether the workflow is switched on; the server only accepts a dry run for one that is off. */
  enabled: boolean;
  onCancel: () => void;
  /** Opens the form for one item, filled in when a number is given. */
  onRunOne: (number?: number) => void;
  onViewRuns: (workflowId: string, repositoryId: string) => void;
}) {
  const { name: forge } = useRepositoryWording(repositoryId);
  const plan = useBackfillPlan(workflowId, repositoryId, kind, true);
  const backfill = useBackfill();
  const [result, setResult] = useState<BackfillResult>();
  const [dryRunResult, setDryRunResult] = useState(false);

  if (result) {
    return <BulkDone noun={ITEM_NOUN[kind]} result={result} dryRun={dryRunResult} onClose={onCancel} onViewRuns={() => onViewRuns(workflowId, repositoryId)} />;
  }
  if (plan.isPending) return <PlanSkeleton forge={forge} noun={ITEM_NOUN[kind]} />;
  if (plan.isError) {
    return (
      <>
        <DialogBody>
          <BackendErrorAlert title={`Could not read the open ${ITEM_NOUN[kind]}s from ${forge}`} error={plan.error} />
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onCancel}>
            Cancel
          </Button>
          <Button onClick={() => void plan.refetch()} pending={plan.isFetching}>
            Try again
          </Button>
        </DialogFooter>
      </>
    );
  }
  return (
    <LabelsRepository value={repositoryId}>
      <BulkPicker
        kind={kind}
        forge={forge}
        // A fresh plan (after a retry) starts a fresh selection, so nothing stale is queued.
        key={plan.dataUpdatedAt}
        plan={plan.data}
        locked={!enabled}
        pending={backfill.isPending}
        error={backfill.error}
        onCancel={onCancel}
        onRunOne={onRunOne}
        onSubmit={(numbers, dryRun) =>
          backfill.mutate(
            { workflowId, repository_id: repositoryId, kind, numbers, dry_run: dryRun },
            {
              onSuccess: (res) => {
                setDryRunResult(dryRun);
                setResult(res);
              },
            },
          )
        }
      />
    </LabelsRepository>
  );
}

function PlanSkeleton({ forge, noun }: { forge: string; noun: string }) {
  return (
    <DialogBody className="oas:space-y-3" aria-busy="true">
      <p className="oas:text-sm oas:text-muted-foreground">Reading the open {noun}s from {forge}...</p>
      <Skeleton className="oas:h-8 oas:w-72" />
      {Array.from({ length: 6 }, (_, i) => (
        <Skeleton key={i} className="oas:h-12 oas:w-full" />
      ))}
    </DialogBody>
  );
}

function BulkPicker({
  kind,
  forge,
  plan,
  locked,
  pending,
  error,
  onCancel,
  onRunOne,
  onSubmit,
}: {
  kind: ItemKind;
  forge: string;
  plan: BackfillPlan;
  locked: boolean;
  pending: boolean;
  error: unknown;
  onCancel: () => void;
  onRunOne: (number?: number) => void;
  onSubmit: (numbers: number[], dryRun: boolean) => void;
}) {
  const noun = ITEM_NOUN[kind];
  const settings = useSettings();
  const [filter, setFilter] = useState<Filter | null>(() => (plan.items.some(queueable) ? 'todo' : null));
  const [selected, setSelected] = useState<ReadonlySet<number>>(new Set());
  const [dryRun, setDryRun] = useState(true);

  const counts = useMemo(() => {
    const todo = plan.items.filter(queueable);
    return {
      todo: todo.length,
      unlabeled: todo.filter((i) => i.labels.length === 0).length,
      ready: todo.filter((i) => !i.draft).length,
      done: plan.items.filter((i) => i.status === 'done').length,
      active: plan.items.filter((i) => i.status === 'active').length,
    };
  }, [plan.items]);

  const visible = useMemo(() => {
    switch (filter) {
      case 'todo':
        return plan.items.filter(queueable);
      case 'unlabeled':
        return plan.items.filter((i) => queueable(i) && i.labels.length === 0);
      case 'ready':
        return plan.items.filter((i) => queueable(i) && !i.draft);
      default:
        return plan.items;
    }
  }, [plan.items, filter]);

  const pickable = visible.filter(queueable);
  const full = selected.size >= plan.max_batch;
  const allVisibleSelected = pickable.length > 0 && pickable.slice(0, plan.max_batch).every((i) => selected.has(i.number));

  function toggle(number: number, on: boolean) {
    setSelected((prev) => {
      const next = new Set(prev);
      if (on) {
        if (next.size < plan.max_batch) next.add(number);
      } else next.delete(number);
      return next;
    });
  }

  /** Replaces the selection with the newest `n` of what is in view, so a quick pick is predictable. */
  const pickNewest = (n: number) => setSelected(new Set(pickable.slice(0, Math.min(n, plan.max_batch)).map((i) => i.number)));

  const concurrency = settings.data?.max_concurrent_jobs;
  const verb = dryRun || locked ? 'Dry-run' : 'Run on';

  if (plan.items.length === 0) {
    return (
      <>
        <DialogBody>
          <EmptyState icon={<InboxIcon />} title={`No open ${noun}s`} description="There is nothing to catch up on in this repository." framed />
        </DialogBody>
        <DialogFooter>
          <Button onClick={onCancel}>Done</Button>
        </DialogFooter>
      </>
    );
  }

  return (
    <>
      <DialogBody className="oas:flex oas:min-h-0 oas:flex-1 oas:flex-col oas:gap-4">
        <p className="oas:text-sm oas:text-muted-foreground" aria-live="polite">
          {plural(plan.items.length, `open ${noun}`)}: <strong className="oas:font-medium oas:text-foreground">{counts.todo} not handled</strong>
          {counts.done > 0 ? `, ${counts.done} handled` : ''}
          {counts.active > 0 ? `, ${counts.active} in progress` : ''}.
        </p>
        {plan.truncated ? (
          <Alert variant="warning">
            <TriangleAlertIcon aria-hidden />
            <AlertTitle>Only the newest {noun}s are listed</AlertTitle>
            <AlertDescription>{upperFirst(forge)} returned as many open items as it allows in one listing. Older open {noun}s are not shown here.</AlertDescription>
          </Alert>
        ) : null}
        {counts.todo === 0 ? (
          <EmptyState
            icon={<CircleCheckIcon />}
            title={`Every open ${noun} was handled`}
            description={counts.active > 0 ? `${plural(counts.active, noun)} still in progress.` : 'Nothing left to catch up on.'}
            size="sm"
            framed
            actions={
              <Button variant="outline" size="sm" onClick={() => onRunOne()}>
                Run on one {noun} again
              </Button>
            }
          />
        ) : null}
        <div className="oas:flex oas:flex-wrap oas:items-center oas:justify-between oas:gap-2">
          <FilterChips
            label={`Which ${noun}s to show`}
            value={filter}
            onValueChange={(v) => setFilter(v)}
            allLabel="All open"
            options={[
              { value: 'todo', label: 'Not handled', count: counts.todo },
              kind === 'pull' ? { value: 'ready', label: 'Without drafts', count: counts.ready } : { value: 'unlabeled', label: 'Without labels', count: counts.unlabeled },
            ]}
          />
          {counts.todo === 0 ? null : (
            <div className="oas:flex oas:items-center oas:gap-1 oas:text-sm" role="group" aria-label="Quick selection">
              <span className="oas:text-muted-foreground">Select</span>
              {QUICK_PICKS.filter((n) => n < pickable.length).map((n) => (
                <Button key={n} variant="ghost" size="sm" onClick={() => pickNewest(n)}>
                  newest {n}
                </Button>
              ))}
              <Button variant="ghost" size="sm" onClick={() => (allVisibleSelected ? setSelected(new Set()) : pickNewest(plan.max_batch))} disabled={pickable.length === 0}>
                {allVisibleSelected ? 'none' : pickable.length > plan.max_batch ? `first ${plan.max_batch}` : 'all'}
              </Button>
            </div>
          )}
        </div>
        <ul aria-label={`Open ${noun}s`} className="oas:min-h-0 oas:flex-1 oas:divide-y oas:overflow-y-auto oas:rounded-md oas:border">
          {visible.length === 0 ? (
            <li className="oas:p-6 oas:text-center oas:text-sm oas:text-muted-foreground">No {noun} matches this filter.</li>
          ) : (
            visible.map((item) => (
              <ItemRow key={item.number} forge={forge} item={item} checked={selected.has(item.number)} disabled={!selected.has(item.number) && full} onCheckedChange={(on) => toggle(item.number, on)} onRunAgain={() => onRunOne(item.number)} />
            ))
          )}
        </ul>
        <BackendErrorAlert title="Could not start the runs" error={error} />
      </DialogBody>
      {counts.todo === 0 ? (
        <DialogFooter>
          <Button variant="outline" onClick={onCancel}>
            Done
          </Button>
        </DialogFooter>
      ) : (
        <DialogFooter className="oas:flex-col oas:items-stretch oas:gap-3 oas:sm:flex-row oas:sm:items-center oas:sm:justify-between">
          <DryRunSwitch id="backfill-dry-run" checked={dryRun} onCheckedChange={setDryRun} locked={locked} />
          <div className="oas:flex oas:flex-col oas:items-stretch oas:gap-1 oas:sm:items-end">
            <div className="oas:flex oas:gap-2">
              <Button variant="outline" onClick={onCancel} disabled={pending}>
                Cancel
              </Button>
              <Button onClick={() => onSubmit(orderOf(plan.items, selected), dryRun || locked)} disabled={selected.size === 0} pending={pending}>
                {selected.size === 0 ? `${verb} ${noun}s` : `${verb} ${plural(selected.size, noun)}`}
              </Button>
            </div>
            <p className="oas:text-xs oas:text-muted-foreground oas:sm:text-right">
              {selected.size === 0
                ? `Choose up to ${plan.max_batch} per batch.`
                : full
                  ? `That is the most for one batch (${plan.max_batch}).`
                  : concurrency
                    ? `One run per ${noun}, and its jobs go ${concurrency} at a time.`
                    : `One run per ${noun}.`}
            </p>
          </div>
        </DialogFooter>
      )}
    </>
  );
}

/** The plan's order (newest first), not the clicking order, so the queue reads like the list. */
const orderOf = (items: BackfillItem[], selected: ReadonlySet<number>) => items.filter((i) => selected.has(i.number)).map((i) => i.number);

const MAX_LABELS = 3;

function ItemRow({
  forge,
  item,
  checked,
  disabled,
  onCheckedChange,
  onRunAgain,
}: {
  forge: string;
  item: BackfillItem;
  checked: boolean;
  disabled: boolean;
  onCheckedChange: (on: boolean) => void;
  /** Handled items cannot be in a batch, so this opens the form for a single one. */
  onRunAgain: () => void;
}) {
  const path = useAddonPath();
  const href = safeHref(item.url);
  const pickable = queueable(item);
  const id = `backfill-item-${item.number}`;
  return (
    <li className={cn('oas:flex oas:items-start oas:gap-3 oas:px-3 oas:py-2.5', checked && 'oas:bg-muted/50')}>
      <Checkbox
        id={id}
        className="oas:mt-0.5"
        checked={pickable && checked}
        disabled={!pickable || disabled}
        onCheckedChange={(v) => onCheckedChange(v === true)}
        aria-describedby={`${id}-meta`}
      />
      <div className="oas:min-w-0 oas:flex-1 oas:space-y-1">
        <label htmlFor={id} className={cn('oas:block oas:truncate oas:text-sm', pickable ? 'oas:cursor-pointer' : 'oas:text-muted-foreground')}>
          <span className="oas:text-muted-foreground oas:tabular-nums">#{item.number}</span> {item.title}
        </label>
        <div id={`${id}-meta`} className="oas:flex oas:flex-wrap oas:items-center oas:gap-x-2 oas:gap-y-1 oas:text-xs oas:text-muted-foreground">
          <span>
            {item.author ? `${item.author}, ` : ''}
            <RelativeTime value={item.created_at} />
          </span>
          {item.draft ? <span>Draft</span> : null}
          {item.labels.length > 0 ? <LabelNames names={item.labels.slice(0, MAX_LABELS)} className="oas:h-5 oas:px-2 oas:font-normal" /> : null}
          {item.labels.length > MAX_LABELS ? <span>+{item.labels.length - MAX_LABELS}</span> : null}
        </div>
      </div>
      <div className="oas:flex oas:shrink-0 oas:items-center oas:gap-1">
        <StatusFor item={item} runHref={item.run_id ? path('runs', item.run_id) : undefined} />
        {item.status === 'done' ? (
          <Button variant="ghost" size="sm" onClick={onRunAgain}>
            Run again <span className="oas:sr-only">on #{item.number}</span>
          </Button>
        ) : null}
        {href ? (
          <Button asChild variant="ghost" size="icon" className="oas:size-7">
            <a href={href} target="_blank" rel="noreferrer" aria-label={`Open #${item.number} on ${forge} (opens in a new tab)`} title={`Open on ${forge}`}>
              <ExternalLinkIcon aria-hidden />
            </a>
          </Button>
        ) : null}
      </div>
    </li>
  );
}

function StatusFor({ item, runHref }: { item: BackfillItem; runHref?: string }) {
  const badge =
    item.status === 'done' ? (
      <StatusBadge tone="success">Handled</StatusBadge>
    ) : item.status === 'active' ? (
      <StatusBadge tone="info" pulse>
        In progress
      </StatusBadge>
    ) : item.status === 'failed' ? (
      <StatusBadge tone="warning">Last run failed</StatusBadge>
    ) : null;
  if (!badge) return null;
  return runHref ? (
    <Link to={runHref} className="oas:rounded-sm oas:hover:underline" title="Open the run">
      {badge}
    </Link>
  ) : (
    badge
  );
}

function BulkDone({ noun, result, dryRun, onClose, onViewRuns }: { noun: string; result: BackfillResult; dryRun: boolean; onClose: () => void; onViewRuns: () => void }) {
  const queued = result.started.length;
  const skipped = result.skipped.length;
  return (
    <>
      <DialogBody className="oas:space-y-4">
        {queued > 0 ? (
          <EmptyState
            icon={<CircleCheckIcon className="oas:text-success" />}
            title={dryRun ? `${plural(queued, 'dry run')} started` : `${plural(queued, 'run')} started`}
            description={
              dryRun
                ? 'Nothing is posted. Open a run once it is done to read what it would have written.'
                : 'Their jobs run a few at a time, and each run posts as it finishes.'
            }
          />
        ) : (
          <EmptyState icon={<InfoIcon />} title="Nothing was started" description={`Every ${noun} you picked was taken care of in the meantime.`} />
        )}
        {skipped > 0 ? (
          <Collapsible className="oas:rounded-md oas:border">
            <CollapsibleTrigger className="oas:group oas:flex oas:w-full oas:items-center oas:justify-between oas:px-3 oas:py-2 oas:text-sm">
              <span>{plural(skipped, noun)} skipped</span>
              <ChevronDownIcon className="oas:size-4 oas:transition-transform oas:group-data-[state=open]:rotate-180" aria-hidden />
            </CollapsibleTrigger>
            <CollapsibleContent>
              <ul className="oas:divide-y oas:border-t oas:text-sm">
                {result.skipped.map((s) => (
                  <li key={s.number} className="oas:flex oas:gap-3 oas:px-3 oas:py-2">
                    <span className="oas:w-12 oas:shrink-0 oas:text-muted-foreground oas:tabular-nums">#{s.number}</span>
                    <span>{s.reason}</span>
                  </li>
                ))}
              </ul>
            </CollapsibleContent>
          </Collapsible>
        ) : null}
      </DialogBody>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Done
        </Button>
        {queued > 0 ? (
          <Button onClick={onViewRuns}>
            View the runs <ArrowRightIcon aria-hidden />
          </Button>
        ) : null}
      </DialogFooter>
    </>
  );
}
