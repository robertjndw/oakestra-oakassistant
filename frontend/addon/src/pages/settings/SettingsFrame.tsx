import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Page, TabNav, TabNavLink } from '@oakestra/ui';

import { SetupBanner } from '../../components/setup-banner';

/**
 * The header the settings pages share: one title, one tab per page. Each page saves its own
 * draft, so leaving a tab with unsaved changes asks first, like leaving any other form.
 */
export function SettingsFrame({ children }: { children: React.ReactNode }) {
  const path = useAddonPath();
  return (
    <Page
      title="Settings"
      description="Limits and defaults for every workflow and repository. A job is the container one agent step runs in."
      tabs={
        <TabNav aria-label="Settings sections">
          <TabNavLink href={path('settings')} end>
            Capacity
          </TabNavLink>
          <TabNavLink href={path('settings', 'automation')}>Automation</TabNavLink>
          <TabNavLink href={path('settings', 'limits')}>Job limits</TabNavLink>
          <TabNavLink href={path('settings', 'advanced')}>Advanced</TabNavLink>
        </TabNav>
      }
    >
      <SetupBanner />
      {children}
    </Page>
  );
}
