import { BodySkeleton, Page } from '@oakestra/ui';

import { useSetup } from '../api';
import { SetupPage } from './SetupPage';
import { WorkflowsPage } from './WorkflowsPage';

/**
 * The first page of the addon: the checklist until setup is complete, the workflows after. If
 * the checklist cannot be read, the workflows page is the safer guess, since it has its own
 * error handling and a banner that stays quiet.
 */
export function LandingPage() {
  const setup = useSetup();
  if (setup.isPending) {
    return (
      <Page title={undefined} fallbackTitle="OakAssistant" pending>
        <BodySkeleton preset="list" />
      </Page>
    );
  }
  if (setup.data && !setup.data.complete) return <SetupPage />;
  return <WorkflowsPage />;
}
