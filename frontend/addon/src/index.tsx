import './addon.css';

import { defineAddon } from '@oakestra/dashboard-sdk';
import { BotIcon } from 'lucide-react';
import { ADDON_ID } from 'virtual:oakestra-addon';

import { ConnectionsPage } from './pages/ConnectionsPage';
import { JobCrumb, JobPage } from './pages/JobPage';
import { JobsPage } from './pages/JobsPage';
import { LLMEndpointsPage } from './pages/LLMEndpointsPage';
import { LandingPage } from './pages/LandingPage';
import { RepositoriesPage } from './pages/RepositoriesPage';
import { RepositoryCrumb, RepositoryPage } from './pages/RepositoryPage';
import { AdvancedPage, AutomationPage, CapacityPage, LimitsPage } from './pages/settings/pages';
import { SetupPage } from './pages/SetupPage';

export default defineAddon({
  id: ADDON_ID,
  label: 'OakAssistant',
  routes: [
    // Setup until it is complete, Repositories afterwards.
    { index: true, Component: LandingPage },
    { path: 'setup', crumb: 'Setup', Component: SetupPage },
    {
      path: 'repositories',
      crumb: 'Repositories',
      children: [
        { index: true, Component: RepositoriesPage },
        { path: ':repositoryId', crumb: RepositoryCrumb, Component: RepositoryPage },
      ],
    },
    {
      path: 'jobs',
      crumb: 'Jobs',
      children: [
        { index: true, Component: JobsPage },
        { path: ':jobId', crumb: JobCrumb, Component: JobPage },
      ],
    },
    { path: 'connections', crumb: 'Connections', Component: ConnectionsPage },
    { path: 'llm-endpoints', crumb: 'Models', Component: LLMEndpointsPage },
    // Only Settings is gated by role; the backend enforces admin rights on every call anyway.
    // One sub-page per topic, each with its own draft; the parent only carries the role and crumb.
    {
      path: 'settings',
      crumb: 'Settings',
      roles: ['Admin'],
      children: [
        { index: true, Component: CapacityPage },
        { path: 'automation', crumb: 'Automation', Component: AutomationPage },
        { path: 'limits', crumb: 'Job limits', Component: LimitsPage },
        { path: 'advanced', crumb: 'Advanced', Component: AdvancedPage },
      ],
    },
  ],
  settings: {
    path: 'settings',
    description: 'Capacity, polling and automatic job caps, per-job limits and the job image.',
    roles: ['Admin'],
  },
  contributions: {
    'nav.items': [
      {
        id: 'main',
        label: 'OakAssistant',
        path: '',
        icon: BotIcon,
        children: [
          { id: 'setup', label: 'Setup', path: 'setup' },
          { id: 'repositories', label: 'Repositories', path: 'repositories' },
          { id: 'jobs', label: 'Jobs', path: 'jobs' },
          { id: 'connections', label: 'Connections', path: 'connections' },
          { id: 'llm-endpoints', label: 'Models', path: 'llm-endpoints' },
          { id: 'settings', label: 'Settings', path: 'settings', roles: ['Admin'] },
        ],
      },
    ],
  },
});
