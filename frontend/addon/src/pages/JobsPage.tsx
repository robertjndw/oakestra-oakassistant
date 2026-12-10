import {
  Badge,
  Button,
  captionClassName,
  cn,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  EmptyState,
  focusRingClassName,
  Inline,
  Item,
  ItemContent,
  ItemDescription,
  ItemTitle,
  MetaList,
  Page,
  QueryState,
  RelativeTime,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  stretchedLinkClassName,
} from '@oakestra/ui';
import { DataList } from '@oakestra/ui/data-table';
import { ExternalLinkIcon, ListChecksIcon, PlayIcon, RefreshCwIcon, ZapIcon } from 'lucide-react';
import { useState } from 'react';

import {
  type Job,
  type JobState,
  isActiveJob,
  useFeatures,
  useIsAdmin,
  useJobs,
  useRepositories,
} from '../api';
import { RunJobForm } from '../components/run-job-form';
import { SetupBanner } from '../components/setup-banner';
import { formatDuration, JOB_STATE_LABELS, JobStateBadge, MODE_LABELS, safeHref, usageLine } from '../lib';
import { JobSheet } from './JobSheet';

// Module scope: this feeds the row model and must keep its identity.
const searchValue = (job: Job) => `${job.subject.title} #${job.subject.number} ${job.feature}`;

const ALL = '__all';

export function jobDuration(job: Job, now = Date.now()): string {
  if (!job.started_at) return '-';
  return formatDuration((job.finished_at ?? now) - job.started_at);
}

export function JobsPage() {
  const [repositoryId, setRepositoryId] = useState(ALL);
  const [state, setState] = useState(ALL);
  const query = useJobs({
    repositoryId: repositoryId === ALL ? undefined : repositoryId,
    state: state === ALL ? undefined : (state as JobState),
  });
  const repositories = useRepositories();
  const features = useFeatures();
  const admin = useIsAdmin();
  const [running, setRunning] = useState(false);
  const [openId, setOpenId] = useState<string>();
  const filtered = repositoryId !== ALL || state !== ALL;

  const toolbar = (
    <Inline gap="sm">
      <Select value={repositoryId} onValueChange={setRepositoryId}>
        <SelectTrigger className="oas:w-56" aria-label="Filter by repository">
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
        <SelectTrigger className="oas:w-44" aria-label="Filter by state">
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
      <Button variant="outline" size="sm" onClick={() => void query.refetch()} loading={query.isFetching}>
        <RefreshCwIcon aria-hidden /> Refresh
      </Button>
      <span className={captionClassName}>The list updates by itself.</span>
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
                const usage = usageLine(job);
                const subject = `#${job.subject.number} ${job.subject.title}`;
                return (
                  <Item>
                    <ItemContent>
                      <ItemTitle>
                        <Button
                          variant="link"
                          className={cn('oas:h-auto oas:p-0 oas:font-medium', stretchedLinkClassName)}
                          onClick={() => setOpenId(job.id)}
                        >
                          {features.data?.find((f) => f.id === job.feature)?.label ?? job.feature}
                        </Button>
                        <JobStateBadge state={job.state} />
                        {job.dry_run ? <Badge variant="outline">Dry run</Badge> : null}
                      </ItemTitle>
                      <ItemDescription>
                        {href ? (
                          <a
                            href={href}
                            target="_blank"
                            rel="noreferrer"
                            className={cn(
                              'oas:relative oas:z-10 oas:inline-flex oas:items-center oas:gap-1 oas:rounded-sm oas:underline-offset-2 oas:hover:underline',
                              focusRingClassName,
                            )}
                          >
                            {subject}
                            <ExternalLinkIcon className="oas:size-3 oas:shrink-0" aria-hidden />
                            <span className="oas:sr-only"> (opens in a new tab)</span>
                          </a>
                        ) : (
                          subject
                        )}
                      </ItemDescription>
                      <MetaList size="xs">
                        {job.mode ? <span>{MODE_LABELS[job.mode]} mode</span> : null}
                        <span>
                          Started <RelativeTime value={job.started_at ?? job.created_at} />
                        </span>
                        {job.started_at ? <span>Took {jobDuration(job)}</span> : null}
                        {job.decision_model ? (
                          <span className="oas:inline-flex oas:items-center oas:gap-1" title="Decision model">
                            <ZapIcon className="oas:size-3 oas:text-muted-foreground" aria-hidden />
                            <span className="oas:sr-only">Decision model </span>
                            {job.decision_model}
                          </span>
                        ) : null}
                        {usage ? <span>{usage}</span> : isActiveJob(job.state) ? <span>No model usage yet</span> : null}
                      </MetaList>
                    </ItemContent>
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
              setOpenId(job.id);
            }}
            onCancel={() => setRunning(false)}
          />
        </DialogContent>
      </Dialog>
      {openId ? <JobSheet jobId={openId} admin={admin} onClose={() => setOpenId(undefined)} /> : null}
    </>
  );
}
