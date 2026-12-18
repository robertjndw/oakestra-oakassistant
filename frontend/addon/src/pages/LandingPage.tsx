import { useAddonPath } from '@oakestra/dashboard-sdk';
import { BodySkeleton, Page } from '@oakestra/ui';
import { Navigate } from 'react-router';

import { useSetup } from '../api';

/**
 * The first address of the addon: decides once between the checklist (until setup is complete) and
 * the workflows, and replaces itself with that page's address. Rendering either page here instead
 * would swap them whenever the checklist is read again (a step finishing, a refetch after an error),
 * unmounting the page in the middle of what someone is doing. If the checklist cannot be read, the
 * workflows are the safer guess: that page has its own error handling and its banner stays quiet.
 */
export function LandingPage() {
  const setup = useSetup();
  const path = useAddonPath();
  if (setup.isPending) {
    return (
      <Page title={undefined} fallbackTitle="OakAssistant" pending>
        <BodySkeleton preset="list" />
      </Page>
    );
  }
  return <Navigate replace to={path(setup.data && !setup.data.complete ? 'setup' : 'workflows')} />;
}
