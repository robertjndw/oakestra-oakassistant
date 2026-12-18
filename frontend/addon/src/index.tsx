import './addon.css';

import { defineAddon } from '@oakestra/dashboard-sdk';
import { BotIcon } from 'lucide-react';
import { ADDON_ID } from 'virtual:oakestra-addon';

import { AccountCrumb, AccountPage } from './pages/AccountPage';
import { IntegrationsPage } from './pages/IntegrationsPage';
import { LLMEndpointsPage } from './pages/LLMEndpointsPage';
import { LandingPage } from './pages/LandingPage';
import { RepositoryCrumb, RepositoryPage } from './pages/RepositoryPage';
import { AdvancedPage, AutomationPage, CapacityPage, LimitsPage } from './pages/settings/pages';
import { RunCrumb, RunPage } from './pages/RunPage';
import { RunsPage } from './pages/RunsPage';
import { SetupPage } from './pages/SetupPage';
import { StepCrumb, StepPage } from './pages/StepPage';
import { WorkflowCrumb, WorkflowPage } from './pages/WorkflowPage';
import { NewWorkflowPage } from './pages/WorkflowNewPage';
import { WorkflowsPage } from './pages/WorkflowsPage';
import { ConnectionsRedirect, JobRedirect, JobsRedirect, ModelsRedirect, RepositoriesRedirect, RepositoryRedirect } from './redirects';

export default defineAddon({
  id: ADDON_ID,
  label: 'OakAssistant',
  routes: [
    // Setup until it is complete, Workflows afterwards.
    { index: true, Component: LandingPage },
    { path: 'setup', crumb: 'Setup', Component: SetupPage },
    {
      path: 'workflows',
      crumb: 'Workflows',
      children: [
        { index: true, Component: WorkflowsPage },
        // Before ':workflowId', so "new" is not read as an id.
        { path: 'new', crumb: 'New workflow', Component: NewWorkflowPage },
        { path: ':workflowId', crumb: WorkflowCrumb, Component: WorkflowPage },
      ],
    },
    {
      path: 'runs',
      crumb: 'Runs',
      children: [
        { index: true, Component: RunsPage },
        {
          path: ':runId',
          crumb: RunCrumb,
          children: [
            { index: true, Component: RunPage },
            // What an agent step did: the detail of one step of the run.
            { path: 'jobs/:jobId', crumb: StepCrumb, Component: StepPage },
          ],
        },
      ],
    },
    {
      path: 'integrations',
      crumb: 'Integrations',
      children: [
        { index: true, Component: IntegrationsPage },
        { path: 'accounts/:connectionId', crumb: AccountCrumb, Component: AccountPage },
        { path: 'repositories/:repositoryId', crumb: RepositoryCrumb, Component: RepositoryPage },
      ],
    },
    { path: 'models', crumb: 'Models', Component: LLMEndpointsPage },
    // The old addresses, kept so bookmarks and links in comments still work.
    { path: 'llm-endpoints', Component: ModelsRedirect },
    { path: 'connections', Component: ConnectionsRedirect },
    {
      path: 'repositories',
      children: [
        { index: true, Component: RepositoriesRedirect },
        { path: ':repositoryId', Component: RepositoryRedirect },
      ],
    },
    {
      path: 'jobs',
      children: [
        { index: true, Component: JobsRedirect },
        { path: ':jobId', Component: JobRedirect },
      ],
    },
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
    description: 'Capacity, polling and automatic caps, limits per job container and the container image.',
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
          { id: 'workflows', label: 'Workflows', path: 'workflows' },
          { id: 'runs', label: 'Runs', path: 'runs' },
          { id: 'integrations', label: 'Integrations', path: 'integrations' },
          { id: 'models', label: 'Models', path: 'models' },
          { id: 'setup', label: 'Setup', path: 'setup' },
          { id: 'settings', label: 'Settings', path: 'settings', roles: ['Admin'] },
        ],
      },
    ],
  },
});
