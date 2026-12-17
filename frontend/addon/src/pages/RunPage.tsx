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
  Skeleton,
  Tabs,
  TabsList,
  TabsTrigger,
} from '@oakestra/ui';
import { CircleXIcon, ExternalLinkIcon, InfoIcon, RotateCcwIcon, SquareIcon, TriangleAlertIcon } from 'lucide-react';
import { lazy, Suspense, useMemo, useState } from 'react';
import { Link, useParams } from 'react-router';

import { isLiveRun, type RunDecision, type RunDetail, useCancelRun, useIsAdmin, useRepositories, useRetryRun, useRun, useWorkflowVersion } from '../api';
import { canCancel, canRetry } from '../components/run-row';
import { caseNamesOf, RunSteps } from '../components/run-steps';
import { formatPercent, formatTime, plural, RunStateBadge, safeHref, startedByText, SubjectTitle, subjectName } from '../lib';
import { useRepositoryWording } from '../platforms/wording';

// Shares the page's query, so the crumb costs no extra request.
export function RunCrumb({ params }: AddonCrumbProps) {
  const run = useRun(params.runId).data;
  return run ? (run.item ? `#${run.item.number}` : run.workflow_name) : 'Run';
}

const startedBy = (run: Pick<RunDetail, 'started_by'>) => startedByText(run).toLowerCase();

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
function StepsView({ run }: { run: RunDetail }) {
  const [tab, setTab] = useState<StepsTab>('timeline');
  // The same query the diagram makes; without it the timeline still reads, with numbered cases.
  const pinned = useWorkflowVersion(run.workflow_id, run.version);
  const caseNames = useMemo(() => (pinned.data ? caseNamesOf(pinned.data.definition) : {}), [pinned.data]);
  return (
    <div className="oas:space-y-4">
      <Tabs value={tab} onValueChange={(v) => setTab(v as StepsTab)}>
        <TabsList aria-label="How to show the steps">
          <TabsTrigger value="timeline">Timeline</TabsTrigger>
          <TabsTrigger value="diagram">Diagram</TabsTrigger>
        </TabsList>
      </Tabs>
      {tab === 'timeline' ? (
        <RunSteps steps={run.steps} repositoryId={run.repository_id} dryRun={run.dry_run} runId={run.id} caseNames={caseNames} />
      ) : (
        <Suspense fallback={<Skeleton className="oas:h-[34rem] oas:w-full" />}>
          <RunDiagram workflowId={run.workflow_id} version={run.version} steps={run.steps} repositoryId={run.repository_id} dryRun={run.dry_run} runId={run.id} />
        </Suspense>
      )}
    </div>
  );
}

function RunBody({ run }: { run: RunDetail }) {
  const path = useAddonPath();
  const repositories = useRepositories();
  const repository = repositories.data?.find((r) => r.id === run.repository_id);
  const live = isLiveRun(run.state);
  const ended = run.state === 'failed' || run.state === 'cancelled' || run.state === 'skipped';
  return (
    <>
      {run.imported ? (
        <Alert variant="info">
          <InfoIcon aria-hidden />
          <AlertTitle>Carried over from before workflows</AlertTitle>
          <AlertDescription>The fixed features handled this item before workflows replaced them. It cannot be retried; start a new run instead.</AlertDescription>
        </Alert>
      ) : null}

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
            {run.end_step ? <> It ended at the step {run.end_step}.</> : null}
          </AlertDescription>
        </Alert>
      ) : run.state === 'done' && run.reason ? (
        <Alert variant="info">
          <InfoIcon aria-hidden />
          <AlertTitle>How the run ended</AlertTitle>
          <AlertDescription>{run.reason}</AlertDescription>
        </Alert>
      ) : null}

      <CardGrid>
        <SectionCard title="Run">
          <FactList labelWidth="md">
            <Fact label="Workflow">
              <Link to={path('workflows', run.workflow_id)} className="oas:underline oas:underline-offset-2">
                {run.workflow_name}
              </Link>{' '}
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
            <Fact label="Started by">{run.author ? `${startedByText(run)}, ${run.author}` : startedByText(run)}</Fact>
            {run.item ? null : <Fact label="About">{run.trigger_event ? `${run.trigger_event}, no issue or pull request` : 'No issue or pull request'}</Fact>}
            {run.outcome && run.outcome !== run.state ? <Fact label="Outcome">{run.outcome.replaceAll('_', ' ')}</Fact> : null}
            {run.note ? <Fact label="Note">{run.note}</Fact> : null}
            <Fact label="Run ID">
              <span className="oas:inline-flex oas:items-center oas:gap-1">
                <InlineCode>{run.id}</InlineCode>
                <CopyButton value={run.id} label="Copy run ID" size="icon-xs" />
              </span>
            </Fact>
          </FactList>
        </SectionCard>
        <Decisions decisions={run.decisions ?? {}} />
      </CardGrid>

      <SectionCard title="Steps" description={run.steps.length === 0 ? undefined : plural(run.steps.length, 'step') + ' so far'}>
        {run.steps.length === 0 ? (
          <p className="oas:text-sm oas:text-muted-foreground">{live ? 'The first step has not started yet.' : 'No step ran.'}</p>
        ) : (
          <StepsView run={run} />
        )}
      </SectionCard>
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
      description={run ? (run.item ? `${run.workflow_name}, ${run.item.kind === 'pull' ? 'pull request' : 'issue'}` : `${run.workflow_name}, started by ${startedBy(run)}`) : undefined}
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
            {href ? (
              <Button asChild variant="outline">
                <a href={href} target="_blank" rel="noreferrer">
                  <ExternalLinkIcon aria-hidden /> Open on {forge}
                  <span className="oas:sr-only"> (opens in a new tab)</span>
                </a>
              </Button>
            ) : null}
            {admin && canCancel(run) ? (
              <Button type="button" variant="outline" onClick={() => cancel.mutate(run.id)} loading={cancel.isPending}>
                <SquareIcon aria-hidden /> Cancel run
              </Button>
            ) : null}
            {admin && canRetry(run) ? (
              <Button type="button" variant="outline" onClick={() => retry.mutate(run.id)} loading={retry.isPending}>
                <RotateCcwIcon aria-hidden /> Retry run
              </Button>
            ) : null}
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
        {(found) => <RunBody run={found} />}
      </QueryState>
    </Page>
  );
}
