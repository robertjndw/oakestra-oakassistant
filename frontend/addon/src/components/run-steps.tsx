import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Collapsible, CollapsibleContent, CollapsibleTrigger, InlineCode, RelativeTime } from '@oakestra/ui';
import { ChevronDownIcon } from 'lucide-react';
import { createContext, type ReactNode, useContext, useMemo } from 'react';
import { Link } from 'react-router';

import { type Catalog, type Preview, type RunStep, type StepUsage, useIsAdmin, useWorkflowCatalog, useWorkflowVersion, type WorkflowDefinition, type WorkflowStep } from '../api';
import { eventOf, titleOf } from '../designer/catalog';
import { formatPath, listSteps, parsePath, stepAt } from '../designer/model';
import { describeCases, formatCount, formatDuration, formatTime, formatTimeout, isDraft, isSent, StepStateBadge, usageLine } from '../lib';
import { useRepositoryWording } from '../platforms/wording';
import { StepData } from '../designer/value-view';
import { isDryRunNote, JobPreview } from './job-preview';
import { LabelsRepository } from './label-picker';

/** One round of a repeat: the steps it ran. */
interface Round {
  index: number;
  steps: Node[];
}

/** One arm of a branch (a case or the else) or one lane of a parallel step: the steps it ran. */
export interface Arm {
  kind: 'case' | 'else' | 'lane';
  /** The case or lane number; unused for the else. */
  index: number;
  steps: Node[];
}

export interface Node {
  step: RunStep;
  rounds: Round[];
  arms: Arm[];
}

const LAST = /\[(\d+)\]$/;

const indexOf = (path: string) => Number(LAST.exec(path)?.[1] ?? 0);
const roundOf = (iteration: string | undefined) => {
  const parts = (iteration ?? '').split('.');
  return { round: Number(parts.at(-1) ?? 0) || 0, parent: parts.slice(0, -1).join('.') };
};

interface Placement {
  parent: string;
  /** A repeat's rounds are told apart by the last part of the iteration; the others share the container's. */
  repeat: boolean;
  arm?: Pick<Arm, 'kind' | 'index'>;
}

/** The container a step row sits in, read from its path, or undefined for a row of the top level. */
function placementOf(path: string): Placement | undefined {
  const segs = parsePath(path);
  if (!segs || typeof segs.at(-1) !== 'number') return undefined;
  const list = segs.at(-2);
  if (list === 'else' && segs.at(-3) === 'branch') return { parent: formatPath(segs.slice(0, -3)), repeat: false, arm: { kind: 'else', index: 0 } };
  if (list !== 'steps') return undefined;
  const holder = segs.at(-3);
  if (holder === 'repeat') return { parent: formatPath(segs.slice(0, -3)), repeat: true };
  const at = segs.at(-4);
  if (typeof holder === 'number' && at === 'cases' && segs.at(-5) === 'branch') return { parent: formatPath(segs.slice(0, -5)), repeat: false, arm: { kind: 'case', index: holder } };
  if (typeof holder === 'number' && at === 'lanes' && segs.at(-5) === 'parallel') return { parent: formatPath(segs.slice(0, -5)), repeat: false, arm: { kind: 'lane', index: holder } };
  return undefined;
}

const armOrder = (a: Arm, b: Arm) => (a.kind === 'else' ? 1 : 0) - (b.kind === 'else' ? 1 : 0) || a.index - b.index;

/**
 * Nests the flat list of step rows. A step inside a repeat has the path of the repeat plus
 * `.repeat.steps[i]` and, in `iteration`, the round it ran in (`2`, or `1.0` inside a repeat that
 * is itself in round 1). A step inside a branch or a parallel step has `.branch.cases[j].steps[i]`,
 * `.branch.else[i]` or `.parallel.lanes[j].steps[i]` and the iteration of the container. The main
 * steps and the finally steps come apart.
 */
export function buildTimeline(steps: RunStep[]): { main: Node[]; after: Node[] } {
  const nodes = new Map<string, Node>();
  const key = (path: string, iteration: string | undefined) => `${path}|${iteration ?? ''}`;
  for (const step of steps) nodes.set(key(step.path, step.iteration), { step, rounds: [], arms: [] });

  const top: Node[] = [];
  for (const step of steps) {
    const node = nodes.get(key(step.path, step.iteration)) as Node;
    const place = placementOf(step.path);
    if (!place) {
      top.push(node);
      continue;
    }
    const { round, parent } = roundOf(step.iteration);
    const holder = nodes.get(key(place.parent, place.repeat ? parent : step.iteration));
    // A child whose container row is missing still shows, at the top, rather than vanishing.
    if (!holder) {
      top.push(node);
      continue;
    }
    if (place.repeat) {
      let found = holder.rounds.find((r) => r.index === round);
      if (!found) {
        found = { index: round, steps: [] };
        holder.rounds.push(found);
      }
      found.steps.push(node);
    } else if (place.arm) {
      const { kind, index } = place.arm;
      let found = holder.arms.find((x) => x.kind === kind && x.index === index);
      if (!found) {
        found = { kind, index, steps: [] };
        holder.arms.push(found);
      }
      found.steps.push(node);
    }
  }
  const order = (a: Node, b: Node) => indexOf(a.step.path) - indexOf(b.step.path) || a.step.started_at - b.step.started_at;
  const sortInner = (list: Node[]) => {
    list.sort(order);
    for (const n of list) {
      n.rounds.sort((a, b) => a.index - b.index);
      n.arms.sort(armOrder);
      for (const r of n.rounds) sortInner(r.steps);
      for (const arm of n.arms) sortInner(arm.steps);
    }
  };
  sortInner(top);
  return { main: top.filter((n) => !n.step.path.startsWith('finally')), after: top.filter((n) => n.step.path.startsWith('finally')) };
}

/** The names of each branch's cases, by the branch step's path, read from the version the run pinned. */
export type CaseNames = Readonly<Record<string, readonly string[]>>;

export function caseNamesOf(definition: WorkflowDefinition): CaseNames {
  const out: Record<string, string[]> = {};
  for (const { step, path } of listSteps(definition)) if (step.branch) out[path] = step.branch.cases.map((c) => c.name);
  return out;
}

/**
 * How the run views name steps and events: the titles the designer shows, from the catalog and the
 * version the run pinned, so the timeline, the diagram and the step page agree. Without the catalog
 * the ids stand in.
 */
export interface RunNames {
  caseNames: CaseNames;
  step: (step: Pick<RunStep, 'path' | 'kind' | 'uses' | 'step_id'>) => string;
  event: (name: string) => string;
}

export function runNames(catalog: Catalog | undefined, definition: WorkflowDefinition | undefined): RunNames {
  return {
    caseNames: definition ? caseNamesOf(definition) : {},
    step: (row) => {
      if (!catalog) return row.step_id || row.uses || row.kind;
      // The row's own kind and type stand in for a step the pinned version does not have (yet).
      const own: WorkflowStep = row.uses ? { uses: row.uses } : { [row.kind]: {} };
      const step = (definition && stepAt(definition, row.path)) || own;
      return titleOf(catalog, step).title;
    },
    event: (name) => (catalog && eventOf(catalog, name)?.title) || name,
  };
}

const NamesContext = createContext<RunNames>(runNames(undefined, undefined));

export const useRunNames = () => useContext(NamesContext);

/** The names of one run's steps and events; the catalog and versions are cached, so this costs no request after the first. */
export function useRunNamesOf(run: { workflow_id: string; version: number } | undefined): RunNames {
  const catalog = useWorkflowCatalog().data;
  const definition = useWorkflowVersion(run?.workflow_id, run?.version).data?.definition;
  return useMemo(() => runNames(catalog, definition), [catalog, definition]);
}

export function RunNamesProvider({ names, children }: { names: RunNames; children: ReactNode }) {
  return <NamesContext value={names}>{children}</NamesContext>;
}

/** A case by the name its author gave it, "Case 2" only while the version is not at hand. */
export const armLabel = (arm: Pick<Arm, 'kind' | 'index'>, branchPath?: string, names?: CaseNames) =>
  arm.kind === 'else' ? 'Else' : arm.kind === 'case' ? ((branchPath && names?.[branchPath]?.[arm.index]) || `Case ${arm.index + 1}`) : `Lane ${arm.index + 1}`;

const everyone = (node: Node): Node[] => [node, ...node.rounds.flatMap((r) => r.steps.flatMap(everyone)), ...node.arms.flatMap((a) => a.steps.flatMap(everyone))];

/** The first step inside a container that failed, which is why the container shows as cancelled and not failed. */
export const failedInside = (node: Node): RunStep | undefined => everyone(node).find((n) => n !== node && n.step.state === 'failed')?.step;

/** An arm whose steps were all skipped was not taken. */
export const armNotTaken = (arm: Arm): boolean => arm.steps.length > 0 && arm.steps.every((n) => everyone(n).every((m) => m.step.state === 'skipped'));

/** What a step that ran an agent cost: the time it took, its tokens and which model answered. */
function UsageText({ usage }: { usage: StepUsage }) {
  const parts = [
    usage.duration_ms > 0 ? `took ${formatDuration(usage.duration_ms)}` : undefined,
    usage.tokens_used > 0 ? `${formatCount(usage.tokens_used)} tokens` : undefined,
    usage.model ? `model ${usage.model}` : undefined,
    usage.decision_model ? `decision model ${usage.decision_model}` : undefined,
  ].filter(Boolean);
  if (parts.length === 0) return null;
  return (
    <span className="oas:text-xs oas:text-muted-foreground" title={usageLine(usage) ?? undefined}>
      {parts.join(', ')}
    </span>
  );
}

function StepList({ nodes, repositoryId, dryRun, runId, ...props }: { nodes: readonly Node[]; repositoryId: string | null; dryRun: boolean; runId?: string } & React.ComponentProps<'ol'>) {
  return (
    <ol {...props}>
      {nodes.map((node) => (
        <StepLine key={`${node.step.path}|${node.step.iteration ?? ''}`} node={node} repositoryId={repositoryId} dryRun={dryRun} runId={runId} />
      ))}
    </ol>
  );
}

function previewHeading(preview: Preview, dryRun: boolean, draft: boolean): string {
  if (preview.kind === 'agent') return 'What it changed in its checkout';
  if (draft) return 'What it drafted';
  if (isSent(preview)) return dryRun ? 'What it would have sent' : 'What it sent';
  return dryRun || !preview.posted ? 'What it would have written' : 'What it wrote';
}

/** Why a running agent step is not working yet; nothing once its job runs. */
function jobText(job: RunStep['job']): string | undefined {
  if (job?.state === 'launching') return 'Starting its container.';
  if (job?.state !== 'queued') return undefined;
  if (job.attempt === 0) return 'Waiting for a free slot.';
  return `${job.error || 'Its last try did not finish.'} Try ${job.attempt + 1} starts when a slot is free.`;
}

/** One step with what it did. `bare` leaves out its rounds and arms, for a view that shows them elsewhere. */
export function StepLine({ node, repositoryId, dryRun, runId, bare = false }: { node: Node; repositoryId: string | null; dryRun: boolean; runId?: string; bare?: boolean }) {
  const { caseNames: names, step: title, event } = useRunNames();
  const label = (row: RunStep) => title(row);
  const { step } = node;
  const path = useAddonPath();
  // Only admins may read a repository's labels (and their colours) from the code host.
  const admin = useIsAdmin();
  const ended = step.state !== 'running' && step.state !== 'waiting' && step.state !== 'pending';
  const { name: forge } = useRepositoryWording(repositoryId);
  const waiting = step.state === 'waiting' && step.waits_for;
  const skipped = step.state === 'skipped';
  // An agent that changed no files has nothing to show here: its result is in the job log.
  const preview = step.preview?.kind === 'agent' && !step.preview.body && !step.preview.files?.length ? undefined : step.preview;
  const draft = !!step.job_id && !!preview && isDraft(preview, dryRun);
  const job = step.state === 'running' ? jobText(step.job) : undefined;
  return (
    <li className="oas:space-y-1.5 oas:py-2">
      <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-x-2 oas:gap-y-1">
        <StepStateBadge state={step.state} />
        <span className={skipped ? 'oas:text-sm oas:text-muted-foreground' : 'oas:text-sm oas:font-medium'}>{label(step)}</span>
        {step.step_id && step.step_id !== label(step) ? <InlineCode className="oas:text-xs oas:text-muted-foreground">{step.step_id}</InlineCode> : null}
        {step.kind === 'wait' ? <span className="oas:text-xs oas:text-muted-foreground">waits for an event</span> : null}
        {step.kind === 'delay' ? <span className="oas:text-xs oas:text-muted-foreground">pauses the run</span> : null}
        {step.kind === 'branch' && step.state === 'done' ? (
          <span className="oas:text-xs oas:text-muted-foreground">{step.outcome ? (step.outcome === 'else' ? 'Took the else arm' : `Took the case ${step.outcome.replaceAll('_', ' ')}`) : 'No case matched'}</span>
        ) : step.outcome && step.outcome !== 'done' ? (
          <span className="oas:text-xs oas:text-muted-foreground">Outcome: {step.outcome.replaceAll('_', ' ')}</span>
        ) : null}
        {step.attempt > 1 ? <span className="oas:text-xs oas:text-muted-foreground">Attempt {step.attempt}</span> : null}
        {step.job_id ? (
          <>
            {runId ? (
              <Link to={path('runs', runId, 'jobs', step.job_id)} className="oas:text-xs oas:underline oas:underline-offset-2">
                Details and log
                <span className="oas:sr-only"> of {label(step)}</span>
              </Link>
            ) : null}
            {ended && step.usage ? <UsageText usage={step.usage} /> : null}
          </>
        ) : null}
      </div>
      {step.state === 'cancelled' && failedInside(node) ? <p className="oas:text-sm oas:text-muted-foreground">Stopped because {label(failedInside(node)!)} inside it failed.</p> : null}
      {step.note && !(dryRun && preview && isDryRunNote(step.note)) ? <p className="oas:text-sm oas:text-muted-foreground">{step.note}</p> : null}
      {step.error ? <p className={skipped ? 'oas:text-sm oas:text-muted-foreground' : 'oas:text-sm oas:text-destructive'}>{step.error}</p> : null}
      {job ? <p className="oas:text-sm oas:text-muted-foreground">{job}</p> : null}
      {waiting && step.waits_for ? (
        <div className="oas:text-sm" aria-label={`What ${label(step)} waits for`}>
          <p>
            Waiting
            {step.deadline ? (
              <>
                {' '}
                until <time dateTime={new Date(step.deadline).toISOString()} title={formatTime(step.deadline)}>{formatTime(step.deadline)}</time>
                {' ('}
                {formatTimeout(step.waits_for.timeout)}
                {step.waits_for.on_timeout === 'continue' ? ', then it goes on' : ', then the run ends'})
              </>
            ) : null}{' '}
            for:
          </p>
          <ul className="oas:list-disc oas:pl-5 oas:text-muted-foreground">
            {describeCases(step.waits_for.cases, event).map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </div>
      ) : null}
      {step.kind === 'delay' && step.state === 'waiting' ? (
        <p className="oas:text-sm" aria-label={`How long ${label(step)} pauses`}>
          {step.deadline ? (
            <>
              Paused until <time dateTime={new Date(step.deadline).toISOString()} title={formatTime(step.deadline)}>{formatTime(step.deadline)}</time>, then the run goes on.
            </>
          ) : (
            'Paused.'
          )}
        </p>
      ) : null}
      {preview ? (
        <Collapsible defaultOpen className="oas:rounded-md oas:border">
          <CollapsibleTrigger className="oas:group oas:flex oas:w-full oas:items-center oas:justify-between oas:px-3 oas:py-2 oas:text-sm">
            <span>{previewHeading(preview, dryRun, draft)}</span>
            <ChevronDownIcon className="oas:size-4 oas:transition-transform oas:group-data-[state=open]:rotate-180" aria-hidden />
          </CollapsibleTrigger>
          <CollapsibleContent className="oas:border-t oas:p-3">
            <LabelsRepository value={admin ? repositoryId || undefined : undefined}>
              <JobPreview preview={preview} dryRun={dryRun} draft={draft} headingLevel={4} forge={forge} />
            </LabelsRepository>
          </CollapsibleContent>
        </Collapsible>
      ) : null}
      {/* The timeline lists every step, so the data starts folded there. */}
      <StepData row={step} name={label(step)} open={bare ? ['outputs', 'event'] : []} />
      {!bare && node.arms.length > 0 ? (
        <ol className="oas:ml-3 oas:space-y-2 oas:border-l oas:pl-4" aria-label={`Arms of ${label(step)}`}>
          {node.arms.map((arm) => (
            <li key={`${arm.kind}${arm.index}`}>
              <p className="oas:text-xs oas:font-medium oas:text-muted-foreground">{armLabel(arm, step.path, names)}
                {armNotTaken(arm) ? <span className="oas:font-normal"> (not taken)</span> : null}
              </p>
              <StepList nodes={arm.steps} repositoryId={repositoryId} dryRun={dryRun} runId={runId} className="oas:divide-y" />
            </li>
          ))}
        </ol>
      ) : null}
      {!bare && node.rounds.length > 0 ? (
        <ol className="oas:ml-3 oas:space-y-2 oas:border-l oas:pl-4" aria-label={`Rounds of ${label(step)}`}>
          {node.rounds.map((round) => (
            <li key={round.index}>
              <p className="oas:text-xs oas:font-medium oas:text-muted-foreground">
                Round {round.index + 1}
                {round.steps[0] ? <> · <RelativeTime value={round.steps[0].step.started_at} /></> : null}
              </p>
              <StepList nodes={round.steps} repositoryId={repositoryId} dryRun={dryRun} runId={runId} className="oas:divide-y" />
            </li>
          ))}
        </ol>
      ) : null}
    </li>
  );
}

/** The steps a run took so far, in order, with the rounds of a repeat nested under it. */
export function RunSteps({ steps, repositoryId, dryRun, runId, names }: { steps: RunStep[]; repositoryId: string | null; dryRun: boolean; runId?: string; names: RunNames }) {
  const { main, after } = buildTimeline(steps);
  return (
    <RunNamesProvider names={names}>
    <div className="oas:space-y-4">
      {main.length > 0 ? (
        <StepList nodes={main} repositoryId={repositoryId} dryRun={dryRun} runId={runId} aria-label="Steps" className="oas:divide-y" />
      ) : null}
      {after.length > 0 ? (
        <div>
          <p className="oas:text-sm oas:font-medium">After the run</p>
          <StepList nodes={after} repositoryId={repositoryId} dryRun={dryRun} runId={runId} aria-label="Steps after the run" className="oas:divide-y" />
        </div>
      ) : null}
    </div>
    </RunNamesProvider>
  );
}
