import type { Catalog, Connection, Integration, Repository, WorkflowDefinition } from '../api';
import { integrationKinds, isIntegrationInput } from '../designer/inspector/integration-input';
import { stepType } from '../designer/catalog';
import { listSteps, stepAt, updateStep } from '../designer/model';
import { setSetting, settingValue } from './settings';

/** A value a template cannot know and so leaves to the person creating the workflow. */
export interface Need {
  path: string;
  stepId: string;
  uses: string;
  /** The step's input that takes the value. */
  input: string;
  kind: 'integration' | 'repository';
  /** The input's format, which says which kinds of service fit. */
  format?: string;
  /** Set when the step reads the value from this setting, which is then what gets the choice. */
  setting?: string;
}

const SETTING = /^\{\{\s*settings\.([a-z][a-z0-9_]*)\s*\}\}$/;

/** Where a template names an integration or a repository, whatever it names: it is the creator's to choose, never preset. */
export function needsOf(definition: WorkflowDefinition, catalog: Catalog): Need[] {
  return listSteps(definition).flatMap(({ step, path }): Need[] => {
    const out: Need[] = [];
    const type = stepType(catalog, step);
    for (const input of type?.inputs ?? []) {
      const kind = isIntegrationInput(input) ? 'integration' : input.type === 'repository' ? 'repository' : undefined;
      const value = step.with?.[input.name];
      if (!type || !kind || typeof value !== 'string') continue;
      const setting = SETTING.exec(value)?.[1];
      // A template that is anything but a bare setting is the author's own wiring, not a placeholder.
      if (value.includes('{{') && !setting) continue;
      out.push({ path, stepId: step.id ?? path, uses: type.id, input: input.name, kind, format: input.format, setting });
    }
    return out;
  });
}

/** The choices for a need: integrations of a fitting kind by name, or repositories as `connection:owner/name`. */
export function choicesFor(need: Need, integrations: readonly Integration[], repositories: readonly Repository[], connections: readonly Connection[]): { value: string; label: string }[] {
  if (need.kind === 'integration') return integrations.filter((i) => integrationKinds(need.format).includes(i.kind)).map((i) => ({ value: i.name, label: `${i.name} (${i.kind})` }));
  return repositories.flatMap((r) => {
    const c = connections.find((x) => x.id === r.connection_id);
    return c ? [{ value: `${c.name}:${r.full_name}`, label: r.full_name }] : [];
  });
}

/** The definition with the chosen values written in. */
export function applyNeeds(definition: WorkflowDefinition, needs: readonly Need[], chosen: Readonly<Record<string, string>>): WorkflowDefinition {
  let out = definition;
  for (const n of needs) {
    const value = chosen[needKey(n)];
    if (value === undefined || value === '') continue;
    if (n.setting) {
      setSetting(out, n.setting, value);
      continue;
    }
    out = updateStep(out, n.path, (s) => ({ ...s, with: { ...s.with, [n.input]: value } })) ?? out;
  }
  return out;
}

export const needKey = (n: Need) => (n.setting ? `setting:${n.setting}` : `${n.path}:${n.input}`);

/** What the definition holds for a need now: the setting's value or the step's input. */
export function needValue(definition: WorkflowDefinition, need: Need): unknown {
  if (need.setting) return settingValue(definition, need.setting);
  return stepAt(definition, need.path)?.with?.[need.input];
}
