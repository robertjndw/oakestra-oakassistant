import { type SectionDef, SettingsTab } from './SettingsTab';
import { STEPS_KEY } from './specs';

const CAPACITY: readonly SectionDef[] = [
  {
    id: 'concurrency',
    title: 'Concurrency',
    description: 'How many job containers the addon may run on your Oakestra cluster at once.',
    keys: ['max_concurrent_jobs', 'max_concurrent_jobs_per_repo'],
  },
  {
    id: 'resources',
    title: 'Resources',
    description: 'What each job container asks Oakestra for.',
    keys: ['job_memory_mb'],
  },
];

const AUTOMATION: readonly SectionDef[] = [
  {
    id: 'polling',
    title: 'Polling',
    description: 'OakAssistant asks the code host for new issues, pull requests and comments; nothing is pushed to it.',
    keys: ['default_poll_interval'],
  },
  {
    id: 'automatic-runs',
    title: 'Automatic runs',
    description: 'Caps on the runs that issues, pull requests, comments, webhooks and schedules start by themselves. Runs started by hand and comment commands from people with write access are never capped.',
    keys: ['max_auto_runs_per_repo', 'max_auto_runs_per_author_hour', 'max_auto_runs_per_workflow'],
  },
];

const LIMITS: readonly SectionDef[] = [
  {
    id: 'time',
    title: 'Time',
    description: 'A job fails as soon as it passes one of these.',
    keys: ['job_launch_timeout', 'job_timeout'],
  },
  {
    id: 'model',
    title: 'Turns and tokens',
    description: 'How much work the model may do in one job.',
    keys: [STEPS_KEY, 'job_token_budget'],
  },
];

const ADVANCED: readonly SectionDef[] = [
  {
    id: 'image',
    title: 'Job container',
    description: 'Which container image jobs run in. The built-in image fits most repositories.',
    keys: ['runner_image', 'runner_image_overrides'],
  },
];

export const CapacityPage = () => <SettingsTab sections={CAPACITY} />;
export const AutomationPage = () => <SettingsTab sections={AUTOMATION} />;
export const LimitsPage = () => <SettingsTab sections={LIMITS} />;
// Keys a newer backend adds before this page knows them still need a place to be edited.
export const AdvancedPage = () => <SettingsTab sections={ADVANCED} other />;
