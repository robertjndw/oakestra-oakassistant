import type { WorkflowDefinition } from '../api/types';
import { listSteps } from '../designer/model';

/** The places that read a setting, as the designer's keys: a step path, `triggers[i]` or `if`. */
export function settingUses(def: WorkflowDefinition, name: string): string[] {
  const read = new RegExp(`\\bsettings\\.${name}\\b`);
  // The steps inside a container are places of their own.
  const own = (v: unknown) => JSON.stringify(v, (key, x: unknown) => ((key === 'steps' || key === 'else') && Array.isArray(x) ? undefined : x)) ?? '';
  return [
    ...(def.triggers ?? []).flatMap((t, i) => (read.test(own(t)) ? [`triggers[${i}]`] : [])),
    ...(def.if && read.test(own(def.if)) ? ['if'] : []),
    ...listSteps(def).flatMap(({ step, path }) => (read.test(own(step)) ? [path] : [])),
  ];
}

/** The one step whose input takes the setting as its value, when nothing else reads it: the place to edit it. */
export function settingHome(def: WorkflowDefinition, name: string): string | undefined {
  const uses = settingUses(def, name);
  if (uses.length !== 1) return undefined;
  const found = listSteps(def).find((e) => e.path === uses[0]);
  const bound = new RegExp(`^\\{\\{\\s*settings\\.${name}\\s*\\}\\}$`);
  return found && Object.values(found.step.with ?? {}).some((v) => typeof v === 'string' && bound.test(v)) ? found.path : undefined;
}
