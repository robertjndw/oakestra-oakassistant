import {
  Alert,
  AlertDescription,
  AlertTitle,
  Badge,
  Button,
  CopyButton,
  Fact,
  FactList,
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  Skeleton,
} from '@oakestra/ui';
import { CircleXIcon, LoaderCircleIcon, RotateCcwIcon, ScrollTextIcon, SquareIcon, ZapIcon } from 'lucide-react';
import { useEffect, useState } from 'react';

import { isActiveJob, useCancelJob, useFeatures, useJob, useRepositories, useRetryJob } from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { JobLogDialog, toolCallsOf } from '../components/job-log';
import { JobPreview } from '../components/job-preview';
import {
  decidedFields,
  decisionTime,
  decisionsOf,
  formatRelative,
  formatTime,
  jobDuration,
  JobStateBadge,
  MODE_LABELS,
  plural,
  previewSummary,
  safeHref,
  splitEvent,
  usageLine,
} from '../lib';

const humanize = (text: string) => text.replaceAll('_', ' ');

/** One job: key facts, then what it posted or would have posted. The full log is in JobLogDialog. */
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

export function JobSheet({ jobId, admin, onClose }: { jobId: string; admin: boolean; onClose: () => void }) {
  const query = useJob(jobId);
  const features = useFeatures();
  const repositories = useRepositories();
  const retry = useRetryJob();
  const cancel = useCancelJob();
  const job = query.data;
  const decisions = decisionsOf(job?.result);
  const href = safeHref(job?.subject.url);
  const feature = features.data?.find((f) => f.id === job?.feature)?.label ?? job?.feature;
  const repository = repositories.data?.find((r) => r.id === job?.repository_id)?.full_name;
  const [logOpen, setLogOpen] = useState(false);
  const fast = decisions?.depth === 'fast';
  // Fast or Thorough is only known from the result's decisions block. Until the result is in,
  // show the decision model the job got at launch.
  const pendingDecision = !decisions && !!job?.decision_model && isActiveJob(job.state);
  const calls = job ? toolCallsOf(job, fast) : [];
  const latest = job?.events.at(-1);
  const now = useNow(!!job && isActiveJob(job.state));
  const failedCalls = calls.filter((c) => c.error).length;

  return (
    <Sheet open onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="oas:w-full oas:overflow-y-auto oas:sm:max-w-xl">
        <SheetHeader>
          <SheetTitle>{feature ?? 'Job'}</SheetTitle>
          <SheetDescription>{repository ?? 'Details of this run.'}</SheetDescription>
        </SheetHeader>
        <div className="oas:space-y-6 oas:px-4 oas:pb-6">
          {query.isError ? <BackendErrorAlert title="Could not load the job" error={query.error} /> : null}
          {!job && !query.isError ? <Skeleton className="oas:h-48 oas:w-full" /> : null}
          {job ? (
            <>
              <div className="oas:space-y-2">
                <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-2">
                  <JobStateBadge state={job.state} />
                  {job.dry_run ? <Badge variant="outline">Dry run</Badge> : null}
                  {job.mode ? <Badge variant="secondary">Mode: {MODE_LABELS[job.mode]}</Badge> : null}
                  {job.attempt > 1 ? <Badge variant="secondary">Attempt {job.attempt}</Badge> : null}
                </div>
                <p className="oas:text-sm">
                  {href ? (
                    <a href={href} target="_blank" rel="noreferrer" className="oas:underline">
                      #{job.subject.number} {job.subject.title}
                    </a>
                  ) : (
                    <>
                      #{job.subject.number} {job.subject.title}
                    </>
                  )}
                </p>
              </div>

              {isActiveJob(job.state) && latest ? (
                <p className="oas:flex oas:items-center oas:gap-1.5 oas:text-sm oas:text-muted-foreground" aria-live="polite">
                  <LoaderCircleIcon className="oas:size-4 oas:shrink-0 oas:motion-safe:animate-spin" aria-hidden />
                  <span>{splitEvent(latest.message).text}</span>
                </p>
              ) : null}

              <div className="oas:flex oas:flex-wrap oas:gap-2">
                <Button type="button" variant="outline" onClick={() => setLogOpen(true)}>
                  <ScrollTextIcon aria-hidden /> View log
                </Button>
                {admin && isActiveJob(job.state) ? (
                  <Button type="button" variant="outline" onClick={() => cancel.mutate(job.id)} disabled={cancel.isPending}>
                    <SquareIcon aria-hidden /> Cancel job
                  </Button>
                ) : null}
                {admin && (job.state === 'failed' || job.state === 'cancelled') ? (
                  <Button type="button" variant="outline" onClick={() => retry.mutate(job.id)} disabled={retry.isPending}>
                    <RotateCcwIcon aria-hidden /> Retry
                  </Button>
                ) : null}
              </div>

              {job.state === 'failed' || job.state === 'cancelled' ? (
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

              <section className="oas:space-y-3" aria-labelledby="job-overview">
                <h3 id="job-overview" className="oas:text-sm oas:font-semibold">
                  Overview
                </h3>
                <FactList>
                  <Fact label="Result">{job.preview ? previewSummary(job.preview, job.dry_run) : undefined}</Fact>
                  <Fact label="Duration">{jobDuration(job, now)}</Fact>
                  <Fact label="Created">
                    <time dateTime={new Date(job.created_at).toISOString()} title={formatTime(job.created_at)}>
                      {formatRelative(job.created_at)}
                    </time>
                  </Fact>
                  {isActiveJob(job.state) && latest ? (
                    <Fact label="Last activity">
                      <time dateTime={new Date(latest.at).toISOString()} title={formatTime(latest.at)}>
                        {formatRelative(latest.at)}
                      </time>
                    </Fact>
                  ) : null}
                  <Fact label="Commit">{job.head_sha ? <code>{job.head_sha.slice(0, 7)}</code> : undefined}</Fact>
                  <Fact label="Model">
                    {job.model && !fast ? (
                      <>
                        <code>{job.model}</code>
                        {pendingDecision ? <span className="oas:text-muted-foreground"> for anything the decision model can't settle</span> : null}
                      </>
                    ) : undefined}
                  </Fact>
                  {pendingDecision ? (
                    <Fact label="Decision model">
                      <div className="oas:flex oas:items-start oas:gap-1.5">
                        <ZapIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0" aria-hidden />
                        <span>
                          <code>{job.decision_model}</code> decides first
                        </span>
                      </div>
                    </Fact>
                  ) : null}
                  {decisions ? (
                    <Fact label="Decision model">
                      <div className="oas:flex oas:items-start oas:gap-1.5">
                        <ZapIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0" aria-hidden />
                        <span>
                          <code>{decisions.model}</code> {decisions.depth === 'fast' ? 'decided everything' : `decided ${decidedFields(decisions).toLowerCase()}`} in{' '}
                          {decisionTime(decisions.duration_ms)}
                          {decisions.depth === 'fast' ? '' : ', the language model the rest'}
                        </span>
                      </div>
                    </Fact>
                  ) : null}
                  {/* A Fast job never ran the agent, so its transcript is all zeros. */}
                  <Fact label="Agent">
                    {job.transcript && !fast ? (
                      <>
                        {plural(job.transcript.steps, 'step')}, {plural(job.transcript.tool_calls, 'tool call')}
                        {failedCalls > 0 ? <span className="oas:text-destructive">, {failedCalls} failed</span> : null}
                      </>
                    ) : undefined}
                  </Fact>
                  <Fact label="Model usage">{usageLine(job, true) ?? undefined}</Fact>
                  <Fact label="Job id">
                    <span className="oas:inline-flex oas:items-center oas:gap-1">
                      <code className="oas:text-xs">{job.id}</code>
                      <CopyButton value={job.id} label="Copy job id" size="icon-xs" />
                    </span>
                  </Fact>
                </FactList>
              </section>

              {job.preview ? (
                <section className="oas:space-y-3" aria-labelledby="job-preview">
                  <h3 id="job-preview" className="oas:text-sm oas:font-semibold">
                    {job.dry_run ? 'What would have been posted' : 'What was posted'}
                  </h3>
                  <JobPreview preview={job.preview} dryRun={job.dry_run} decisions={decisions} />
                </section>
              ) : null}

            </>
          ) : null}
        </div>
        {job && logOpen ? <JobLogDialog job={job} calls={calls} title={feature ?? 'Job'} onClose={() => setLogOpen(false)} /> : null}
      </SheetContent>
    </Sheet>
  );
}
