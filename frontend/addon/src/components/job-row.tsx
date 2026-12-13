import { useAddonPath } from '@oakestra/dashboard-sdk';
import { cn, DropdownMenuItem, Item, ItemActions, ItemContent, ItemTitle, MetaList, RelativeTime, RowMenu, stretchedLinkClassName } from '@oakestra/ui';
import { ArrowRightIcon, ExternalLinkIcon, RotateCcwIcon, SquareIcon, ZapIcon } from 'lucide-react';
import { Link } from 'react-router';

import { type Job, isActiveJob, useCancelJob, useFeatures, useIsAdmin, useRetryJob } from '../api';
import { formatCount, formatDuration, JOB_PHASE_LABELS, JobStateBadge, safeHref, usageLine } from '../lib';
import { useRepositoryWording } from '../platforms/wording';

/** How long the job ran, or has been running; 0 before it started. */
export const runMs = (job: Job) => (job.started_at ? (job.finished_at ?? Date.now()) - job.started_at : 0);
export const tokensOf = (job: Job) => job.llm_usage.prompt_tokens + job.llm_usage.completion_tokens;

const subjectName = (job: Job) => `#${job.subject.number} ${job.subject.title}`;

/**
 * Fixed-width, right-aligned cells so the numbers of every row line up and read as columns. The
 * stretched title link covers them, so a click anywhere but the menu opens the job.
 */
const numberCell = 'oas:hidden oas:w-20 oas:shrink-0 oas:text-right oas:text-xs oas:tabular-nums oas:md:block';

function TokensCell({ job }: { job: Job }) {
  const tokens = tokensOf(job);
  if (tokens === 0) {
    return (
      <span className={cn(numberCell, 'oas:text-muted-foreground')}>
        <span aria-hidden>-</span>
        <span className="oas:sr-only">{isActiveJob(job.state) ? 'No model usage yet' : 'No model usage'}</span>
      </span>
    );
  }
  // The row has room for the total only; steps and the ceilings are in the title and on the job's page.
  return (
    <span className={cn(numberCell, 'oas:text-muted-foreground')} title={usageLine(job) ?? undefined}>
      {formatCount(tokens)} tokens
    </span>
  );
}

function DurationCell({ job }: { job: Job }) {
  if (!job.started_at) {
    return (
      <span className={cn(numberCell, 'oas:text-muted-foreground')}>
        <span aria-hidden>-</span>
        <span className="oas:sr-only">Not started</span>
      </span>
    );
  }
  return (
    <span className={numberCell} title={job.finished_at ? 'Run time' : 'Running for'}>
      <span className="oas:sr-only">{job.finished_at ? 'Took ' : 'Running for '}</span>
      {formatDuration(runMs(job))}
    </span>
  );
}

/**
 * A job row, shared by the Jobs page and a repository's Activity tab. Pass `repository` only when
 * the list mixes repositories. `relative` keeps the stretched title link inside its row; without
 * it every link spans the whole list and the last row catches all clicks.
 */
export function JobRow({ job, repository }: { job: Job; repository?: string }) {
  const features = useFeatures();
  const admin = useIsAdmin();
  const retry = useRetryJob();
  const cancel = useCancelJob();
  const path = useAddonPath();
  const { name: forge } = useRepositoryWording(job.repository_id);
  const href = safeHref(job.subject.url);
                  const name = subjectName(job);
  return (
    <Item size="sm" className="oas:relative oas:flex-nowrap oas:gap-4">
      <ItemContent>
        <ItemTitle className="oas:w-full">
          <Link to={path('jobs', job.id)} className={cn('oas:min-w-0 oas:truncate oas:rounded-sm', stretchedLinkClassName)}>
            <span className="oas:font-normal oas:text-muted-foreground oas:tabular-nums">#{job.subject.number}</span>{' '}
            {job.subject.title}
          </Link>
        </ItemTitle>
        <MetaList size="xs">
          <span>{features.data?.find((f) => f.id === job.feature)?.label ?? job.feature}</span>
          {job.phase && JOB_PHASE_LABELS[job.phase] ? <span>{JOB_PHASE_LABELS[job.phase]}</span> : null}
          {repository ? <span>{repository}</span> : null}
          <RelativeTime value={job.created_at} />
          {job.dry_run ? <span>Dry run</span> : null}
          {job.decision_model ? (
            <span className="oas:inline-flex oas:items-center oas:gap-1" title="Decision model">
              <ZapIcon className="oas:size-3" aria-hidden />
              <span className="oas:sr-only">Decision model </span>
              {job.decision_model}
            </span>
          ) : null}
        </MetaList>
        {/* Only failures get a second line: they are what people scan the list for. */}
        {job.state === 'failed' && job.error ? (
          <p className="oas:truncate oas:text-xs oas:text-destructive">{job.error}</p>
        ) : null}
      </ItemContent>
      <TokensCell job={job} />
      <DurationCell job={job} />
      <span className="oas:w-36 oas:shrink-0">
        <JobStateBadge state={job.state} />
      </span>
      <ItemActions>
        <RowMenu label={`Actions for ${name}`}>
          <DropdownMenuItem asChild>
            <Link to={path('jobs', job.id)}>
              <ArrowRightIcon aria-hidden /> Open job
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
          {admin && isActiveJob(job.state) ? (
            <DropdownMenuItem onSelect={() => cancel.mutate(job.id)}>
              <SquareIcon aria-hidden /> Cancel job
            </DropdownMenuItem>
          ) : null}
          {admin && (job.state === 'failed' || job.state === 'cancelled') ? (
            <DropdownMenuItem onSelect={() => retry.mutate(job.id)}>
              <RotateCcwIcon aria-hidden /> Run again
            </DropdownMenuItem>
          ) : null}
        </RowMenu>
      </ItemActions>
    </Item>
  );
}
