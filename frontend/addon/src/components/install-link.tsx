import { cn } from '@oakestra/ui';
import { ExternalLinkIcon } from 'lucide-react';

import { githubAppsUrl, inlineLinkClassName, safeHref } from '../lib';

/**
 * Where to install the App. The backend knows the App's own install page once it has read the
 * App from GitHub (`install_url`); until then the generic list of the person's GitHub Apps is the
 * closest page there is, so that stays as the fallback.
 */
export function InstallLink({
  installUrl,
  baseUrl,
  label,
}: {
  /** The connection's `install_url`, or the URL of the setup step's own action. */
  installUrl?: string;
  baseUrl: string;
  /** The setup step's action label, when the backend sent one. */
  label?: string;
}) {
  const href = safeHref(installUrl);
  return (
    <a
      href={href ?? githubAppsUrl(baseUrl)}
      target="_blank"
      rel="noreferrer"
      className={cn('oas:inline-flex oas:items-center oas:gap-1', inlineLinkClassName)}
    >
      {href ? (label ?? 'Install the App on GitHub') : 'Open your GitHub Apps on GitHub'}
      <ExternalLinkIcon className="oas:size-3 oas:shrink-0" aria-hidden />
      <span className="oas:sr-only"> (opens in a new tab)</span>
    </a>
  );
}
