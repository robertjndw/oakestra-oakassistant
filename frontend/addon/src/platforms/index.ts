import type { Platform } from '../api';
import { github } from './github';
import type { PlatformModule } from './types';

export type { PlatformModule, PlatformUi } from './types';
export { uiFor } from './ui';
export { NEUTRAL_WORDING, useConnectionWording, useRepositoryWording, upperFirst, useWording, type Wording, wordingOf } from './wording';

/**
 * The platforms that bring components of their own. A platform without an entry works from the
 * backend's descriptor alone, which is all a token-based one needs.
 */
const modules: Record<string, PlatformModule> = {
  github,
};

export interface ResolvedPlatform {
  descriptor: Platform;
  module?: PlatformModule;
}

/** The backend's descriptor of `kind` with the local module that goes with it, if any. */
export function platformFor(kind: string | undefined, descriptors: readonly Platform[] | undefined): ResolvedPlatform | undefined {
  const descriptor = descriptors?.find((d) => d.kind === kind);
  return descriptor ? { descriptor, module: modules[descriptor.kind] } : undefined;
}

/** Every module that watches the address for a return from its forge. */
export const returnHandlers = Object.entries(modules).flatMap(([kind, m]) => (m.Return ? [{ kind, Return: m.Return }] : []));
