import {
  Alert,
  AlertDescription,
  AlertTitle,
  Badge,
  Button,
  CopyButton,
  cn,
  Fact,
  FactList,
  focusRingClassName,
  InlineCode,
  Inline,
  MetaList,
  PageSection,
  QueryErrorAlert,
  RelativeTime,
  SectionSkeleton,
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  Stack,
} from '@oakestra/ui';
import { CircleXIcon, ExternalLinkIcon, LoaderCircleIcon, RotateCcwIcon, ScrollTextIcon, SquareIcon, ZapIcon } from 'lucide-react';
import { useEffect, useState } from 'react';

import { isActiveJob, useCancelJob, useFeatures, useJob, useRepositories, useRetryJob } from '../api';
import { JobLogDialog, toolCallsOf } from '../components/job-log';
import { JobPreview } from '../components/job-preview';
import {
  decidedFields,
  decisionTime,
  decisionsOf,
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

/** One job: key facts, then what it posted or would have posted. The full log is in JobLogDialog. */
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
      <SheetContent size="lg" className="oas:w-full oas:overflow-y-auto">
        <SheetHeader>
          <SheetTitle>{feature ?? 'Job'}</SheetTitle>
          <SheetDescription>{repository ?? 'Details of this run.'}</SheetDescription>
        </SheetHeader>
        <Stack gap="lg" className="oas:px-5 oas:pb-5">
          {query.isError ? (
            <QueryErrorAlert title="Could not load the job" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />
          ) : null}
          {!job && !query.isError ? <SectionSkeleton rows={6} /> : null}
          {job ? (
            <>
              <Stack gap="sm">
                <MetaList>
                  <JobStateBadge state={job.state} />
                  {job.dry_run ? <Badge variant="outline">Dry run</Badge> : null}
                  {job.mode ? <span>{MODE_LABELS[job.mode]} mode</span> : null}
                  {job.attempt > 1 ? <span>Attempt {job.attempt}</span> : null}
                </MetaList>
                <p className="oas:text-sm">
                  {href ? (
                    <a
                      href={href}
                      target="_blank"
                      rel="noreferrer"
                      className={cn('oas:inline-flex oas:items-center oas:gap-1 oas:rounded-sm oas:font-medium oas:text-primary oas:hover:underline', focusRingClassName)}
                    >
                      #{job.subject.number} {job.subject.title}
                      <ExternalLinkIcon className="oas:size-3 oas:shrink-0" aria-hidden />
                      <span className="oas:sr-only"> (opens in a new tab)</span>
                    </a>
                  ) : (
                    <>
                      #{job.subject.number} {job.subject.title}
                    </>
                  )}
                </p>
              </Stack>

              {isActiveJob(job.state) && latest ? (
                <p className="oas:flex oas:items-center oas:gap-1.5 oas:text-sm oas:text-muted-foreground" aria-live="polite">
                  <LoaderCircleIcon className="oas:size-4 oas:shrink-0 oas:animate-spin" aria-hidden />
                  <span>{splitEvent(latest.message).text}</span>
                </p>
              ) : null}

              <Inline gap="sm">
                <Button type="button" variant="outline" onClick={() => setLogOpen(true)}>
                  <ScrollTextIcon aria-hidden /> View log
                </Button>
                {admin && isActiveJob(job.state) ? (
                  <Button type="button" variant="outline" onClick={() => cancel.mutate(job.id)} loading={cancel.isPending}>
                    <SquareIcon aria-hidden /> Cancel job
                  </Button>
                ) : null}
                {admin && (job.state === 'failed' || job.state === 'cancelled') ? (
                  <Button type="button" variant="outline" onClick={() => retry.mutate(job.id)} loading={retry.isPending}>
                    <RotateCcwIcon aria-hidden /> Run again
                  </Button>
                ) : null}
              </Inline>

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

              <PageSection title="Overview" headingLevel={3}>
                <FactList>
                  <Fact label="Result">{job.preview ? previewSummary(job.preview, job.dry_run) : undefined}</Fact>
                  <Fact label="Duration">{jobDuration(job, now)}</Fact>
                  <Fact label="Created">
                    <RelativeTime value={job.created_at} />
                  </Fact>
                  {isActiveJob(job.state) && latest ? (
                    <Fact label="Last activity">
                      <RelativeTime value={latest.at} />
                    </Fact>
                  ) : null}
                  <Fact label="Commit">{job.head_sha ? <InlineCode>{job.head_sha.slice(0, 7)}</InlineCode> : undefined}</Fact>
                  <Fact label="Model">
                    {job.model && !fast ? (
                      <>
                        <InlineCode>{job.model}</InlineCode>
                        {pendingDecision ? <span className="oas:text-muted-foreground"> for anything the decision model can't settle</span> : null}
                      </>
                    ) : undefined}
                  </Fact>
                  {pendingDecision ? (
                    <Fact label="Decision model">
                      <div className="oas:flex oas:items-start oas:gap-1.5">
                        <ZapIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-muted-foreground" aria-hidden />
                        <span>
                          <InlineCode>{job.decision_model}</InlineCode> decides first
                        </span>
                      </div>
                    </Fact>
                  ) : null}
                  {decisions ? (
                    <Fact label="Decision model">
                      <div className="oas:flex oas:items-start oas:gap-1.5">
                        <ZapIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-muted-foreground" aria-hidden />
                        <span>
                          <InlineCode>{decisions.model}</InlineCode> {decisions.depth === 'fast' ? 'decided everything' : `decided ${decidedFields(decisions).toLowerCase()}`} in{' '}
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
                  <Fact label="Job ID">
                    <span className="oas:inline-flex oas:items-center oas:gap-1">
                      <InlineCode>{job.id}</InlineCode>
                      <CopyButton value={job.id} label="Copy job ID" size="icon-xs" />
                    </span>
                  </Fact>
                </FactList>
              </PageSection>

              {job.preview ? (
                <PageSection title={job.dry_run ? 'What would have been posted' : 'What was posted'} headingLevel={3}>
                  <JobPreview preview={job.preview} dryRun={job.dry_run} decisions={decisions} />
                </PageSection>
              ) : null}
            </>
          ) : null}
        </Stack>
        {job && logOpen ? <JobLogDialog job={job} calls={calls} title={feature ?? 'Job'} onClose={() => setLogOpen(false)} /> : null}
      </SheetContent>
    </Sheet>
  );
}
