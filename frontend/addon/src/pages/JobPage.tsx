import { type AddonCrumbProps, useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  CardGrid,
  CopyButton,
  Fact,
  FactList,
  InlineCode,
  Page,
  QueryState,
  RelativeTime,
  SectionCard,
} from '@oakestra/ui';
import { CircleXIcon, ExternalLinkIcon, LoaderCircleIcon, RotateCcwIcon, SquareIcon } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useParams } from 'react-router';

import { type JobDetail, isActiveJob, useCancelJob, useFeatures, useIsAdmin, useJob, useRepositories, useRetryJob } from '../api';
import { FailedCalls, JobLog, type LogTab, toolCallsOf } from '../components/job-log';
import { JobPreview } from '../components/job-preview';
import { LabelsRepository } from '../components/label-picker';
import {
  decidedFields,
  decisionTime,
  decisionsOf,
  jobDuration,
  JOB_PHASE_LABELS,
  JobStateBadge,
  MODE_LABELS,
  plural,
  previewSummary,
  safeHref,
  splitEvent,
  usageLine,
} from '../lib';
import { useRepositoryWording } from '../platforms/wording';

const humanize = (text: string) => text.replaceAll('_', ' ');

/** The current time, ticking every second while a duration is still growing. */
function useNow(ticking: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!ticking) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [ticking]);
  return now;
}

// Shares the page's query, so the crumb costs no extra request. Only the number: the title is
// the page's heading right below and would push the other crumbs out.
export function JobCrumb({ params }: AddonCrumbProps) {
  const job = useJob(params.jobId).data;
  return job ? `#${job.subject.number}` : 'Job';
}

function JobBody({ job }: { job: JobDetail }) {
  const decisions = decisionsOf(job.result);
  const { name: forge } = useRepositoryWording(job.repository_id);
  const admin = useIsAdmin();
  const fast = decisions?.depth === 'fast';
  // Fast or Thorough is only known from the result's decisions block. Until the result is in,
  // show the decision model the job got at launch.
  const pendingDecision = !decisions && !!job.decision_model && isActiveJob(job.state);
  const calls = toolCallsOf(job, fast);
  const latest = job.events.at(-1);
  const active = isActiveJob(job.state);
  const now = useNow(active);
  const [logTab, setLogTab] = useState<LogTab>('events');
  const stopped = job.state === 'failed' || job.state === 'cancelled';

  return (
    <>
      {active && latest ? (
        <p className="oas:flex oas:items-center oas:gap-1.5 oas:text-sm oas:text-muted-foreground" aria-live="polite">
          <LoaderCircleIcon className="oas:size-4 oas:shrink-0 oas:animate-spin" aria-hidden />
          <span>{splitEvent(latest.message).text}</span>
        </p>
      ) : null}

      {stopped ? (
        <Alert variant="destructive">
          <CircleXIcon aria-hidden />
          <AlertTitle>{job.state === 'failed' ? 'This job failed' : 'This job was cancelled'}</AlertTitle>
          <AlertDescription>{job.error || 'No reason was recorded.'}</AlertDescription>
        </Alert>
      ) : job.outcome && job.outcome !== 'completed' ? (
        <Alert variant="info">
          <AlertTitle>How the run ended</AlertTitle>
          <AlertDescription>The assistant stopped with: {humanize(job.outcome)}.</AlertDescription>
        </Alert>
      ) : null}

      <CardGrid>
        {/* One label width for both lists, so their values start on the same line. */}
        <SectionCard title="Run">
          <FactList labelWidth="md">
            <Fact label="Result">{job.preview ? previewSummary(job.preview, job.dry_run, forge) : undefined}</Fact>
            <Fact label="Duration">{jobDuration(job, now)}</Fact>
            <Fact label="Created">
              <RelativeTime value={job.created_at} />
            </Fact>
            {active && latest ? (
              <Fact label="Last activity">
                <RelativeTime value={latest.at} />
              </Fact>
            ) : null}
            <Fact label="Commit">{job.head_sha ? <InlineCode>{job.head_sha.slice(0, 7)}</InlineCode> : undefined}</Fact>
            <Fact label="Job ID">
              <span className="oas:inline-flex oas:items-center oas:gap-1">
                <InlineCode>{job.id}</InlineCode>
                <CopyButton value={job.id} label="Copy job ID" size="icon-xs" />
              </span>
            </Fact>
          </FactList>
        </SectionCard>

        <SectionCard title="Models">
          <FactList labelWidth="md">
            <Fact label="Language model">
              {job.model && !fast ? (
                <>
                  <InlineCode>{job.model}</InlineCode>
                  {pendingDecision ? <span className="oas:text-muted-foreground"> for anything the decision model can't settle</span> : null}
                </>
              ) : undefined}
            </Fact>
            {pendingDecision ? (
              <Fact label="Decision model">
                <span>
                  <InlineCode>{job.decision_model}</InlineCode> decides first
                </span>
              </Fact>
            ) : null}
            {decisions ? (
              <Fact label="Decision model">
                <span>
                  <InlineCode>{decisions.model}</InlineCode> {decisions.depth === 'fast' ? 'decided everything' : `decided ${decidedFields(decisions).toLowerCase()}`} in{' '}
                  {decisionTime(decisions.duration_ms)}
                  {decisions.depth === 'fast' ? '' : ', the language model the rest'}
                </span>
              </Fact>
            ) : null}
            {/* A Fast job never ran the agent, so its transcript is all zeros. */}
            <Fact label="Agent">
              {job.transcript && !fast ? (
                <span className="oas:inline-flex oas:flex-wrap oas:items-center oas:gap-x-2 oas:gap-y-1">
                  <span>
                    {plural(job.transcript.steps, 'step')}, {plural(job.transcript.tool_calls, 'tool call')}
                  </span>
                  <FailedCalls calls={calls} total={job.transcript.tool_calls} onShow={() => setLogTab('calls')} />
                </span>
              ) : undefined}
            </Fact>
            <Fact label="Usage">{usageLine(job, true) ?? undefined}</Fact>
          </FactList>
        </SectionCard>
      </CardGrid>

      {job.preview ? (
        <SectionCard title={job.dry_run ? 'What would have been posted' : 'What was posted'}>
          {/* Only admins may read the labels, and their colours, from the forge. */}
          <LabelsRepository value={admin ? job.repository_id : undefined}>
            <JobPreview preview={job.preview} dryRun={job.dry_run} decisions={decisions} forge={forge} />
          </LabelsRepository>
        </SectionCard>
      ) : null}

      <JobLog job={job} calls={calls} tab={logTab} onTabChange={setLogTab} />
    </>
  );
}

/**
 * One job: its subject and state in the header, then how it ran, which models it used, what it
 * posted or would have posted, and its log. A page of its own, so a job can be linked, reloaded
 * and watched while it runs.
 */
export function JobPage() {
  const { jobId } = useParams();
  const path = useAddonPath();
  const admin = useIsAdmin();
  const query = useJob(jobId);
  const features = useFeatures();
  const repositories = useRepositories();
  const retry = useRetryJob();
  const cancel = useCancelJob();
  const job = query.data;
  const { name: forge } = useRepositoryWording(job?.repository_id);
  const href = safeHref(job?.subject.url);
  const feature = features.data?.find((f) => f.id === job?.feature)?.label ?? job?.feature;
  const repository = repositories.data?.find((r) => r.id === job?.repository_id)?.full_name;
  const stopped = job?.state === 'failed' || job?.state === 'cancelled';

  return (
    <Page
      title={
        job ? (
          // One element: the page heading is a flex row, which would drop the space between two.
          <span>
            <span className="oas:font-normal oas:text-muted-foreground oas:tabular-nums">#{job.subject.number}</span> {job.subject.title}
          </span>
        ) : undefined
      }
      fallbackTitle={job ? `#${job.subject.number} ${job.subject.title}` : 'Job'}
      pending={query.isPending}
      description={job ? [feature, repository].filter(Boolean).join(' on ') : undefined}
      meta={
        job ? (
          <>
            <JobStateBadge state={job.state} />
            {job.phase && JOB_PHASE_LABELS[job.phase] ? <span>{JOB_PHASE_LABELS[job.phase]}</span> : null}
            {job.dry_run ? <span>Dry run</span> : null}
            {job.mode ? <span>{MODE_LABELS[job.mode]} mode</span> : null}
            {job.attempt > 1 ? <span>Attempt {job.attempt}</span> : null}
          </>
        ) : null
      }
      actions={
        job ? (
          <>
            {href ? (
              <Button asChild variant="outline">
                <a href={href} target="_blank" rel="noreferrer">
                  <ExternalLinkIcon aria-hidden /> Open on {forge}
                  <span className="oas:sr-only"> (opens in a new tab)</span>
                </a>
              </Button>
            ) : null}
            {admin && isActiveJob(job.state) ? (
              <Button type="button" variant="outline" onClick={() => cancel.mutate(job.id)} loading={cancel.isPending}>
                <SquareIcon aria-hidden /> Cancel job
              </Button>
            ) : null}
            {admin && stopped ? (
              <Button type="button" variant="outline" onClick={() => retry.mutate(job.id)} loading={retry.isPending}>
                <RotateCcwIcon aria-hidden /> Run again
              </Button>
            ) : null}
          </>
        ) : null
      }
    >
      <QueryState
        query={query}
        skeleton="detail"
        errorTitle="Could not load the job"
        notFound={{
          title: 'Job not found',
          description: 'There is no job with this id (any more). Jobs of a removed repository are deleted with it.',
          back: { href: path('jobs'), label: 'Back to jobs' },
        }}
      >
        {(found) => <JobBody job={found} />}
      </QueryState>
    </Page>
  );
}
