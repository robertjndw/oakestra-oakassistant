import { OptionSelect } from '@oakestra/ui';
import { useMemo, useState } from 'react';

import { type RunStep, useWorkflowCatalog, useWorkflowVersion } from '../api';
import type { Catalog, WorkflowDefinition } from '../api/types';
import Canvas from '../designer/canvas';
import { DesignerProvider, type DesignerActions } from '../designer/context';
import { SwitchedOffToggle } from '../designer/switched-off';
import { hiddenSteps, layoutDefinition } from '../designer/layout';
import { formatPath, listSteps, parsePath } from '../designer/model';
import { mapProblems } from '../designer/problems';
import type { RunOverlay } from '../designer/run-overlay';
import { stateText } from '../designer/run-overlay';
import { stepValues } from '../designer/samples';
import { type Node, StepLine } from './run-steps';
import { BackendErrorAlert } from './backend-error';
import { Skeleton } from '@oakestra/ui';

const NO_ACTIONS: DesignerActions = {
  select: () => undefined,
  add: () => undefined,
  drop: () => undefined,
  describe: () => '',
  change: () => undefined,
};

/** The rounds of the repeats a step sits in, outermost first, as the part of a row's iteration they make up. */
function enclosingRepeats(path: string): string[] {
  const segs = parsePath(path) ?? [];
  const out: string[] = [];
  segs.forEach((seg, i) => {
    if (seg === 'repeat' && segs[i + 1] === 'steps' && typeof segs[i + 2] === 'number') out.push(formatPath(segs.slice(0, i)));
  });
  return out;
}

const rowKey = (path: string, iteration: string) => `${path}|${iteration}`;

/**
 * The run as the designer's canvas, read-only, over the version the run pinned. A repeat has one
 * row per round, so each repeat gets a chooser for the round shown (the last by default) and the
 * canvas, the details beside it and the aria names all follow it.
 */
export function RunDiagramView({ definition, catalog, steps, repositoryId, dryRun, runId }: { definition: WorkflowDefinition; catalog: Catalog; steps: RunStep[]; repositoryId: string | null; dryRun: boolean; runId?: string }) {
  const [selected, setSelected] = useState<string>();
  const [chosen, setChosen] = useState<Record<string, number>>({});
  const [showOff, setShowOff] = useState(false);
  const problems = useMemo(() => mapProblems(definition, []), [definition]);
  const offCount = useMemo(() => hiddenSteps(definition).size, [definition]);
  const layout = useMemo(() => layoutDefinition(definition, { hidden: showOff ? new Set() : hiddenSteps(definition, { selected }) }), [definition, showOff, selected]);
  const samples = useMemo(() => ({ label: 'run shown', values: stepValues(steps) }), [steps]);
  const rows = useMemo(() => new Map(steps.map((s) => [rowKey(s.path, s.iteration ?? ''), s])), [steps]);

  /** How many rounds the repeat at `repeat` ran, inside the rounds of its containers named by `outer`. */
  const roundsIn = (repeat: string, outer: string) => {
    const prefix = `${repeat}.repeat.steps[`;
    const depth = outer === '' ? 0 : outer.split('.').length;
    let most = -1;
    for (const s of steps) {
      if (!s.path.startsWith(prefix)) continue;
      const parts = (s.iteration ?? '').split('.');
      if (parts.length <= depth || parts.slice(0, depth).join('.') !== outer) continue;
      most = Math.max(most, Number(parts[depth]) || 0);
    }
    return most + 1;
  };

  /** The iteration of a row at `path`: the round shown of each repeat it sits in. */
  const iterationOf = (path: string): string => {
    let iteration = '';
    for (const repeat of enclosingRepeats(path)) {
      const rounds = roundsIn(repeat, iteration);
      const round = Math.min(chosen[rowKey(repeat, iteration)] ?? rounds - 1, rounds - 1);
      iteration = iteration === '' ? String(Math.max(round, 0)) : `${iteration}.${Math.max(round, 0)}`;
    }
    return iteration;
  };

  const run: RunOverlay = {
    rowOf: (path) => rows.get(rowKey(path, iterationOf(path))),
    roundsOf: (path) => roundsIn(path, iterationOf(path)),
  };

  const choosers = listSteps(definition).flatMap(({ step, path }) => {
    if (!step.repeat) return [];
    const outer = iterationOf(path);
    const count = roundsIn(path, outer);
    return count > 1 ? [{ path, outer, count, label: step.id ?? path }] : [];
  });

  const row = selected ? run.rowOf(selected) : undefined;
  const node: Node | undefined = row ? { step: row, rounds: [], arms: [] } : undefined;
  const actions: DesignerActions = { ...NO_ACTIONS, select: setSelected };

  return (
    <DesignerProvider value={{ def: definition, catalog, problems, selected, readOnly: true, actions, run, samples }}>
      <div className="oas:grid oas:gap-4 oas:lg:grid-cols-[minmax(0,1fr)_22rem]">
        <div className="oas:flex oas:min-w-0 oas:flex-col oas:gap-2">
          {offCount > 0 ? (
            <div role="toolbar" aria-label="Diagram" className="oas:flex">
              <SwitchedOffToggle count={offCount} shown={showOff} onChange={setShowOff} />
            </div>
          ) : null}
          <div role="region" aria-label="Run diagram" className="oas:h-[34rem] oas:min-w-0 oas:rounded-lg oas:border">
            <Canvas layout={layout} />
          </div>
        </div>
        <aside aria-label="Step details" className="oas:flex oas:min-w-0 oas:flex-col oas:gap-4">
          {choosers.length > 0 ? (
            <div role="group" aria-label="Rounds shown" className="oas:flex oas:flex-col oas:gap-2">
              {choosers.map((c) => {
                const shown = Math.min(chosen[rowKey(c.path, c.outer)] ?? c.count - 1, c.count - 1);
                return (
                  <label key={`${c.path}|${c.outer}`} className="oas:flex oas:items-center oas:justify-between oas:gap-2 oas:text-sm">
                    <span>Round of {c.label}</span>
                    <OptionSelect
                      aria-label={`Round of ${c.label}`}
                      value={String(shown)}
                      options={Array.from({ length: c.count }, (_x, i) => ({ value: String(i), label: `Round ${i + 1} of ${c.count}` }))}
                      onValueChange={(v) => setChosen((prev) => ({ ...prev, [rowKey(c.path, c.outer)]: Number(v) }))}
                      className="oas:w-44"
                    />
                  </label>
                );
              })}
            </div>
          ) : null}
          {node ? (
            <ol aria-label="Selected step">
              <StepLine node={node} repositoryId={repositoryId} dryRun={dryRun} runId={runId} bare />
            </ol>
          ) : selected && /^(steps|finally)\[/.test(selected) ? (
            <p className="oas:text-sm oas:text-muted-foreground">{stateText(undefined)}: this step did not run in the round shown.</p>
          ) : (
            <p className="oas:text-sm oas:text-muted-foreground">Select a step to see what it did.</p>
          )}
        </aside>
      </div>
    </DesignerProvider>
  );
}

/** Loads what the diagram needs: the workflow version the run pinned and the catalog that names its steps. */
export default function RunDiagram({ workflowId, version, steps, repositoryId, dryRun, runId }: { workflowId: string; version: number; steps: RunStep[]; repositoryId: string | null; dryRun: boolean; runId?: string }) {
  const pinned = useWorkflowVersion(workflowId, version);
  const catalog = useWorkflowCatalog();
  if (pinned.isError) return <BackendErrorAlert title="Could not load the version this run used" error={pinned.error} />;
  if (catalog.isError) return <BackendErrorAlert title="Could not load the list of blocks" error={catalog.error} />;
  if (!pinned.data || !catalog.data) return <Skeleton className="oas:h-[34rem] oas:w-full" />;
  return <RunDiagramView definition={pinned.data.definition} catalog={catalog.data} steps={steps} repositoryId={repositoryId} dryRun={dryRun} runId={runId} />;
}
