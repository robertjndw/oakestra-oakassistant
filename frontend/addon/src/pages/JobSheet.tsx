import {
  Alert,
  AlertDescription,
  AlertTitle,
  Badge,
  Button,
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  Skeleton,
} from '@oakestra/ui';
import { CircleXIcon, RotateCcwIcon, SquareIcon, ZapIcon } from 'lucide-react';

import { isActiveJob, useCancelJob, useFeatures, useJob, useRepositories, useRetryJob } from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { JobPreview } from '../components/job-preview';
import { decidedFields, decisionTime, decisionsOf, formatCount, formatDuration, formatTime, JobStateBadge, MODE_LABELS, safeHref, usageLine } from '../lib';

const humanize = (text: string) => text.replaceAll('_', ' ');

/** One job in full: what happened, in order, and what it wrote or would have written. */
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
                <p className="oas:text-sm oas:text-muted-foreground">
                  Created {formatTime(job.created_at)}
                  {job.finished_at && job.started_at ? `, took ${formatDuration(job.finished_at - job.started_at)}` : ''}
                  {job.model && decisions?.depth !== 'fast' ? `, model ${job.model}` : ''}
                </p>
                {usageLine(job, true) ? <p className="oas:text-sm oas:text-muted-foreground">Used {usageLine(job, true)}</p> : null}
                {decisions ? (
                  <p className="oas:flex oas:items-center oas:gap-1.5 oas:text-sm">
                    <ZapIcon className="oas:size-4 oas:shrink-0" aria-hidden />
                    <span>
                      {decisions.depth === 'fast' ? 'Decided' : `${decidedFields(decisions)} decided`} by <code>{decisions.model}</code> (decision model) in{' '}
                      {decisionTime(decisions.duration_ms)}
                      {decisions.depth === 'fast' ? '' : ', the rest by the language model'}
                    </span>
                  </p>
                ) : null}
              </div>

              {admin ? (
                <div className="oas:flex oas:gap-2">
                  {isActiveJob(job.state) ? (
                    <Button type="button" variant="outline" onClick={() => cancel.mutate(job.id)} disabled={cancel.isPending}>
                      <SquareIcon aria-hidden /> Cancel job
                    </Button>
                  ) : null}
                  {job.state === 'failed' || job.state === 'cancelled' ? (
                    <Button type="button" variant="outline" onClick={() => retry.mutate(job.id)} disabled={retry.isPending}>
                      <RotateCcwIcon aria-hidden /> Retry
                    </Button>
                  ) : null}
                </div>
              ) : null}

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

              {job.preview ? (
                <section className="oas:space-y-3" aria-labelledby="job-preview">
                  <h3 id="job-preview" className="oas:text-sm oas:font-semibold">
                    {job.dry_run ? 'What would have been posted' : 'What was posted'}
                  </h3>
                  <JobPreview preview={job.preview} dryRun={job.dry_run} decisions={decisions} />
                </section>
              ) : null}

              <section className="oas:space-y-3" aria-labelledby="job-events">
                <h3 id="job-events" className="oas:text-sm oas:font-semibold">
                  What happened
                </h3>
                {job.events.length === 0 ? (
                  <p className="oas:text-sm oas:text-muted-foreground">Nothing has been recorded yet.</p>
                ) : (
                  <ol className="oas:space-y-2 oas:border-l oas:pl-4">
                    {job.events.map((event) => (
                      <li key={event.seq} className="oas:text-sm">
                        <p>{event.message}</p>
                        <p className="oas:text-xs oas:text-muted-foreground">{formatTime(event.at)}</p>
                      </li>
                    ))}
                  </ol>
                )}
              </section>

              {/* A Fast job never ran the agent, so its transcript is all zeros. */}
              {job.transcript && decisions?.depth !== 'fast' ? (
                <section className="oas:space-y-3" aria-labelledby="job-transcript">
                  <h3 id="job-transcript" className="oas:text-sm oas:font-semibold">
                    How the assistant worked
                  </h3>
                  <p className="oas:text-sm oas:text-muted-foreground">
                    {job.transcript.steps} steps, {job.transcript.tool_calls} tool calls (looking at files and the like),{' '}
                    {formatCount(job.transcript.prompt_tokens + job.transcript.completion_tokens)} tokens, in{' '}
                    {formatDuration(job.transcript.duration_ms)}.
                  </p>
                  {job.transcript.calls && job.transcript.calls.length > 0 ? (
                    <details className="oas:text-sm">
                      <summary className="oas:cursor-pointer oas:font-medium">Show the tool calls</summary>
                      <ol className="oas:mt-2 oas:space-y-1 oas:font-mono oas:text-xs">
                        {job.transcript.calls.map((call, i) => (
                          <li key={`${call.step}-${i}`} className={call.error ? 'oas:text-destructive' : undefined}>
                            {call.step}. {call.tool}
                            {call.args ? ` ${call.args}` : ''}
                            {call.error ? ' (failed)' : ''}
                          </li>
                        ))}
                      </ol>
                    </details>
                  ) : null}
                </section>
              ) : null}
            </>
          ) : null}
        </div>
      </SheetContent>
    </Sheet>
  );
}
