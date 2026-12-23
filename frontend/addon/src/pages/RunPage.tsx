import { type AddonCrumbProps, useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  CardGrid,
  CopyButton,
  DisabledReason,
  Fact,
  FactList,
  InlineCode,
  Page,
  plural,
  QueryState,
  RelativeTime,
  SectionCard,
  Skeleton,
  Tabs,
  TabsList,
  TabsTrigger,
} from '@oakestra/ui';
import { CircleXIcon, ClockIcon, InfoIcon, PlayIcon, RotateCcwIcon, SquareIcon, TriangleAlertIcon } from 'lucide-react';
import { lazy, Suspense, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';

import { errorText, isLiveRun, type RunDecision, type RunDetail, type RunStep, useCancelRun, useIsAdmin, useRepositories, useRetryRun, useRun, useWorkflow } from '../api';
import { canCancel, canRetry, CancelRunDialog, useWorkflowDeleted } from '../components/run-row';
import { RunItemLessDialog, triggerOfRun } from '../components/run-itemless-form';
import { OpenOnForge } from '../components/open-on-forge';
import { type RunNames, RunSteps, useRunNamesOf } from '../components/run-steps';
import { StartedWith } from '../components/started-with';
import { WaitAnswers } from '../components/wait-answer';
import { describeCases, formatPercent, formatTime, inlineLinkClassName, RunStateBadge, safeHref, startedByText, SubjectTitle, subjectName } from '../lib';
import { useRepositoryWording } from '../platforms/wording';
import { hasInexactNumber } from '../values';

// Shares the page's query, so the crumb costs no extra request.
export function RunCrumb({ params }: AddonCrumbProps) {
  const run = useRun(params.runId).data;
  return run ? (run.item ? `#${run.item.number}` : run.workflow_name) : 'Run';
}

const SOURCES: Record<string, string> = { decision: 'the decision model', language: 'the language model' };

function Decision({ question, decision }: { question: string; decision: RunDecision }) {
  const model = decision.model ? <InlineCode>{decision.model}</InlineCode> : null;
  return (
    <li className="oas:space-y-1 oas:py-3">
      <p className="oas:text-sm oas:font-medium">{question}</p>
      <p className="oas:text-sm">
        {decision.yes ? 'Yes' : 'No'}
        {decision.probability > 0 ? <span className="oas:text-muted-foreground"> ({formatPercent(decision.probability)} sure)</span> : null}
        <span className="oas:text-muted-foreground">
          {' '}
          answered by {SOURCES[decision.source ?? ''] ?? decision.source ?? 'a model'} {model}
          {decision.fallback ? ', since the decision model did not answer' : ''}
        </span>
      </p>
      {decision.reason ? <p className="oas:text-sm oas:text-muted-foreground">{decision.reason}</p> : null}
    </li>
  );
}

function Decisions({ decisions }: { decisions: Record<string, RunDecision> }) {
  const entries = Object.entries(decisions);
  if (entries.length === 0) return null;
  return (
    <SectionCard title="Decisions" description="Questions in the workflow's conditions that a model answered, stored before anything acted on the answer.">
      <ul aria-label="Decisions" className="oas:divide-y">
        {entries.map(([question, decision]) => (
          <Decision key={question} question={question} decision={decision} />
        ))}
      </ul>
    </SectionCard>
  );
}

// React Flow is most of the weight of the diagram, so the timeline never loads it.
const RunDiagram = lazy(() => import('../components/run-diagram'));

type StepsTab = 'timeline' | 'diagram';

/** The timeline is the default and the accessible reading; the diagram shows the same rows on the version's canvas. */
function StepsView({ run, names }: { run: RunDetail; names: RunNames }) {
  const [tab, setTab] = useState<StepsTab>('timeline');
  return (
    <div className="oas:space-y-4">
      <Tabs value={tab} onValueChange={(v) => setTab(v as StepsTab)}>
        <TabsList aria-label="How to show the steps">
          <TabsTrigger value="timeline">Timeline</TabsTrigger>
          <TabsTrigger value="diagram">Diagram</TabsTrigger>
        </TabsList>
      </Tabs>
      {tab === 'timeline' ? (
        <RunSteps steps={run.steps} repositoryId={run.repository_id} dryRun={run.dry_run} runId={run.id} names={names} />
      ) : (
        <Suspense fallback={<Skeleton className="oas:h-[34rem] oas:w-full" />}>
          <RunDiagram workflowId={run.workflow_id} version={run.version} steps={run.steps} repositoryId={run.repository_id} dryRun={run.dry_run} runId={run.id} />
        </Suspense>
      )}
    </div>
  );
}

/** The comment a wait wants a thumbs-up on, from the preview of the step its case names. */
function watchedUrl(run: RunDetail, wait: RunStep): string | undefined {
  const of = Object.values(wait.waits_for?.cases ?? {}).flatMap((matchers) => matchers.filter((m) => m.event === 'comment.thumbs_up').map((m) => m.of));
  return safeHref(run.steps.findLast((s) => s.step_id && of.includes(s.step_id) && s.preview?.url)?.preview?.url);
}

/** What a live run waits for and until when. A wait with buttons has its own card. */
function Held({ run, names }: { run: RunDetail; names: RunNames }) {
  const { name: forge } = useRepositoryWording(run.repository_id || undefined);
  if (!isLiveRun(run.state)) return null;
  return run.steps
    .filter((s) => s.state === 'waiting' && (s.kind === 'delay' || (s.waits_for && !s.waits_for.answers?.length)))
    .map((s) => {
      const url = watchedUrl(run, s);
      const until = s.deadline ? ` until ${formatTime(s.deadline)}` : '';
      return (
        <Alert key={s.id} variant="info">
          <ClockIcon aria-hidden />
          <AlertTitle>{s.kind === 'delay' ? `Paused${until}` : `Waiting for an event${until}`}</AlertTitle>
          <AlertDescription>
            {s.kind === 'delay' ? (
              'The run continues on its own after that.'
            ) : (
              <ul>
                {describeCases(s.waits_for?.cases ?? {}, names.event).map((line) => (
                  <li key={line}>{line}</li>
                ))}
              </ul>
            )}
            {url ? (
              <a href={url} target="_blank" rel="noreferrer" className={inlineLinkClassName}>
                Open the comment on {forge}
                <span className="oas:sr-only"> (opens in a new tab)</span>
              </a>
            ) : null}
          </AlertDescription>
        </Alert>
      );
    });
}

/** The run whose step started this one. */
function ParentRun({ id }: { id: string }) {
  const path = useAddonPath();
  const parent = useRun(id).data;
  return (
    <Link to={path('runs', id)} className="oas:underline oas:underline-offset-2">
      {parent ? `A run of ${parent.workflow_name}` : 'A run of another workflow'}
    </Link>
  );
}

function RunBody({ run, names }: { run: RunDetail; names: RunNames }) {
  const path = useAddonPath();
  const endStep = run.end_step ? run.steps.find((s) => s.step_id === run.end_step) : undefined;
  const repositories = useRepositories();
  const repository = repositories.data?.find((r) => r.id === run.repository_id);
  const live = isLiveRun(run.state);
  const deleted = useWorkflowDeleted(run);
  const main = run.steps.filter((s) => s.path.startsWith('steps'));
  // The finally steps may have done something although every main step was skipped.
  const afterRan = run.steps.some((s) => !s.path.startsWith('steps') && s.state !== 'skipped');
  const idle = run.state === 'done' && main.length > 0 && main.every((s) => s.state === 'skipped');
  const ended = run.state === 'failed' || run.state === 'cancelled' || run.state === 'skipped';
  return (
    <>
      {run.problem && live ? (
        <Alert variant="warning">
          <TriangleAlertIcon aria-hidden />
          <AlertTitle>The run is stuck on a problem</AlertTitle>
          <AlertDescription>
            {run.problem}
            {run.problem_since ? <> It has been like this since {formatTime(run.problem_since)}.</> : null} The step fails by itself if it does not pass within a day.
          </AlertDescription>
        </Alert>
      ) : null}

      {ended ? (
        <Alert variant={run.state === 'skipped' ? 'info' : 'destructive'}>
          {run.state === 'skipped' ? <InfoIcon aria-hidden /> : <CircleXIcon aria-hidden />}
          <AlertTitle>{run.state === 'skipped' ? 'This run was skipped' : run.state === 'failed' ? 'This run failed' : 'This run was cancelled'}</AlertTitle>
          <AlertDescription>
            {run.reason || 'No reason was recorded.'}
            {run.end_step ? <> It ended at the step {endStep ? names.step(endStep) : run.end_step}.</> : null}
          </AlertDescription>
        </Alert>
      ) : run.state === 'done' && run.reason ? (
        <Alert variant="info">
          <InfoIcon aria-hidden />
          <AlertTitle>How the run ended</AlertTitle>
          <AlertDescription>{run.reason}</AlertDescription>
        </Alert>
      ) : idle ? (
        <Alert variant="info">
          <InfoIcon aria-hidden />
          <AlertTitle>{afterRan ? 'Every main step was skipped, only the finally steps ran' : 'Nothing was done: every step was skipped'}</AlertTitle>
          {main[0]?.error ? <AlertDescription>{main[0].error}</AlertDescription> : null}
        </Alert>
      ) : null}

      <WaitAnswers run={run} />
      <Held run={run} names={names} />

      <CardGrid>
        <SectionCard title="Run">
          <FactList labelWidth="md">
            <Fact label="Workflow">
              {deleted ? (
                `${run.workflow_name} (deleted)`
              ) : (
                <Link to={path('workflows', run.workflow_id)} className="oas:underline oas:underline-offset-2">
                  {run.workflow_name}
                </Link>
              )}{' '}
              <span className="oas:text-muted-foreground">version {run.version}</span>
            </Fact>
            <Fact label="Repository">
              {!run.repository_id ? 'None' : repository ? (
                <Link to={path('integrations', 'repositories', repository.id)} className="oas:underline oas:underline-offset-2">
                  {repository.full_name}
                </Link>
              ) : undefined}
            </Fact>
            <Fact label="Started">
              <RelativeTime value={run.created_at} />
            </Fact>
            <Fact label={live ? 'Last change' : 'Ended'}>
              <RelativeTime value={live ? run.updated_at : (run.ended_at ?? run.updated_at)} />
            </Fact>
            {run.parent_run_id ? (
              <Fact label="Started by">
                <ParentRun id={run.parent_run_id} />
              </Fact>
            ) : null}
            {run.item ? null : <Fact label="About">{run.trigger_event ? `${names.event(run.trigger_event)}, no issue or pull request` : 'No issue or pull request'}</Fact>}
            {run.outcome && run.outcome !== run.state ? <Fact label="Outcome">{run.outcome.replaceAll('_', ' ')}</Fact> : null}
            {run.note && run.note !== run.reason ? <Fact label="Note">{run.note}</Fact> : null}
            <Fact label="Run ID">
              <span className="oas:inline-flex oas:max-w-full oas:items-center oas:gap-1">
                <InlineCode className="oas:min-w-0 oas:break-all">{run.id}</InlineCode>
                <CopyButton value={run.id} label="Copy run ID" size="icon-xs" className="oas:shrink-0" />
              </span>
            </Fact>
          </FactList>
        </SectionCard>
        <StartedWith event={run.event} />
        <Decisions decisions={run.decisions ?? {}} />
      </CardGrid>

      <SectionCard title="Steps" description={run.steps.length === 0 ? undefined : plural(run.steps.length, 'step') + (live ? ' so far' : '')}>
        {run.steps.length === 0 ? (
          <p className="oas:text-sm oas:text-muted-foreground">{live ? 'The first step has not started yet.' : run.dry_run && run.outcome === 'dry_run' ? 'The wait is the first step, so nothing ran before it.' : 'No step ran.'}</p>
        ) : (
          <StepsView run={run} names={names} />
        )}
      </SectionCard>
    </>
  );
}

/** Starts a run without an item once more with the same input, from the workflow as it is now. */
function RunAgain({ run, deleted }: { run: RunDetail; deleted: boolean }) {
  const path = useAddonPath();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const query = useWorkflow(deleted ? undefined : run.workflow_id);
  const workflow = query.data;
  const reason = deleted
    ? 'The workflow was deleted.'
    : run.event?.truncated
      ? 'What started this run is too large to be shown in full, so it cannot be filled in again.'
      : hasInexactNumber(run.event?.data)
        ? 'What started this run has a number too large for the browser to keep exactly, so it cannot be filled in again.'
        : query.isLoadingError
          ? 'The workflow could not be loaded.'
          : workflow && !triggerOfRun(workflow, run)
            ? 'The workflow no longer has a trigger like the one that started this run.'
            : undefined;
  return (
    <>
      <DisabledReason reason={reason}>
        <Button type="button" variant="outline" onClick={() => setOpen(true)} disabled={reason !== undefined || !workflow}>
          <PlayIcon aria-hidden /> Run again
        </Button>
      </DisabledReason>
      {workflow && !reason ? (
        <RunItemLessDialog
          open={open}
          onOpenChange={setOpen}
          workflow={workflow}
          enabled={workflow.enabled}
          again={run}
          onStarted={(started) => {
            setOpen(false);
            void navigate(path('runs', started.id));
          }}
        />
      ) : null}
    </>
  );
}

/**
 * One run: the item and its state in the header, why it ended or what holds it up, the decisions
 * a model made, and every step with what it did. A live run refreshes by itself.
 */
export function RunPage() {
  const { runId } = useParams();
  const path = useAddonPath();
  const admin = useIsAdmin();
  const query = useRun(runId);
  const retry = useRetryRun();
  const cancel = useCancelRun();
  const run = query.data;
  const names = useRunNamesOf(run);
  const deleted = useWorkflowDeleted(run);
  const [confirmCancel, setConfirmCancel] = useState(false);
  const { name: forge } = useRepositoryWording(run?.repository_id || undefined);
  const href = safeHref(run?.item?.url);

  return (
    <Page
      title={
        run ? (
          <span>
            <SubjectTitle subject={run.item} fallback={run.workflow_name} />
          </span>
        ) : undefined
      }
      fallbackTitle={run ? subjectName(run.item, run.workflow_name) : 'Run'}
      pending={query.isPending}
      description={run ? `${run.workflow_name}, started ${startedByText(run, names.event)}` : undefined}
      meta={
        run ? (
          <>
            <RunStateBadge state={run.state} />
            {run.dry_run ? <span>Dry run</span> : null}
            {run.automatic ? <span>Automatic</span> : null}
          </>
        ) : null
      }
      actions={
        run ? (
          <>
            <OpenOnForge href={href} forge={forge} />
            {admin && canCancel(run) ? (
              <Button type="button" variant="outline" onClick={() => setConfirmCancel(true)}>
                <SquareIcon aria-hidden /> Cancel run
              </Button>
            ) : null}
            {admin && canRetry(run) ? (
              <DisabledReason reason={deleted ? 'The workflow was deleted.' : undefined}>
                <Button type="button" variant="outline" onClick={() => retry.mutate(run.id)} loading={retry.isPending} disabled={deleted}>
                  <RotateCcwIcon aria-hidden /> Retry run
                </Button>
              </DisabledReason>
            ) : null}
            {admin && !run.item && !isLiveRun(run.state) && run.event ? <RunAgain key={run.id} run={run} deleted={deleted} /> : null}
          </>
        ) : null
      }
    >
      <QueryState
        query={query}
        skeleton="detail"
        errorTitle="Could not load the run"
        notFound={{
          title: 'Run not found',
          description: 'There is no run with this id (any more). Runs of a removed repository are deleted with it.',
          back: { href: path('runs'), label: 'Back to runs' },
        }}
      >
        {(found) => <RunBody run={found} names={names} />}
      </QueryState>
      {run ? (
        <CancelRunDialog
          name={subjectName(run.item, run.workflow_name)}
          open={confirmCancel}
          onOpenChange={(open) => {
            setConfirmCancel(open);
            if (!open) cancel.reset();
          }}
          pending={cancel.isPending}
          error={cancel.error ? errorText(cancel.error) : undefined}
          onConfirm={() => cancel.mutate(run.id, { onSuccess: () => setConfirmCancel(false) })}
        />
      ) : null}
    </Page>
  );
}
