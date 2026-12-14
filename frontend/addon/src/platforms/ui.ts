import { githubUi } from './github/lib';
import type { PlatformUi } from './types';

/**
 * The form-level extras of platforms that have any, by kind. A platform without an entry here
 * is drawn from the backend's descriptor alone. The setup step components are registered in
 * `index.ts` instead, since they import the connection form, which imports this file.
 */
const ui: Record<string, PlatformUi> = {
  github: githubUi,
};

export const uiFor = (kind: string | undefined): PlatformUi | undefined => (kind ? ui[kind] : undefined);
