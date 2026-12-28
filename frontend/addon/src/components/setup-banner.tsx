import { Alert, AlertDescription, Button } from '@oakestra/ui';
import { useAddonPath } from '@oakestra/dashboard-sdk';
import { ListChecksIcon } from 'lucide-react';
import { Link } from 'react-router';

import { useSetup } from '../api';

/**
 * A reminder on the other pages while the first-start checklist is open. Silent when setup is
 * complete and when it cannot be read: the banner must never be the reason a page looks broken.
 */
export function SetupBanner() {
  // An errored checklist is not asked again each time a page with the banner mounts: with a backend
  // that keeps failing, that would be one request per page change on top of the page's own.
  const setup = useSetup({ retryOnMount: false });
  const path = useAddonPath();
  if (!setup.data || setup.data.complete) return null;
  const required = setup.data.steps.filter((s) => !s.optional);
  const done = required.filter((s) => s.status === 'done').length;
  const failing = required.find((s) => s.status === 'failing');
  return (
    <Alert variant="info">
      <ListChecksIcon aria-hidden />
      <AlertDescription className="oas:flex oas:flex-wrap oas:items-center oas:gap-3">
        <span className="oas:font-medium oas:text-foreground">
          Setup: {done}/{required.length} steps done
          {failing ? `. "${failing.title}" needs attention.` : null}
        </span>
        <Button asChild size="sm" variant="outline">
          <Link to={path('setup')}>Continue setup</Link>
        </Button>
      </AlertDescription>
    </Alert>
  );
}
