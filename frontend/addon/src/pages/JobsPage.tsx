import {
  Badge,
  Button,
  cn,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  EmptyState,
  Fact,
  FactList,
  Item,
  ItemContent,
  ItemDescription,
  ItemTitle,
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
import { ListChecksIcon, PlayIcon, RefreshCwIcon, ZapIcon } from 'lucide-react';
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
    <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-3">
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
      <Button variant="ghost" size="sm" onClick={() => void query.refetch()} disabled={query.isFetching}>
        <RefreshCwIcon className={query.isFetching ? 'oas:animate-spin' : undefined} aria-hidden /> Refresh
      </Button>
      <span className="oas:text-xs oas:text-muted-foreground">The list updates by itself.</span>
    </div>
  );

  return (
    <>
      <Page
        title="Jobs"
        description="Every review, triage and enrichment run, newest first."
        actions={
          admin ? (
            <Button onClick={() => setRunning(true)}>
              <PlayIcon aria-hidden /> Run now
            </Button>
          ) : null
        }
      >
        <SetupBanner />
        <QueryState query={query} skeleton="list" errorTitle="Could not load jobs">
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
                      : 'Jobs appear here once a watched repository has a pull request or issue to handle. You can also start one by hand with "Run now".'
                  }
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
                          <a href={href} target="_blank" rel="noreferrer" className="oas:relative oas:z-10 oas:underline-offset-2 oas:hover:underline">
                            {subject}
                          </a>
                        ) : (
                          subject
                        )}
                      </ItemDescription>
                      <FactList layout="inline">
                        <Fact label="Mode">{job.mode ? MODE_LABELS[job.mode] : '-'}</Fact>
                        <Fact label="Started">
                          <RelativeTime value={job.started_at ?? job.created_at} />
                        </Fact>
                        <Fact label="Took">{jobDuration(job)}</Fact>
                        <Fact label="Decision model">
                          {job.decision_model ? (
                            <span className="oas:inline-flex oas:items-center oas:gap-1" title="Decision model">
                              <ZapIcon className="oas:size-3.5" aria-hidden /> {job.decision_model}
                            </span>
                          ) : null}
                        </Fact>
                        <Fact label="Model usage">{usage ?? (isActiveJob(job.state) ? 'Not yet' : '-')}</Fact>
                      </FactList>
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
