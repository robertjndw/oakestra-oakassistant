import type { ComponentType } from 'react';

import type { Connection } from '../api';
import type { StepProps } from '../pages/setup/parts';

/**
 * The parts of a platform module the connection form and the install link read. They are kept
 * apart from the components below so the form never imports a module that imports the form.
 */
export interface PlatformUi {
  /** A problem with the secret that the backend would only report after a save; undefined when it looks fine. */
  validateSecret?: (text: string) => string | undefined;
  /** Summary of the disclosure that holds the base URL, for a platform with a default address. */
  baseUrlSummary?: string;
  /** Where to send people while a connection does not know its own install page. */
  installFallback?: (baseUrl: string) => { href: string; label: string };
  /** What to tell people at the access step, with and without a known install page. */
  installHelp?: { known: string; unknown: string };
}

/** What only one platform needs on top of the descriptor the backend serves; every part is optional. */
export interface PlatformModule extends PlatformUi {
  /** The `forge_connection` step, for a platform whose onboarding is more than the generic form. */
  ConnectionStep?: ComponentType<StepProps>;
  /**
   * The guided way to add an account, for the Add account dialog under Integrations: the same
   * onboarding as `ConnectionStep` without the checklist around it. Without it the generic form is used.
   */
  AccountSetup?: ComponentType<{ admin: boolean; onSaved: (connection: Connection) => void | Promise<unknown> }>;
  /**
   * Mounted above the setup steps. Finishes a registration the forge sent the browser back from;
   * it must do nothing unless the address carries that forge's return.
   */
  Return?: ComponentType<{ admin: boolean }>;
}
