import type { WorkflowDefinition, WorkflowTemplate } from '../api/types';
import { repositoryOf } from '../designer/model';
import { readSettings, setSetting } from './settings';

/** `name`, or `name (2)`, `name (3)` ... the first the other workflows do not use, whatever the case: the backend compares names without it. */
export function uniqueName(name: string, taken: readonly string[]): string {
  const used = new Set(taken.map((t) => t.toLowerCase()));
  if (!used.has(name.toLowerCase())) return name;
  for (let n = 2; ; n++) if (!used.has(`${name} (${n})`.toLowerCase())) return `${name} (${n})`;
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

const ITEMLESS_EVENTS = new Set(['webhook.received', 'schedule.due', 'manual.started']);

/** Whether every trigger of a definition is about no issue or pull request. */
export const startsWithoutItem = (definition: WorkflowDefinition): boolean =>
  definition.triggers.length > 0 && definition.triggers.every((t) => !repositoryOf(t) && t.event !== undefined && ITEMLESS_EVENTS.has(t.event));

/** Whether a definition listens to repositories, so it needs an account and at least one repository to run. */
export const listensToRepositories = (definition: WorkflowDefinition): boolean => definition.triggers.some((t) => repositoryOf(t) !== undefined);

/** What a blank workflow starts as: no trigger and no steps, only the places to add them. */
export const blankDefinition = (): WorkflowDefinition => ({ name: 'New workflow', description: '', triggers: [], steps: [] });

/**
 * The unsaved draft `workflows/new?template=<id>` opens: the template's definition (or a blank one for
 * `blank`) under a name the other workflows do not use, with a triage's enrichment workflow pointing at
 * one that exists. Undefined for a template the server does not have.
 */
export function draftOf(templates: readonly WorkflowTemplate[], taken: readonly string[], id: string, blank = 'blank'): WorkflowDefinition | undefined {
  const template = templates.find((t) => t.id === id);
  if (!template && id !== blank) return undefined;
  const definition = template ? structuredClone(template.definition) : blankDefinition();
  definition.name = uniqueName(template?.name ?? definition.name, taken);
  linkEnrichment(definition, new Map(), taken);
  return definition;
}
