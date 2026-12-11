import { useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Badge,
  Button,
  Checkbox,
  cn,
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  EmptyState,
  FilterChips,
  Label,
  plural,
  RelativeTime,
  Skeleton,
  StatusBadge,
  Switch,
} from '@oakestra/ui';
import { ArrowRightIcon, ChevronDownIcon, CircleCheckIcon, ExternalLinkIcon, InboxIcon, InfoIcon, TriangleAlertIcon } from 'lucide-react';
import { useMemo, useState } from 'react';
import { Link } from 'react-router';

import { type BackfillItem, type BackfillPlan, type BackfillResult, type Repository, useBackfill, useBackfillPlan, useSettings } from '../api';
import { safeHref } from '../lib';
import { BackendErrorAlert } from './backend-error';

const FEATURE = 'issue_triage';

type Filter = 'todo' | 'unlabeled';

const queueable = (item: BackfillItem) => item.status === 'new' || item.status === 'failed';

/** Newest first, since recent issues are the ones people still look at. */
const QUICK_PICKS = [10, 25, 50] as const;

/**
 * Triages open issues that existed before the repository was added: the poller never reports
 * those, so this is the only way they get a triage short of a comment on each. Lists what GitHub
 * has open, greys out what was triaged already, and queues the picked ones in one batch.
 */
export function BackfillDialog({ repository, open, onOpenChange }: { repository: Repository; open: boolean; onOpenChange: (open: boolean) => void }) {
  const plan = useBackfillPlan(repository.id, FEATURE, open);
  const backfill = useBackfill();
  const [result, setResult] = useState<BackfillResult>();
  const [dryRunResult, setDryRunResult] = useState(false);

  function close(next: boolean) {
    if (next) return onOpenChange(true);
    onOpenChange(false);
    // Cleared at once: a flicker while the dialog fades out beats an old result on the next open.
    setResult(undefined);
    backfill.reset();
  }

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent size="lg" className="oas:flex oas:max-h-[min(44rem,calc(100dvh-2rem))] oas:flex-col">
        <DialogHeader>
          <DialogTitle>Triage existing issues</DialogTitle>
          <DialogDescription>
            OakAssistant only triages issues opened after {repository.full_name} was added. Pick older open issues to triage now.
          </DialogDescription>
        </DialogHeader>
        {result ? (
          <BackfillDone result={result} dryRun={dryRunResult} repositoryId={repository.id} onClose={() => close(false)} />
        ) : plan.isPending ? (
          <PlanSkeleton />
        ) : plan.isError ? (
          <>
            <DialogBody>
              <BackendErrorAlert title="Could not read the open issues from GitHub" error={plan.error} />
            </DialogBody>
            <DialogFooter>
              <Button variant="outline" onClick={() => close(false)}>
                Close
              </Button>
              <Button onClick={() => void plan.refetch()} loading={plan.isFetching}>
                Try again
              </Button>
            </DialogFooter>
          </>
        ) : (
          <BackfillPicker
            // A fresh plan (after a retry) starts a fresh selection, so nothing stale is queued.
            key={plan.dataUpdatedAt}
            plan={plan.data}
            pending={backfill.isPending}
            error={backfill.error}
            onCancel={() => close(false)}
            onSubmit={(numbers, dryRun) =>
              backfill.mutate(
                { repositoryId: repository.id, feature: FEATURE, numbers, dry_run: dryRun },
                {
                  onSuccess: (res) => {
                    setDryRunResult(dryRun);
                    setResult(res);
                  },
                },
              )
            }
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function PlanSkeleton() {
  return (
    <DialogBody className="oas:space-y-3" aria-busy="true">
      <p className="oas:text-sm oas:text-muted-foreground">Reading the open issues from GitHub...</p>
      <Skeleton className="oas:h-8 oas:w-72" />
      {Array.from({ length: 6 }, (_, i) => (
        <Skeleton key={i} className="oas:h-12 oas:w-full" />
      ))}
    </DialogBody>
  );
}

function BackfillPicker({
  plan,
  pending,
  error,
  onCancel,
  onSubmit,
}: {
  plan: BackfillPlan;
  pending: boolean;
  error: unknown;
  onCancel: () => void;
  onSubmit: (numbers: number[], dryRun: boolean) => void;
}) {
  const settings = useSettings();
  const off = plan.mode === 'off';
  const [filter, setFilter] = useState<Filter | null>('todo');
  const [selected, setSelected] = useState<ReadonlySet<number>>(new Set());
  const [dryRun, setDryRun] = useState(off);

  const counts = useMemo(() => {
    const todo = plan.items.filter(queueable);
    return {
      todo: todo.length,
      unlabeled: todo.filter((i) => i.labels.length === 0).length,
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
  const verb = dryRun ? 'Dry-run' : 'Triage';

  if (plan.items.length === 0) {
    return (
      <>
        <DialogBody>
          <EmptyState icon={<InboxIcon />} title="No open issues" description="There is nothing to catch up on in this repository." framed />
        </DialogBody>
        <DialogFooter>
          <Button onClick={onCancel}>Close</Button>
        </DialogFooter>
      </>
    );
  }

  return (
    <>
      <DialogBody className="oas:flex oas:min-h-0 oas:flex-1 oas:flex-col oas:gap-4">
        <p className="oas:text-sm oas:text-muted-foreground" aria-live="polite">
          {plural(plan.items.length, 'open issue')}: <strong className="oas:font-medium oas:text-foreground">{counts.todo} not triaged</strong>
          {counts.done > 0 ? `, ${counts.done} triaged` : ''}
          {counts.active > 0 ? `, ${counts.active} in progress` : ''}.
        </p>
        {off ? (
          <Alert variant="info">
            <InfoIcon aria-hidden />
            <AlertTitle>Issue triage is off for this repository</AlertTitle>
            <AlertDescription>You can still do a dry run to see what it would post. Nothing is written to GitHub.</AlertDescription>
          </Alert>
        ) : null}
        {plan.truncated ? (
          <Alert variant="warning">
            <TriangleAlertIcon aria-hidden />
            <AlertTitle>Only the newest issues are listed</AlertTitle>
            <AlertDescription>GitHub returned as many open items as it allows in one listing. Older open issues are not shown here.</AlertDescription>
          </Alert>
        ) : null}
        {counts.todo === 0 ? (
          <EmptyState
            icon={<CircleCheckIcon />}
            title="Every open issue is triaged"
            description={counts.active > 0 ? `${plural(counts.active, 'issue')} still being triaged.` : 'Nothing left to catch up on.'}
            framed
          />
        ) : (
          <>
            <div className="oas:flex oas:flex-wrap oas:items-center oas:justify-between oas:gap-2">
              <FilterChips
                label="Which issues to show"
                value={filter}
                onValueChange={(v) => setFilter(v as Filter | null)}
                allLabel="All open"
                options={[
                  { value: 'todo', label: 'Not triaged', count: counts.todo },
                  { value: 'unlabeled', label: 'Without labels', count: counts.unlabeled },
                ]}
              />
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
            </div>
            <ul aria-label="Open issues" className="oas:min-h-0 oas:flex-1 oas:divide-y oas:overflow-y-auto oas:rounded-md oas:border">
              {visible.length === 0 ? (
                <li className="oas:p-6 oas:text-center oas:text-sm oas:text-muted-foreground">No issue matches this filter.</li>
              ) : (
                visible.map((item) => (
                  <IssueRow key={item.number} item={item} checked={selected.has(item.number)} disabled={!selected.has(item.number) && full} onCheckedChange={(on) => toggle(item.number, on)} />
                ))
              )}
            </ul>
          </>
        )}
        <BackendErrorAlert title="Could not queue the triage" error={error} />
      </DialogBody>
      <DialogFooter className="oas:flex-col oas:items-stretch oas:gap-3 oas:sm:flex-row oas:sm:items-center oas:sm:justify-between">
        <div className="oas:flex oas:items-start oas:gap-3">
          <Switch id="backfill-dry-run" checked={dryRun} onCheckedChange={setDryRun} disabled={off} className="oas:mt-0.5" />
          <div className="oas:space-y-0.5">
            <Label htmlFor="backfill-dry-run">Dry run</Label>
            <p className="oas:text-xs oas:text-muted-foreground">
              {dryRun
                ? 'Nothing is posted. Each job shows what it would have written.'
                : plan.mode === 'apply'
                  ? 'Posts a comment and sets labels, assignee and type (apply mode).'
                  : 'Posts a triage comment on each issue (suggest mode).'}
            </p>
          </div>
        </div>
        <div className="oas:flex oas:flex-col oas:items-stretch oas:gap-1 oas:sm:items-end">
          <div className="oas:flex oas:gap-2">
            <Button variant="outline" onClick={onCancel} disabled={pending}>
              Cancel
            </Button>
            <Button onClick={() => onSubmit(orderOf(plan.items, selected), dryRun)} disabled={selected.size === 0} loading={pending}>
              {selected.size === 0 ? `${verb} issues` : `${verb} ${plural(selected.size, 'issue')}`}
            </Button>
          </div>
          <p className="oas:text-xs oas:text-muted-foreground oas:sm:text-right">
            {selected.size === 0
              ? `Choose up to ${plan.max_batch} per batch.`
              : full
                ? `That is the most for one batch (${plan.max_batch}).`
                : concurrency
                  ? `One job per issue, up to ${concurrency} at a time.`
                  : 'One job per issue.'}
          </p>
        </div>
      </DialogFooter>
    </>
  );
}

/** The plan's order (newest first), not the clicking order, so the queue reads like the list. */
const orderOf = (items: BackfillItem[], selected: ReadonlySet<number>) => items.filter((i) => selected.has(i.number)).map((i) => i.number);

const MAX_LABELS = 3;

function IssueRow({
  item,
  checked,
  disabled,
  onCheckedChange,
}: {
  item: BackfillItem;
  checked: boolean;
  disabled: boolean;
  onCheckedChange: (on: boolean) => void;
}) {
  const path = useAddonPath();
  const href = safeHref(item.url);
  const pickable = queueable(item);
  const id = `backfill-issue-${item.number}`;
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
          {item.labels.slice(0, MAX_LABELS).map((l) => (
            <Badge key={l} variant="outline" className="oas:font-normal">
              {l}
            </Badge>
          ))}
          {item.labels.length > MAX_LABELS ? <span>+{item.labels.length - MAX_LABELS}</span> : null}
        </div>
      </div>
      <div className="oas:flex oas:shrink-0 oas:items-center oas:gap-1">
        <StatusFor item={item} jobHref={item.job_id ? path('jobs', item.job_id) : undefined} />
        {href ? (
          <Button asChild variant="ghost" size="icon" className="oas:size-7">
            <a href={href} target="_blank" rel="noreferrer" aria-label={`Open #${item.number} on GitHub (opens in a new tab)`} title="Open on GitHub">
              <ExternalLinkIcon aria-hidden />
            </a>
          </Button>
        ) : null}
      </div>
    </li>
  );
}

function StatusFor({ item, jobHref }: { item: BackfillItem; jobHref?: string }) {
  const badge =
    item.status === 'done' ? (
      <StatusBadge tone="success">Triaged</StatusBadge>
    ) : item.status === 'active' ? (
      <StatusBadge tone="info" pulse>
        In progress
      </StatusBadge>
    ) : item.status === 'failed' ? (
      <StatusBadge tone="warning">Last run failed</StatusBadge>
    ) : null;
  if (!badge) return null;
  return jobHref ? (
    <Link to={jobHref} className="oas:rounded-sm oas:hover:underline" title="Open the job">
      {badge}
    </Link>
  ) : (
    badge
  );
}

function BackfillDone({ result, dryRun, repositoryId, onClose }: { result: BackfillResult; dryRun: boolean; repositoryId: string; onClose: () => void }) {
  const path = useAddonPath();
  const queued = result.queued.length;
  const skipped = result.skipped.length;
  return (
    <>
      <DialogBody className="oas:space-y-4">
        {queued > 0 ? (
          <EmptyState
            icon={<CircleCheckIcon className="oas:text-success" />}
            title={dryRun ? `${plural(queued, 'dry run')} queued` : `${plural(queued, 'triage')} queued`}
            description={
              dryRun
                ? 'Nothing is posted. Open a job once it is done to read what it would have written.'
                : 'They run a few at a time and post their results as they finish.'
            }
          />
        ) : (
          <EmptyState icon={<InfoIcon />} title="Nothing was queued" description="Every issue you picked was taken care of in the meantime." />
        )}
        {skipped > 0 ? (
          <Collapsible className="oas:rounded-md oas:border">
            <CollapsibleTrigger className="oas:group oas:flex oas:w-full oas:items-center oas:justify-between oas:px-3 oas:py-2 oas:text-sm">
              <span>{plural(skipped, 'issue')} skipped</span>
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
          <Button asChild>
            <Link to={`${path('jobs')}?repository=${encodeURIComponent(repositoryId)}`} onClick={onClose}>
              View the jobs <ArrowRightIcon aria-hidden />
            </Link>
          </Button>
        ) : null}
      </DialogFooter>
    </>
  );
}
