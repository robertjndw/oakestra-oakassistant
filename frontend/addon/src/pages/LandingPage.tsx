import { Page, Skeleton } from '@oakestra/ui';

import { useSetup } from '../api';
import { RepositoriesPage } from './RepositoriesPage';
import { SetupPage } from './SetupPage';

/**
 * The first page of the addon: the checklist until setup is complete, the repositories after. If
 * the checklist cannot be read, the repositories page is the safer guess, since it has its own
 * error handling and a banner that stays quiet.
 */
export function LandingPage() {
  const setup = useSetup();
  if (setup.isPending) {
    return (
      <Page title={undefined} fallbackTitle="OakAssistant" pending>
        <Skeleton className="oas:h-64 oas:w-full" />
      </Page>
    );
  }
  if (setup.data && !setup.data.complete) return <SetupPage />;
  return <RepositoriesPage />;
}
