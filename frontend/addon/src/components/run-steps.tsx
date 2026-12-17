import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Collapsible, CollapsibleContent, CollapsibleTrigger, InlineCode, RelativeTime } from '@oakestra/ui';
import { ChevronDownIcon } from 'lucide-react';
import { Link } from 'react-router';

import type { RunStep } from '../api';
import { describeCases, formatTime, formatTimeout, StepStateBadge } from '../lib';
import { useRepositoryWording } from '../platforms/wording';
import { JobPreview } from './job-preview';
import { LabelsRepository } from './label-picker';

/** One round of a repeat: the steps it ran. */
interface Round {
  index: number;
  steps: Node[];
}

export interface Node {
  step: RunStep;
  rounds: Round[];
}

const REPEAT_CHILD = /^(.*)\.repeat\.steps\[(\d+)\]$/;
const LAST = /\[(\d+)\]$/;

const indexOf = (path: string) => Number(LAST.exec(path)?.[1] ?? 0);
const roundOf = (iteration: string | undefined) => {
  const parts = (iteration ?? '').split('.');
  return { round: Number(parts.at(-1) ?? 0) || 0, parent: parts.slice(0, -1).join('.') };
};

/**
 * Nests the flat list of step rows: a step inside a repeat has the path of the repeat plus
 * `.repeat.steps[i]` and, in `iteration`, the round it ran in (`2`, or `1.0` inside a repeat that
 * is itself in round 1). The main steps and the finally steps come apart.
 */
export function buildTimeline(steps: RunStep[]): { main: Node[]; after: Node[] } {
  const nodes = new Map<string, Node>();
  const key = (path: string, iteration: string | undefined) => `${path}|${iteration ?? ''}`;
  for (const step of steps) nodes.set(key(step.path, step.iteration), { step, rounds: [] });

  const top: Node[] = [];
  for (const step of steps) {
    const node = nodes.get(key(step.path, step.iteration)) as Node;
    const child = REPEAT_CHILD.exec(step.path);
    if (!child) {
      top.push(node);
      continue;
    }
    const { round, parent } = roundOf(step.iteration);
    const holder = nodes.get(key(child[1] ?? '', parent));
    // A child whose repeat row is missing still shows, at the top, rather than vanishing.
    if (!holder) {
      top.push(node);
      continue;
    }
    let found = holder.rounds.find((r) => r.index === round);
    if (!found) {
      found = { index: round, steps: [] };
      holder.rounds.push(found);
    }
    found.steps.push(node);
  }
  const order = (a: Node, b: Node) => indexOf(a.step.path) - indexOf(b.step.path) || a.step.started_at - b.step.started_at;
  const sortInner = (list: Node[]) => {
    list.sort(order);
    for (const n of list) {
      n.rounds.sort((a, b) => a.index - b.index);
      for (const r of n.rounds) sortInner(r.steps);
    }
  };
  sortInner(top);
  return { main: top.filter((n) => !n.step.path.startsWith('finally')), after: top.filter((n) => n.step.path.startsWith('finally')) };
}

/** What the backend writes on a step that settings switched off. */
export const SWITCHED_OFF = "It is switched off in the workflow's settings.";

const isSwitchedOff = (node: Node) => node.step.state === 'skipped' && node.step.error === SWITCHED_OFF && node.rounds.length === 0;

export type Entry = Node | { switchedOff: Node[] };

/**
 * The nodes in order, with each run of two or more steps that settings switched off folded into one
 * entry, so a template with many optional steps does not fill the timeline with lines saying nothing.
 */
export function foldSwitchedOff(nodes: readonly Node[]): Entry[] {
  const out: Entry[] = [];
  let run: Node[] = [];
  const flush = () => {
    if (run.length === 1 && run[0]) out.push(run[0]);
    else if (run.length > 1) out.push({ switchedOff: run });
    run = [];
  };
  for (const node of nodes) {
    if (isSwitchedOff(node)) run.push(node);
    else {
      flush();
      out.push(node);
    }
  }
  flush();
  return out;
}

const label = (step: RunStep) => step.step_id || step.uses || step.kind;

function StepList({ nodes, repositoryId, dryRun, ...props }: { nodes: readonly Node[]; repositoryId: string; dryRun: boolean } & React.ComponentProps<'ol'>) {
  return (
    <ol {...props}>
      {foldSwitchedOff(nodes).map((entry) =>
        'switchedOff' in entry ? (
          <li key={entry.switchedOff.map((n) => n.step.path).join('|')} className="oas:py-2 oas:text-sm oas:text-muted-foreground">
            {entry.switchedOff.length} steps are switched off in the workflow&apos;s settings: {entry.switchedOff.map((n) => label(n.step)).join(', ')}.
          </li>
        ) : (
          <StepLine key={`${entry.step.path}|${entry.step.iteration ?? ''}`} node={entry} repositoryId={repositoryId} dryRun={dryRun} />
        ),
      )}
    </ol>
  );
}

function StepLine({ node, repositoryId, dryRun }: { node: Node; repositoryId: string; dryRun: boolean }) {
  const { step } = node;
  const path = useAddonPath();
  const { name: forge } = useRepositoryWording(repositoryId);
  const waiting = step.state === 'waiting' && step.waits_for;
  const skipped = step.state === 'skipped';
  const preview = step.preview;
  return (
    <li className="oas:space-y-1.5 oas:py-2">
      <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-x-2 oas:gap-y-1">
        <StepStateBadge state={step.state} />
        <span className={skipped ? 'oas:text-sm oas:text-muted-foreground' : 'oas:text-sm oas:font-medium'}>{label(step)}</span>
        {step.uses && step.step_id && step.uses !== step.step_id ? <InlineCode>{step.uses}</InlineCode> : null}
        {step.kind === 'wait' ? <span className="oas:text-xs oas:text-muted-foreground">waits for an event</span> : null}
        {step.outcome && step.outcome !== 'done' ? <span className="oas:text-xs oas:text-muted-foreground">Outcome: {step.outcome.replaceAll('_', ' ')}</span> : null}
        {step.attempt > 1 ? <span className="oas:text-xs oas:text-muted-foreground">Attempt {step.attempt}</span> : null}
        {step.job_id ? (
          <Link to={path('jobs', step.job_id)} className="oas:text-xs oas:underline oas:underline-offset-2">
            Job log
          </Link>
        ) : null}
      </div>
      {step.note ? <p className="oas:text-sm oas:text-muted-foreground">{step.note}</p> : null}
      {step.error ? <p className={skipped ? 'oas:text-sm oas:text-muted-foreground' : 'oas:text-sm oas:text-destructive'}>{step.error}</p> : null}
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
            {describeCases(step.waits_for.cases).map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </div>
      ) : null}
      {preview ? (
        <Collapsible defaultOpen className="oas:rounded-md oas:border">
          <CollapsibleTrigger className="oas:group oas:flex oas:w-full oas:items-center oas:justify-between oas:px-3 oas:py-2 oas:text-sm">
            <span>{dryRun || !preview.posted ? 'What it would have written' : 'What it wrote'}</span>
            <ChevronDownIcon className="oas:size-4 oas:transition-transform oas:group-data-[state=open]:rotate-180" aria-hidden />
          </CollapsibleTrigger>
          <CollapsibleContent className="oas:border-t oas:p-3">
            <LabelsRepository value={repositoryId}>
              <JobPreview preview={preview} dryRun={dryRun} headingLevel={4} forge={forge} />
            </LabelsRepository>
          </CollapsibleContent>
        </Collapsible>
      ) : null}
      {node.rounds.length > 0 ? (
        <ol className="oas:ml-3 oas:space-y-2 oas:border-l oas:pl-4" aria-label={`Rounds of ${label(step)}`}>
          {node.rounds.map((round) => (
            <li key={round.index}>
              <p className="oas:text-xs oas:font-medium oas:text-muted-foreground">
                Round {round.index + 1}
                {round.steps[0] ? <> · <RelativeTime value={round.steps[0].step.started_at} /></> : null}
              </p>
              <StepList nodes={round.steps} repositoryId={repositoryId} dryRun={dryRun} className="oas:divide-y" />
            </li>
          ))}
        </ol>
      ) : null}
    </li>
  );
}

/** The steps a run took so far, in order, with the rounds of a repeat nested under it. */
export function RunSteps({ steps, repositoryId, dryRun }: { steps: RunStep[]; repositoryId: string; dryRun: boolean }) {
  const { main, after } = buildTimeline(steps);
  return (
    <div className="oas:space-y-4">
      {main.length > 0 ? (
        <StepList nodes={main} repositoryId={repositoryId} dryRun={dryRun} aria-label="Steps" className="oas:divide-y" />
      ) : null}
      {after.length > 0 ? (
        <div>
          <p className="oas:text-sm oas:font-medium">After the run</p>
          <StepList nodes={after} repositoryId={repositoryId} dryRun={dryRun} aria-label="Steps after the run" className="oas:divide-y" />
        </div>
      ) : null}
    </div>
  );
}
