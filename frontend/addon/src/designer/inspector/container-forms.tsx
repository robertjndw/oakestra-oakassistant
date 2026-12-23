import { Button, ConfirmDialog, FieldError, Input, plural } from '@oakestra/ui';
import { ArrowDownIcon, ArrowUpIcon, PlusIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';

import type { BranchCase, Condition, ParallelLane, WorkflowStep } from '../../api/types';
import type { DataGroup } from '../data';
import { fieldProblem, type Placed, unclaimed } from '../problems';
import { ConditionEditor } from './condition-editor';
import { FieldRow } from './controls';

interface Props {
  step: WorkflowStep;
  onStep: (next: WorkflowStep, key?: string) => void;
  readOnly: boolean;
  data: readonly DataGroup[];
  placed: readonly Placed[] | undefined;
}

/** What is wrong with one case or lane beside its name and its condition, such as having no steps. */
function ListProblems({ placed, at }: { placed: readonly Placed[] | undefined; at: string }) {
  const own = unclaimed(placed, [`${at}.name`, `${at}.if`]);
  const text = fieldProblem(own, at);
  return text ? <FieldError>{text}</FieldError> : null;
}

const swap = <T,>(list: readonly T[], i: number, j: number): T[] => {
  const out = [...list];
  [out[i], out[j]] = [out[j]!, out[i]!];
  return out;
};

function RowActions({ index, count, readOnly, onMove, onRemove, name, keep }: { index: number; count: number; readOnly: boolean; onMove: (to: number) => void; onRemove: () => void; name: string; /** The fewest the server accepts, so the last ones cannot be removed. */ keep: number }) {
  if (readOnly) return null;
  return (
    <div className="oas:flex oas:gap-0.5">
      <Button type="button" variant="ghost" size="icon" disabled={index === 0} aria-label={`Move ${name} up`} onClick={() => onMove(index - 1)}>
        <ArrowUpIcon aria-hidden />
      </Button>
      <Button type="button" variant="ghost" size="icon" disabled={index === count - 1} aria-label={`Move ${name} down`} onClick={() => onMove(index + 1)}>
        <ArrowDownIcon aria-hidden />
      </Button>
      <Button type="button" variant="ghost" size="icon" disabled={count <= keep} aria-label={`Remove ${name}`} onClick={onRemove}>
        <Trash2Icon aria-hidden />
      </Button>
    </div>
  );
}

// Mirrors the server's MinLanes: a parallel needs two lanes to be one.
const MIN_LANES = 2;

const removedSteps = (n: number) => (n === 1 ? 'Its step is removed with it.' : `Its ${n} steps are removed with it.`);

function nameError(names: readonly string[], i: number): string | undefined {
  if (names[i]!.trim() === '') return 'Give it a name.';
  return names.indexOf(names[i]!) !== i ? 'Another one has this name.' : undefined;
}

/** Cases of a branch: a name, a condition and the steps that run, which are edited on the canvas. */
export function BranchForm({ step, onStep, readOnly, data, placed }: Props) {
  const cases = step.branch?.cases ?? [];
  const [removing, setRemoving] = useState<number>();
  // Text a person types passes a key, so a run of keystrokes is one undo step; adding, removing and moving do not.
  const write = (next: BranchCase[], key?: string) => onStep({ ...step, branch: { ...step.branch, cases: next } }, key);
  const names = cases.map((c) => c.name ?? '');
  return (
    <div className="oas:flex oas:flex-col oas:gap-3">
      {cases.map((c, i) => (
        <div key={i} role="group" aria-label={`Case ${c.name || i + 1}`} className="oas:flex oas:flex-col oas:gap-2 oas:rounded-lg oas:border oas:p-2">
          <div className="oas:flex oas:items-start oas:gap-1">
            <div className="oas:flex-1">
              <FieldRow label="Case name" htmlFor={`case-${i}`} error={nameError(names, i) ?? fieldProblem(placed, `branch.cases[${i}].name`)}>
                <Input id={`case-${i}`} value={c.name ?? ''} readOnly={readOnly} onChange={(e) => write(cases.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)), `case:${i}:name`)} />
              </FieldRow>
            </div>
            <RowActions
              index={i}
              count={cases.length}
              readOnly={readOnly}
              name={`case ${c.name || i + 1}`}
              keep={1}
              onMove={(to) => write(swap(cases, i, to))}
              onRemove={() => ((c.steps ?? []).length > 0 ? setRemoving(i) : write(cases.filter((_x, j) => j !== i)))}
            />
          </div>
          <ConditionEditor
            label="Condition of this case"
            addLabel="Add a condition"
            value={c.if}
            readOnly={readOnly}
            data={data}
            error={fieldProblem(placed, `branch.cases[${i}].if`)}
            onChange={(next: Condition | undefined) =>
              write(
                cases.map((x, j) => {
                  if (j !== i) return x;
                  const { if: _old, ...rest } = x;
                  return next === undefined ? rest : { ...rest, if: next };
                }),
                `case-if:${i}`,
              )
            }
          />
          <p className="oas:text-xs oas:text-muted-foreground">{(c.steps ?? []).length === 0 ? 'No steps yet. Add them on the canvas.' : `${plural(c.steps.length, 'step')}.`}</p>
          <ListProblems placed={placed} at={`branch.cases[${i}]`} />
        </div>
      ))}
      {readOnly ? null : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="oas:self-start"
          onClick={() => {
            let n = cases.length + 1;
            while (names.includes(`case_${n}`)) n++;
            write([...cases, { name: `case_${n}`, if: { field: '', is: '' }, steps: [] }]);
          }}
        >
          <PlusIcon aria-hidden /> Add a case
        </Button>
      )}
      <p className="oas:text-xs oas:text-muted-foreground">The first case whose condition holds runs. If none does, the else steps run.</p>
      <ConfirmDialog
        open={removing !== undefined}
        onOpenChange={(open) => !open && setRemoving(undefined)}
        title="Remove this case?"
        description={`${removedSteps(cases[removing ?? 0]?.steps?.length ?? 0)} You can undo this.`}
        confirmLabel="Remove"
        destructive
        onConfirm={() => {
          if (removing !== undefined) write(cases.filter((_x, j) => j !== removing));
          setRemoving(undefined);
        }}
      />
    </div>
  );
}

/** Lanes of a parallel block: names and order; the steps are edited on the canvas. */
export function ParallelForm({ step, onStep, readOnly, placed }: Omit<Props, 'data'>) {
  const lanes = step.parallel?.lanes ?? [];
  const [removing, setRemoving] = useState<number>();
  const write = (next: ParallelLane[], key?: string) => onStep({ ...step, parallel: { ...step.parallel, lanes: next } }, key);
  const names = lanes.map((l) => l.name ?? '');
  return (
    <div className="oas:flex oas:flex-col oas:gap-3">
      {lanes.map((l, i) => (
        <div key={i} role="group" aria-label={`Lane ${l.name || i + 1}`} className="oas:flex oas:items-start oas:gap-1">
          <div className="oas:flex-1">
            <FieldRow label="Lane name" htmlFor={`lane-${i}`} error={nameError(names, i) ?? fieldProblem(placed, `parallel.lanes[${i}].name`)}>
              <Input id={`lane-${i}`} value={l.name ?? ''} readOnly={readOnly} onChange={(e) => write(lanes.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)), `lane:${i}:name`)} />
            </FieldRow>
            <ListProblems placed={placed} at={`parallel.lanes[${i}]`} />
          </div>
          <RowActions
            index={i}
            count={lanes.length}
            readOnly={readOnly}
            name={`lane ${l.name || i + 1}`}
            keep={MIN_LANES}
            onMove={(to) => write(swap(lanes, i, to))}
            onRemove={() => ((l.steps ?? []).length > 0 ? setRemoving(i) : write(lanes.filter((_x, j) => j !== i)))}
          />
        </div>
      ))}
      {readOnly ? null : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="oas:self-start"
          onClick={() => {
            let n = lanes.length + 1;
            while (names.includes(`lane_${n}`)) n++;
            write([...lanes, { name: `lane_${n}`, steps: [] }]);
          }}
        >
          <PlusIcon aria-hidden /> Add a lane
        </Button>
      )}
      <p className="oas:text-xs oas:text-muted-foreground">The run goes on when every lane has finished. A lane cannot read the steps of another lane.</p>
      <ConfirmDialog
        open={removing !== undefined}
        onOpenChange={(open) => !open && setRemoving(undefined)}
        title="Remove this lane?"
        description={`${removedSteps(lanes[removing ?? 0]?.steps?.length ?? 0)} You can undo this.`}
        confirmLabel="Remove"
        destructive
        onConfirm={() => {
          if (removing !== undefined) write(lanes.filter((_x, j) => j !== removing));
          setRemoving(undefined);
        }}
      />
    </div>
  );
}
