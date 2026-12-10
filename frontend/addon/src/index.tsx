import './addon.css';

import { defineAddon } from '@oakestra/dashboard-sdk';
import { BotIcon } from 'lucide-react';
import { ADDON_ID } from 'virtual:oakestra-addon';

import { ConnectionsPage } from './pages/ConnectionsPage';
import { JobsPage } from './pages/JobsPage';
import { LLMEndpointsPage } from './pages/LLMEndpointsPage';
import { LandingPage } from './pages/LandingPage';
import { RepositoriesPage } from './pages/RepositoriesPage';
import { RepositoryCrumb, RepositoryPage } from './pages/RepositoryPage';
import { SettingsPage } from './pages/SettingsPage';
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
    { path: 'jobs', crumb: 'Jobs', Component: JobsPage },
    { path: 'connections', crumb: 'Connections', Component: ConnectionsPage },
    { path: 'llm-endpoints', crumb: 'Models', Component: LLMEndpointsPage },
    // Only Settings is gated by role; the backend enforces admin rights on every call anyway.
    { path: 'settings', crumb: 'Settings', roles: ['Admin'], Component: SettingsPage },
  ],
  settings: {
    path: 'settings',
    description: 'Limits and defaults for every repository: capacity, polling, job limits and the job image.',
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
