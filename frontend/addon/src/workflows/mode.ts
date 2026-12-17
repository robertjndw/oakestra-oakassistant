import type { WorkflowDefinition } from '../api/types';
import { readSettings } from './settings';

export interface Mode {
  /** Whether the workflow, as its switch stands, does more than write comments. */
  changes: boolean;
  text: string;
}

/**
 * The step types each built-in workflow is made of. A workflow is only described when all of its
 * steps are among those of exactly one of them: with another step added, its switch no longer says
 * what the workflow does.
 */
const FAMILIES = [
  { agent: 'review', uses: ['review', 'review.post'], switch: 'request_changes' },
  { agent: 'triage', uses: ['triage', 'forge.add_labels', 'forge.assign', 'forge.comment', 'forge.set_issue_type', 'start_workflow'], switch: 'apply_changes' },
  { agent: 'enrich', uses: ['enrich', 'forge.add_labels', 'forge.comment'], switch: 'apply_changes' },
  {
    agent: 'fix.plan',
    uses: ['fix.feedback', 'fix.hand_over', 'fix.implement', 'fix.plan', 'fix.post_plan', 'fix.post_status', 'fix.push_and_reply', 'forge.open_pull', 'forge.unassign_assistant'],
    switch: 'after_plan',
  },
] as const;

function stepTypes(node: unknown, found = new Set<string>()): Set<string> {
  if (Array.isArray(node)) for (const n of node) stepTypes(n, found);
  else if (typeof node === 'object' && node !== null) {
    const { uses } = node as { uses?: unknown };
    if (typeof uses === 'string') found.add(uses);
    for (const [key, value] of Object.entries(node)) if (key === 'steps' || key === 'repeat' || key === 'finally') stepTypes(value, found);
  }
  return found;
}

/**
 * Whether a workflow changes things or only comments, when its one switch says so: the switch of the
 * built-in review, triage, enrichment or fix workflow, on a workflow that has no other kind of step.
 * Anything else is not described.
 */
export function modeOf(definition: WorkflowDefinition): Mode | undefined {
  const used = stepTypes({ steps: definition.steps, finally: definition.finally });
  const matches = FAMILIES.filter((f) => used.has(f.agent) && [...used].every((u) => (f.uses as readonly string[]).includes(u)));
  const [family] = matches;
  if (matches.length !== 1 || !family) return undefined;
  const found = readSettings(definition).filter((s) => s.name === family.switch);
  const setting = found[0];
  if (found.length !== 1 || !setting) return undefined;

  if (family.switch === 'after_plan') {
    if (setting.type !== 'choice' || typeof setting.value !== 'string') return undefined;
    if (setting.value === 'stop') return { changes: false, text: 'Only comments: posts a plan and stops.' };
    if (setting.value === 'ask') return { changes: true, text: 'Changes things: opens a pull request once a person approves the plan.' };
    if (setting.value === 'build') return { changes: true, text: 'Changes things: opens a pull request without asking.' };
    return undefined;
  }
  if (setting.type !== 'boolean' || typeof setting.value !== 'boolean') return undefined;
  if (!setting.value) return { changes: false, text: 'Only comments.' };
  if (family.agent === 'review') return { changes: true, text: 'Can request changes on a pull request.' };
  if (family.agent === 'triage') return { changes: true, text: 'Changes things: sets the issue type, labels and assignee.' };
  return { changes: true, text: 'Changes things: adds a label with its verdict.' };
}
