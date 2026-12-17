import type { CatalogStep, Json, WorkflowStep } from '../../api/types';
import type { Reference } from '../catalog';
import { fieldProblem, type Placed } from '../problems';
import { ReadOnlyValue } from './controls';
import { InputControl } from './input-control';

const NEEDS_WORKSPACE = ['repository', 'tools', 'context'];

/** One control per input the catalog lists for the step type; inputs it does not list are shown as they are. */
export function InputsForm({
  type,
  step,
  onWith,
  readOnly,
  placed,
  references,
}: {
  type: CatalogStep;
  step: WorkflowStep;
  onWith: (next: Record<string, Json> | undefined) => void;
  readOnly: boolean;
  placed: readonly Placed[] | undefined;
  references: readonly Reference[];
}) {
  const withValues = step.with ?? {};
  const known = new Set(type.inputs.map((i) => i.name));
  const set = (name: string, value: Json | undefined) => {
    const { [name]: _old, ...rest } = withValues;
    const next = value === undefined ? rest : { ...withValues, [name]: value };
    onWith(Object.keys(next).length === 0 ? undefined : next);
  };
  // With no workspace nothing is checked out, so these inputs mean nothing and the server refuses them.
  const noWorkspace = type.kind === 'agent' && withValues.workspace === 'none';
  const needsRepository = (name: string) => noWorkspace && NEEDS_WORKSPACE.includes(name);
  return (
    <div className="oas:flex oas:flex-col oas:gap-4">
      {noWorkspace ? <p className="oas:text-sm oas:text-muted-foreground">Without a workspace the model works on the prompt alone, so it checks out no repository and has no tools or context.</p> : null}
      {type.inputs.map((input) =>
        needsRepository(input.name) ? (
          withValues[input.name] !== undefined ? (
            <ReadOnlyValue key={input.name} label={input.name} value={withValues[input.name]} why="This does not apply without a workspace and the server refuses it. Remove it in the YAML view." />
          ) : null
        ) : (
        <InputControl
          key={input.name}
          idPrefix={`input-${step.id ?? 'step'}`}
          uses={step.uses}
          input={input}
          value={withValues[input.name]}
          readOnly={readOnly}
          references={references}
          error={fieldProblem(placed, `with.${input.name}`)}
          onChange={(v) => set(input.name, v)}
        />
        ),
      )}
      {Object.entries(withValues)
        .filter(([k]) => !known.has(k))
        .map(([k, v]) => (
          <ReadOnlyValue key={k} label={k} value={v} why="The step type does not list this input. It is kept; change it in the YAML view." />
        ))}
    </div>
  );
}
