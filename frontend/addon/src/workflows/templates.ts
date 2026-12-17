import type { WorkflowDefinition, WorkflowTemplate } from '../api/types';
import { readSettings, setSetting } from './settings';

/** `name`, or `name (2)`, `name (3)` ... the first the other workflows do not use, whatever the case: the backend compares names without it. */
export function uniqueName(name: string, taken: readonly string[]): string {
  const used = new Set(taken.map((t) => t.toLowerCase()));
  if (!used.has(name.toLowerCase())) return name;
  for (let n = 2; ; n++) if (!used.has(`${name} (${n})`.toLowerCase())) return `${name} (${n})`;
}

export interface Planned {
  template: WorkflowTemplate;
  name: string;
  definition: WorkflowDefinition;
}

/** The setting that names the workflow a triage starts on the bugs it finds. */
const ENRICHMENT = 'enrichment_workflow';

/**
 * Makes the triage's `enrichment_workflow` name a workflow that will exist. It holds the enrichment
 * template's name; where that workflow is created under another name it takes that name, and where
 * it is neither created nor already there it is emptied, which starts none. `created` maps a
 * template's name to the name its workflow gets; `existing` are the names of the workflows that are
 * there already.
 */
export function linkEnrichment(definition: WorkflowDefinition, created: ReadonlyMap<string, string>, existing: readonly string[]): void {
  const setting = readSettings(definition).find((s) => s.name === ENRICHMENT);
  if (!setting || typeof setting.value !== 'string' || setting.value === '') return;
  const target = created.get(setting.value);
  if (target !== undefined) setSetting(definition, ENRICHMENT, target);
  else if (!existing.some((n) => n.toLowerCase() === (setting.value as string).toLowerCase())) setSetting(definition, ENRICHMENT, '');
}

/**
 * The definitions to create for `templates` on `repositories`: each with a name nobody uses (the other
 * ones of this batch count), its `repositories` set and its settings as the template has them, except
 * that a triage's enrichment workflow is made to fit the names (see `linkEnrichment`).
 */
export function planTemplates(templates: readonly WorkflowTemplate[], taken: readonly string[], repositories: string[]): Planned[] {
  const names = [...taken];
  const chosen = new Map<string, string>();
  const planned = templates.map((template) => {
    const name = uniqueName(template.name, names);
    names.push(name);
    chosen.set(template.name, name);
    return { template, name };
  });
  return planned.map(({ template, name }) => {
    const definition = structuredClone(template.definition);
    definition.name = name;
    definition.repositories = [...repositories];
    linkEnrichment(definition, chosen, taken);
    return { template, name, definition };
  });
}

const ITEMLESS_EVENTS = new Set(['webhook.received', 'schedule.due', 'manual.started']);

/** Whether every trigger of a definition is about no issue or pull request. */
export const startsWithoutItem = (definition: WorkflowDefinition): boolean =>
  definition.triggers.length > 0 && definition.triggers.every((t) => t.event !== undefined && ITEMLESS_EVENTS.has(t.event));
