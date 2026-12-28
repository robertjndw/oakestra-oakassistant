import { useAddonPath, usePreference } from '@oakestra/dashboard-sdk';
import { Alert, AlertDescription, AlertTitle, Button } from '@oakestra/ui';
import { TriangleAlertIcon, XIcon } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';

import { type CapSkips, useIsAdmin, useRepositories } from '../api';
import { formatTime, inlineLinkClassName } from '../lib';

/** The triggers of a repository that a cap on automatic runs skipped. They are not retried, so it says how to start them by hand. */
export function CapSkipsAlert({ skips, repository, onDismiss }: { skips: CapSkips; repository?: string; onDismiss?: () => void }) {
  const path = useAddonPath();
  const admin = useIsAdmin();
  return (
    <Alert variant="warning">
      <TriangleAlertIcon aria-hidden />
      <AlertTitle>Automatic runs were skipped</AlertTitle>
      <AlertDescription>
        {/* Below the title, which is cut off after one line. */}
        <p className="oas:max-w-full oas:font-medium oas:wrap-break-word">
          {repository ? `${repository}, ` : ''}
          {formatTime(skips.at)}
        </p>
        <p>{skips.text}</p>
        {admin ? (
          <p>
            They are not retried. Start them with Run now on the{' '}
            <Link to={path('workflows')} className={inlineLinkClassName}>
              workflow&apos;s page
            </Link>
            , or raise the limit in the{' '}
            <Link to={path('settings', 'automation')} className={inlineLinkClassName}>
              automation settings
            </Link>
            .
          </p>
        ) : null}
        {onDismiss ? (
          <Button type="button" variant="outline" size="sm" className="oas:mt-2" onClick={onDismiss}>
            <XIcon aria-hidden /> Dismiss <span className="oas:sr-only">the skipped triggers{repository ? ` of ${repository}` : ''}</span>
          </Button>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

/** How long the note stays on Runs; the repository's page keeps it. */
const FRESH_MS = 7 * 24 * 60 * 60 * 1000;

/** Shown above the list of runs, since a skipped trigger has no run in it. A dismissed note returns with newer skips. */
export function CapSkipsNotes({ repositoryId }: { repositoryId?: string }) {
  const repositories = useRepositories().data ?? [];
  // Repository id to the time of the last dismissed skips.
  const [dismissed, setDismissed] = usePreference<Record<string, number>>('cap-skips-dismissed', {});
  const [now] = useState(() => Date.now());
  return repositories.map((r) => {
    const skips = r.cap_skips;
    if (!skips || (repositoryId && r.id !== repositoryId) || now - skips.at > FRESH_MS) return null;
    if (skips.at <= (dismissed[r.id] ?? 0)) return null;
    return (
      <CapSkipsAlert
        key={r.id}
        skips={skips}
        repository={r.full_name}
        onDismiss={() => setDismissed({ ...dismissed, [r.id]: skips.at })}
      />
    );
  });
}
