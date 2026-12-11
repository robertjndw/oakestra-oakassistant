import { useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Button,
  cn,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DropdownMenuItem,
  EmptyState,
  Inline,
  Item,
  ItemActions,
  ItemContent,
  ItemTitle,
  MetaList,
  Page,
  QueryState,
  RelativeTime,
  RowMenu,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  stretchedLinkClassName,
} from '@oakestra/ui';
import { DataList, type DataListSortOption } from '@oakestra/ui/data-table';
import { ArrowRightIcon, ExternalLinkIcon, ListChecksIcon, PlayIcon, RefreshCwIcon, RotateCcwIcon, SquareIcon, ZapIcon } from 'lucide-react';
import { useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';

import {
  type Job,
  type JobState,
  isActiveJob,
  useCancelJob,
  useFeatures,
  useIsAdmin,
  useJobs,
  useRepositories,
  useRetryJob,
} from '../api';
import { RunJobForm } from '../components/run-job-form';
import { SetupBanner } from '../components/setup-banner';
import { formatCount, formatDuration, JOB_STATE_LABELS, JobStateBadge, safeHref, usageLine } from '../lib';

// Module scope: these feed the row model and must keep their identity.
const searchValue = (job: Job) => `${job.subject.title} #${job.subject.number} ${job.feature}`;

const runMs = (job: Job) => (job.started_at ? (job.finished_at ?? Date.now()) - job.started_at : 0);
const tokensOf = (job: Job) => job.llm_usage.prompt_tokens + job.llm_usage.completion_tokens;

const SORT_OPTIONS: readonly DataListSortOption<Job>[] = [
  { id: 'newest', label: 'Newest', value: (job) => job.created_at, desc: true },
  { id: 'duration', label: 'Longest run', value: runMs, desc: true },
  { id: 'tokens', label: 'Most tokens', value: tokensOf, desc: true },
];

const ALL = '__all';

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

export function JobsPage() {
  const [params] = useSearchParams();
  // `?repository=` comes from links that hand over a repository's jobs, such as a finished backfill.
  const [repositoryId, setRepositoryId] = useState(params.get('repository') ?? ALL);
  const [state, setState] = useState(ALL);
  const query = useJobs({
    repositoryId: repositoryId === ALL ? undefined : repositoryId,
    state: state === ALL ? undefined : (state as JobState),
  });
  const repositories = useRepositories();
  const features = useFeatures();
  const admin = useIsAdmin();
  const retry = useRetryJob();
  const cancel = useCancelJob();
  const [running, setRunning] = useState(false);
  const path = useAddonPath();
  const navigate = useNavigate();
  const filtered = repositoryId !== ALL || state !== ALL;
  // With one repository in view its name on every row is noise.
  const showRepository = repositoryId === ALL && (repositories.data?.length ?? 0) > 1;

  const toolbar = (
    <Inline gap="sm">
      <Select value={repositoryId} onValueChange={setRepositoryId}>
        <SelectTrigger className="oas:w-48" aria-label="Filter by repository">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={ALL}>All repositories</SelectItem>
          {repositories.data?.map((r) => (
            <SelectItem key={r.id} value={r.id}>
              {r.full_name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <Select value={state} onValueChange={setState}>
        <SelectTrigger className="oas:w-36" aria-label="Filter by state">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={ALL}>All states</SelectItem>
          {(Object.keys(JOB_STATE_LABELS) as JobState[]).map((s) => (
            <SelectItem key={s} value={s}>
              {JOB_STATE_LABELS[s]}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {/* The list polls by itself; this is for when someone does not want to wait. */}
      <Button
        variant="ghost"
        size="icon"
        aria-label="Refresh"
        title="Refresh"
        onClick={() => void query.refetch()}
        loading={query.isFetching}
      >
        <RefreshCwIcon aria-hidden />
      </Button>
    </Inline>
  );

  const runButton = admin ? (
    <Button onClick={() => setRunning(true)}>
      <PlayIcon aria-hidden /> Run now
    </Button>
  ) : null;

  return (
    <>
      <Page
        title="Jobs"
        description="Every review, triage and enrichment run, newest first."
        actions={runButton}
      >
        <SetupBanner />
        <QueryState query={query} skeleton="list" errorTitle="Could not load the jobs">
          {(rows) => (
            <DataList
              label="Jobs"
              noun="job"
              data={rows}
              getRowId={(job) => job.id}
              searchValue={searchValue}
              searchPlaceholder="Search jobs"
              sortOptions={SORT_OPTIONS}
              toolbar={toolbar}
              emptyState={
                <EmptyState
                  icon={<ListChecksIcon />}
                  title={filtered ? 'No jobs match these filters' : 'No jobs yet'}
                  description={
                    filtered
                      ? 'Choose "All repositories" and "All states" to see every job.'
                      : 'Jobs appear here once a watched repository has a pull request or issue to handle. You can also start one by hand.'
                  }
                  actions={filtered ? undefined : runButton}
                />
              }
              renderItem={(job) => {
                const href = safeHref(job.subject.url);
                const name = subjectName(job);
                const repository = showRepository ? repositories.data?.find((r) => r.id === job.repository_id)?.full_name : undefined;
                return (
                  <Item size="sm" className="oas:flex-nowrap oas:gap-4">
                    <ItemContent>
                      <ItemTitle className="oas:w-full">
                        <Link to={path('jobs', job.id)} className={cn('oas:min-w-0 oas:truncate oas:rounded-sm', stretchedLinkClassName)}>
                          <span className="oas:font-normal oas:text-muted-foreground oas:tabular-nums">#{job.subject.number}</span>{' '}
                          {job.subject.title}
                        </Link>
                      </ItemTitle>
                      <MetaList size="xs">
                        <span>{features.data?.find((f) => f.id === job.feature)?.label ?? job.feature}</span>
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
                              <ExternalLinkIcon aria-hidden /> Open on GitHub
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
              }}
            />
          )}
        </QueryState>
      </Page>
      <Dialog open={running} onOpenChange={setRunning}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Run now</DialogTitle>
            <DialogDescription>Start one job by hand on an issue or pull request.</DialogDescription>
          </DialogHeader>
          <RunJobForm
            idPrefix="run-now"
            onStarted={(job) => {
              setRunning(false);
              // Straight to the new job: whoever starts one by hand wants to watch it.
              void navigate(path('jobs', job.id));
            }}
            onCancel={() => setRunning(false)}
          />
        </DialogContent>
      </Dialog>
    </>
  );
}
