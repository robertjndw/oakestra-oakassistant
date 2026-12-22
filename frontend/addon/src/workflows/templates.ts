import type { WorkflowDefinition, WorkflowTemplate } from '../api/types';
import { repositoryOf } from '../designer/model';

/** `name`, or `name (2)`, `name (3)` ... the first the other workflows do not use, whatever the case: the backend compares names without it. */
export function uniqueName(name: string, taken: readonly string[]): string {
  const used = new Set(taken.map((t) => t.toLowerCase()));
  if (!used.has(name.toLowerCase())) return name;
  for (let n = 2; ; n++) if (!used.has(`${name} (${n})`.toLowerCase())) return `${name} (${n})`;
}

/** Whether a definition listens to repositories, so it needs an account and at least one repository to run. */
export const listensToRepositories = (definition: WorkflowDefinition): boolean => definition.triggers.some((t) => repositoryOf(t) !== undefined);

/** Why a workflow cannot be switched on: the server refuses a Repository trigger without a repository. */
export const SWITCH_ON_NEEDS_REPOSITORY = 'To switch it on, choose at least one repository in its Repository trigger.';

/** What a blank workflow starts as: no trigger and no steps, only the places to add them. */
const blankDefinition = (): WorkflowDefinition => ({ name: 'New workflow', description: '', triggers: [], steps: [] });

/**
 * The unsaved draft `workflows/new?template=<id>` opens: the template's definition (or a blank one for
 * `blank`) under a name the other workflows do not use. Undefined for a template the server does not have.
 */
export function draftOf(templates: readonly WorkflowTemplate[], taken: readonly string[], id: string, blank = 'blank'): WorkflowDefinition | undefined {
  const template = templates.find((t) => t.id === id);
  if (!template && id !== blank) return undefined;
  const definition = template ? structuredClone(template.definition) : blankDefinition();
  definition.name = uniqueName(template?.name ?? definition.name, taken);
  return definition;
}
