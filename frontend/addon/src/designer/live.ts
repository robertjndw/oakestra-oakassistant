import type { Trigger, TriggerInfo, Workflow } from '../api/types';
import { repositoryOf } from './model';

/** What the server knows of the saved workflow, for a canvas that edits it: whether it is on, and the facts of its triggers without an item. */
export interface LiveState {
  enabled: boolean;
  triggers: readonly TriggerInfo[];
}

/** How the server names a trigger without an item: its id, else its event and place. */
export const triggerKey = (trigger: Trigger, index: number): string => trigger.id || `${trigger.event}#${index}`;

/** The trigger of the definition that a server-side key names. */
export const definitionTrigger = (workflow: Workflow, key: string): Trigger | undefined => workflow.definition.triggers.find((t, i) => triggerKey(t, i) === key);

/**
 * The saved counterpart of a draft trigger. A new trigger, or one whose id or event was edited, has
 * none until it is saved, because the server keys its address, secret and due time by that name.
 */
export function savedTrigger(live: LiveState | undefined, trigger: Trigger, index: number): TriggerInfo | undefined {
  if (!live || repositoryOf(trigger) || !trigger.event) return undefined;
  const key = triggerKey(trigger, index);
  return live.triggers.find((t) => t.key === key && t.event === trigger.event);
}

/** A webhook without a secret refuses every call, so it can be switched on and still never fire. */
export const lacksSecret = (info: TriggerInfo | undefined): boolean => info !== undefined && info.needs_secret && !info.has_secret;

/**
 * Whether a trigger of the saved workflow would start runs now. Undefined where nothing is known yet
 * (a trigger not saved) or where it is on but cannot fire (no repository, no secret), which the node says in its own words.
 */
export function triggerState(trigger: Trigger, index: number, live: LiveState | undefined): 'active' | 'off' | undefined {
  if (!live) return undefined;
  const repository = repositoryOf(trigger);
  const info = savedTrigger(live, trigger, index);
  if (!repository && !info) return undefined;
  if (!live.enabled) return 'off';
  const ready = repository ? repository.repositories.length > 0 && repository.events.length > 0 : !lacksSecret(info);
  return ready ? 'active' : undefined;
}
