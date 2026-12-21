import { useState } from 'react';

import type { CatalogInput, CatalogStep, Json, WorkflowStep } from '../../api/types';
import type { DataGroup } from '../data';
import { fieldProblem, type Placed } from '../problems';
import { ReadOnlyValue } from './controls';
import { InputControl } from './input-control';
import { PromptInput } from './prompt-input';
import { settingOf } from './setting-bound';
import { WorkflowCallInputs } from './workflow-call-input';

const NEEDS_WORKSPACE = ['repository', 'tools', 'context'];

/**
 * The order inputs are shown in: an agent's prompt first, then what is required, then what is set;
 * the rest goes under "More options".
 */
function arrangeInputs(type: CatalogStep, withValues: Record<string, Json>): { prompt?: CatalogInput; main: CatalogInput[]; more: CatalogInput[] } {
  const prompt = type.kind === 'agent' ? type.inputs.find((i) => i.name === 'prompt') : undefined;
  const rest = type.inputs.filter((i) => i !== prompt);
  const required = rest.filter((i) => i.required);
  const set = rest.filter((i) => !i.required && withValues[i.name] !== undefined);
  const more = rest.filter((i) => !i.required && withValues[i.name] === undefined);
  return { prompt, main: [...required, ...set], more };
}

/** One control per input the catalog lists for the step type; inputs it does not list are shown as they are. */
export function InputsForm({
  type,
  step,
  onWith,
  readOnly,
  placed,
  data,
}: {
  type: CatalogStep;
  step: WorkflowStep;
  onWith: (next: Record<string, Json> | undefined) => void;
  readOnly: boolean;
  placed: readonly Placed[] | undefined;
  data: readonly DataGroup[];
}) {
  const withValues = step.with ?? {};
  // Kept for as long as the form is open, so an input does not jump out of view the moment it is set or cleared.
  const [order] = useState(() => arrangeInputs(type, withValues));
  const known = new Set(type.inputs.map((i) => i.name));
  const set = (name: string, value: Json | undefined) => {
    const { [name]: _old, ...rest } = withValues;
    const next = value === undefined ? rest : { ...withValues, [name]: value };
    onWith(Object.keys(next).length === 0 ? undefined : next);
  };
  // With no workspace nothing is checked out, so these inputs mean nothing and the server refuses them.
  const noWorkspace = type.kind === 'agent' && withValues.workspace === 'none';
  const idPrefix = `input-${step.id ?? 'step'}`;
  const control = (input: CatalogInput) => {
    if (noWorkspace && NEEDS_WORKSPACE.includes(input.name)) {
      return withValues[input.name] !== undefined ? (
        <ReadOnlyValue key={input.name} label={input.name} value={withValues[input.name]} why="This does not apply without a workspace and the server refuses it. Remove it in the YAML view." />
      ) : null;
    }
    return (
      <InputControl
        key={input.name}
        idPrefix={idPrefix}
        uses={step.uses}
        input={input}
        value={withValues[input.name]}
        readOnly={readOnly}
        data={data}
        error={fieldProblem(placed, `with.${input.name}`)}
        onChange={(v) => set(input.name, v)}
      />
    );
  };
  // A setting-bound target or inputs keep the generic controls, which know how to show a setting.
  const callForm = step.uses === 'workflow.call' && settingOf(withValues.workflow) === undefined && settingOf(withValues.inputs) === undefined;
  const prompt = order.prompt;
  const moreHasProblem = order.more.some((i) => fieldProblem(placed, `with.${i.name}`) !== undefined);
  const moreShown = order.more.filter((i) => !(callForm && i.name === 'inputs')).filter((i) => !(noWorkspace && NEEDS_WORKSPACE.includes(i.name) && withValues[i.name] === undefined));
  return (
    <div className="oas:flex oas:flex-col oas:gap-4">
      {noWorkspace ? <p className="oas:text-sm oas:text-muted-foreground">Without a workspace the model works on the prompt alone, so it checks out no repository and has no tools or context.</p> : null}
      {prompt ? (
        settingOf(withValues.prompt) !== undefined ? (
          control(prompt)
        ) : (
          <PromptInput id={`${idPrefix}-prompt`} input={prompt} value={withValues.prompt} readOnly={readOnly} data={data} error={fieldProblem(placed, 'with.prompt')} onChange={(v) => set('prompt', v)} />
        )
      ) : null}
      {callForm ? (
        <WorkflowCallInputs fallback={type.inputs.map(control)} idPrefix={idPrefix} withValues={withValues} onSet={set} readOnly={readOnly} placed={placed} data={data} />
      ) : (
        order.main.map(control)
      )}
      {moreShown.length > 0 ? (
        <details open={moreHasProblem ? true : undefined} className="oas:flex oas:flex-col oas:gap-4">
          <summary className="oas:cursor-pointer oas:text-sm oas:font-medium">More options ({moreShown.length})</summary>
          <div className="oas:mt-3 oas:flex oas:flex-col oas:gap-4">{moreShown.map(control)}</div>
        </details>
      ) : null}
      {Object.entries(withValues)
        .filter(([k]) => !known.has(k))
        .map(([k, v]) => (
          <ReadOnlyValue key={k} label={k} value={v} why="The step type does not list this input. It is kept; change it in the YAML view." />
        ))}
    </div>
  );
}
