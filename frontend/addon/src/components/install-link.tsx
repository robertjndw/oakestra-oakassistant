import { cn } from '@oakestra/ui';
import { ExternalLinkIcon } from 'lucide-react';

import { inlineLinkClassName, safeHref } from '../lib';
import { uiFor } from '../platforms/ui';
import { useWording } from '../platforms/wording';

/**
 * Where to install OakAssistant on the forge. The backend knows the install page once it has
 * read the registration from the forge (`install_url`); until then a platform may name a generic
 * page that comes closest, and without one there is nothing to link to.
 */
export function InstallLink({
  kind,
  installUrl,
  baseUrl,
  label,
}: {
  /** The platform of the connection, for its wording and its fallback page. */
  kind?: string;
  /** The connection's `install_url`, or the URL of the setup step's own action. */
  installUrl?: string;
  baseUrl: string;
  /** The setup step's action label, when the backend sent one. */
  label?: string;
}) {
  const { name } = useWording(kind);
  const known = safeHref(installUrl);
  const fallback = known ? undefined : uiFor(kind)?.installFallback?.(baseUrl);
  const href = known ?? fallback?.href;
  if (!href) return null;
  return (
    <a href={href} target="_blank" rel="noreferrer" className={cn('oas:inline-flex oas:items-center oas:gap-1', inlineLinkClassName)}>
      {known ? (label ?? `Install on ${name}`) : fallback?.label}
      <ExternalLinkIcon className="oas:size-3 oas:shrink-0" aria-hidden />
      <span className="oas:sr-only"> (opens in a new tab)</span>
    </a>
  );
}
