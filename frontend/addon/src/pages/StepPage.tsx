import { type AddonCrumbProps, useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  CardGrid,
  ConfirmDialog,
  EmptyState,
  CopyButton,
  Fact,
  FactList,
  InlineCode,
  Page,
  QueryState,
  RelativeTime,
  SectionCard,
} from '@oakestra/ui';
import { CircleXIcon, ExternalLinkIcon, LoaderCircleIcon, SquareIcon } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link, useParams } from 'react-router';

import { errorText, type JobDetail, isActiveJob, useCancelJob, useIsAdmin, useJob, useRepositories, useRun } from '../api';
import { FailedCalls, JobLog, type LogTab, toolCallsOf } from '../components/job-log';
import { JobPreview } from '../components/job-preview';
import { LabelsRepository } from '../components/label-picker';
import { useRunNamesOf } from '../components/run-steps';
import {
  decidedFields,
  decisionTime,
  decisionsOf,
  hasSubject,
  jobDuration,
  JOB_PHASE_LABELS,
  kitLabel,
  JobStateBadge,
  plural,
  previewSummary,
  safeHref,
  splitEvent,
  subjectName,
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

/** The run's row for this job, which carries the step's name, and that name as the run views show it. */
function useStepRow(runId: string | undefined, jobId: string | undefined) {
  const run = useRun(runId).data;
  const names = useRunNamesOf(run);
  const step = run?.steps.find((s) => s.job_id === jobId);
  return { run, step, title: step ? names.step(step) : undefined };
}

// Shares the run page's queries, so the crumb costs no extra request.
export function StepCrumb({ params }: AddonCrumbProps) {
  return useStepRow(params.runId, params.jobId).title ?? 'Step';
}

function StepBody({ job }: { job: JobDetail }) {
  const decisions = decisionsOf(job.result);
  const { name: forge } = useRepositoryWording(job.repository_id || undefined);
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
          <AlertTitle>{job.state === 'failed' ? 'This step failed' : 'This step was cancelled'}</AlertTitle>
          <AlertDescription>{job.error || 'No reason was recorded.'}</AlertDescription>
        </Alert>
      ) : job.outcome && job.outcome !== 'completed' ? (
        <Alert variant="info">
          <AlertTitle>How the step ended</AlertTitle>
          <AlertDescription>The assistant stopped with: {humanize(job.outcome)}.</AlertDescription>
        </Alert>
      ) : null}

      <CardGrid>
        {/* One label width for both lists, so their values start on the same line. */}
        <SectionCard title="Step">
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
            <Fact label="ID">
              <span className="oas:inline-flex oas:items-center oas:gap-1">
                <InlineCode>{job.id}</InlineCode>
                <CopyButton value={job.id} label="Copy step ID" size="icon-xs" />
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
                    {plural(job.transcript.steps, 'turn')}, {plural(job.transcript.tool_calls, 'tool call')}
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
          <LabelsRepository value={admin ? (job.repository_id ?? undefined) : undefined}>
            <JobPreview preview={job.preview} dryRun={job.dry_run} decisions={decisions} forge={forge} />
          </LabelsRepository>
        </SectionCard>
      ) : null}

      <JobLog job={job} calls={calls} tab={logTab} onTabChange={setLogTab} />
    </>
  );
}

/**
 * The detail of one step of a run, the part that ran an agent: its subject and state in the
 * header, how it ran, which models it used, what it posted or would have posted, and its log. A
 * page of its own, so it can be linked, reloaded and watched while it runs.
 */
export function StepPage() {
  const { runId = '', jobId } = useParams();
  const path = useAddonPath();
  const admin = useIsAdmin();
  const query = useJob(jobId);
  const repositories = useRepositories();
  const cancel = useCancelJob();
  const [confirmCancel, setConfirmCancel] = useState(false);
  const { run, title } = useStepRow(runId, jobId);
  // The run is in the address and in the crumb, so a step of another run, or of none, must not borrow
  // it: nothing of it may reach the header or its actions, which could stop another run's step.
  const foreign = !!query.data && query.data.run_id !== runId;
  const job = foreign ? undefined : query.data;
  const { name: forge } = useRepositoryWording(job?.repository_id || undefined);
  const href = hasSubject(job?.subject) ? safeHref(job.subject.url) : undefined;
  const repository = repositories.data?.find((r) => r.id === job?.repository_id)?.full_name;
  const name = title ?? (job ? kitLabel(job.kit) : 'Step');
  const back = { href: path('runs', runId), label: 'Back to the run' };

  return (
    <Page
      title={job ? name : undefined}
      fallbackTitle={job ? name : 'Step'}
      pending={query.isPending}
      description={job ? [subjectName(job.subject, ''), run?.workflow_name, repository].filter(Boolean).join(', ') : undefined}
      meta={
        job ? (
          <>
            <JobStateBadge state={job.state} />
            {job.phase && JOB_PHASE_LABELS[job.phase] ? <span>{JOB_PHASE_LABELS[job.phase]}</span> : null}
            {job.dry_run ? <span>Dry run</span> : null}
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
              <Button type="button" variant="outline" onClick={() => setConfirmCancel(true)}>
                <SquareIcon aria-hidden /> Cancel step
              </Button>
            ) : null}
          </>
        ) : null
      }
    >
      <QueryState
        query={query}
        skeleton="detail"
        errorTitle="Could not load the step"
        notFound={{
          title: 'Step not found',
          description: 'There is no detail for this step (any more). It is deleted with its repository.',
          back,
        }}
      >
        {(found) =>
          foreign ? (
            <EmptyState
              title="Step not found"
              description="This step does not belong to this run."
              actions={
                <Button asChild variant="outline">
                  <Link to={back.href}>{back.label}</Link>
                </Button>
              }
            />
          ) : (
            <StepBody job={found} />
          )
        }
      </QueryState>
      {job ? (
        <ConfirmDialog
          open={confirmCancel}
          onOpenChange={(open) => {
            setConfirmCancel(open);
            if (!open) cancel.reset();
          }}
          title={`Cancel ${name}?`}
          description="The step's container is stopped and the step ends as cancelled. That usually ends the run; steps the workflow runs after the run (finally) still run."
          confirmLabel="Cancel step"
          cancelLabel="Keep running"
          pendingLabel="Cancelling..."
          destructive
          pending={cancel.isPending}
          error={cancel.error ? errorText(cancel.error) : undefined}
          onConfirm={() => cancel.mutate(job.id, { onSuccess: () => setConfirmCancel(false) })}
        />
      ) : null}
    </Page>
  );
}
