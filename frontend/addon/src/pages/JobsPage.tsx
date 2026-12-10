import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@oakestra/ui';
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
import { ListPage } from '../components/list-page';
import { RunJobForm } from '../components/run-job-form';
import { formatCount, formatDuration, formatRelative, JOB_STATE_LABELS, JobStateBadge, MODE_LABELS, safeHref } from '../lib';
import { JobSheet } from './JobSheet';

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
      <ListPage
        title="Jobs"
        description="Every review, triage and enrichment run, newest first."
        query={query}
        icon={<ListChecksIcon />}
        emptyTitle={filtered ? 'No jobs match these filters' : 'No jobs yet'}
        emptyDescription={
          filtered
            ? 'Choose "All repositories" and "All states" to see every job.'
            : 'Jobs appear here once a watched repository has a pull request or issue to handle. You can also start one by hand with "Run now".'
        }
        toolbar={toolbar}
        actions={
          admin ? (
            <Button onClick={() => setRunning(true)}>
              <PlayIcon aria-hidden /> Run now
            </Button>
          ) : undefined
        }
      >
        {(rows) => (
          <div className="oas:rounded-lg oas:border oas:bg-card">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Feature</TableHead>
                  <TableHead>Subject</TableHead>
                  <TableHead>State</TableHead>
                  <TableHead>Mode</TableHead>
                  <TableHead>Started</TableHead>
                  <TableHead>Took</TableHead>
                  <TableHead>Model usage</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((job) => {
                  const href = safeHref(job.subject.url);
                  const tokens = job.llm_usage.prompt_tokens + job.llm_usage.completion_tokens;
                  return (
                    <TableRow key={job.id}>
                      <TableCell>
                        <Button variant="link" className="oas:h-auto oas:p-0 oas:font-medium" onClick={() => setOpenId(job.id)}>
                          {features.data?.find((f) => f.id === job.feature)?.label ?? job.feature}
                        </Button>
                      </TableCell>
                      <TableCell className="oas:max-w-64">
                        {href ? (
                          <a href={href} target="_blank" rel="noreferrer" className="oas:block oas:truncate oas:underline-offset-2 oas:hover:underline">
                            #{job.subject.number} {job.subject.title}
                          </a>
                        ) : (
                          <span className="oas:block oas:truncate">
                            #{job.subject.number} {job.subject.title}
                          </span>
                        )}
                      </TableCell>
                      <TableCell>
                        <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-1.5">
                          <JobStateBadge state={job.state} />
                          {job.dry_run ? <Badge variant="outline">Dry run</Badge> : null}
                        </div>
                      </TableCell>
                      <TableCell className="oas:text-muted-foreground">{job.mode ? MODE_LABELS[job.mode] : '-'}</TableCell>
                      <TableCell className="oas:text-muted-foreground">{formatRelative(job.started_at ?? job.created_at)}</TableCell>
                      <TableCell className="oas:text-muted-foreground">{jobDuration(job)}</TableCell>
                      <TableCell className="oas:text-muted-foreground">
                        {job.decision_model ? (
                          <span className="oas:flex oas:items-center oas:gap-1 oas:text-foreground" title="Decision model">
                            <ZapIcon className="oas:size-3.5" aria-hidden /> {job.decision_model}
                          </span>
                        ) : null}
                        {job.llm_usage.requests > 0
                          ? `${formatCount(tokens)} tokens, ${job.llm_usage.requests} ${job.llm_usage.requests === 1 ? 'request' : 'requests'}`
                          : isActiveJob(job.state)
                            ? 'Not yet'
                            : '-'}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </div>
        )}
      </ListPage>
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
