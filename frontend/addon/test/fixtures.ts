import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import type {
  BackfillPlan,
  Run,
  RunDetail,
  RunStep,
  Workflow,
  WorkflowDefinition,
  WorkflowOutcomes,
  WorkflowTemplate,
  Connection,
  Platform,
  Job,
  JobDetail,
  LLMEndpoint,
  Repository,
  RepositoryLabel,
  Setup,
  SetupStep,
  TriageOutcomes,
} from '../src/api';

export const adminMe = () => ({ username: 'admin', admin: true });
export const memberMe = () => ({ username: 'member', admin: false });

/**
 * A built-in template as the backend serves it (the golden files of internal/workflow), with the
 * repository of the fixtures in its Repository triggers. Tests run from frontend/addon; the repository root is two levels up.
 */
export const templateDefinition = (id: string): WorkflowDefinition => {
  const def = JSON.parse(readFileSync(resolve(process.cwd(), '../../internal/workflow/testdata', `template-${id}.json`), 'utf8')) as WorkflowDefinition;
  return { ...def, triggers: def.triggers.map((t) => (t.repository ? { ...t, repository: { ...t.repository, repositories: ['GitHub App:oakestra/oakestra'] } } : t)) };
};

/** A workflow as the backend serves it; the definition is a small review workflow unless given. */
export const workflow = (over: Partial<Workflow> = {}): Workflow => ({
  id: 'w1',
  name: 'Pull request review',
  description: 'Reviews each new head commit of a pull request.',
  enabled: true,
  version: 3,
  definition: {
    name: 'Pull request review',
    description: 'Reviews each new head commit of a pull request.',
    triggers: [{ repository: { repositories: ['GitHub App:oakestra/oakestra'], events: [{ command: 'review', on: 'pull' }] } }],
    steps: [
      { id: 'review', uses: 'review.run' },
      { id: 'post', uses: 'review.post', with: { review: '${{ steps.review.outputs.review }}' } },
    ],
  },
  repositories: ['GitHub App:oakestra/oakestra'],
  repository_ids: ['r1'],
  created_at: Date.now() - 86_400_000,
  updated_at: Date.now() - 3_600_000,
  ...over,
});

/** The built-in templates as the backend serves them, read from the Go package's own files. */
export const workflowTemplates = (): WorkflowTemplate[] =>
  [
    ['review', 'review'],
    ['triage', 'triage'],
    ['enrichment', 'enrichment'],
    ['plan-fix', 'plan-fix'],
    ['fix-with-approval', 'fix-with-approval'],
    ['fix-now', 'fix-now'],
    ['alert-to-issue', 'alert-to-issue'],
    ['weekly-docs', 'weekly-docs'],
    ['question-to-chat', 'question-to-chat'],
    ['pull-summary', 'pull-summary'],
    ['docs-after-merge', 'docs-after-merge'],
    ['task-to-pull', 'task-to-pull'],
    ['pull-labeler', 'pull-labeler'],
    ['needs-info-reminder', 'needs-info-reminder'],
    ['scheduled-check', 'scheduled-check'],
    ['webhook-to-chat', 'webhook-to-chat'],
    ['note-to-issue', 'note-to-issue'],
    ['issue-digest', 'issue-digest'],
    ['stale-pulls', 'stale-pulls'],
    ['alert-to-issue-approved', 'alert-to-issue-approved'],
  ].map(([id, file]) => {
    const definition = JSON.parse(readFileSync(resolve(process.cwd(), '../../internal/workflow/testdata', `template-${file}.json`), 'utf8')) as WorkflowDefinition;
    return {
      id: id as string,
      name: definition.name,
      description: definition.description ?? '',
      yaml: readFileSync(resolve(process.cwd(), '../../internal/workflow/templates', `${file}.yaml`), 'utf8'),
      definition,
    };
  });

export const run = (over: Partial<Run> = {}): Run => ({
  id: 'run1',
  workflow_id: 'w1',
  workflow_name: 'Pull request review',
  version: 3,
  repository_id: 'r1',
  item: { kind: 'pull', number: 42, title: 'Fix the scheduler', url: 'https://github.com/oakestra/oakestra/pull/42' },
  started_by: { kind: 'command', name: 'review' },
  state: 'done',
  decisions: {},
  automatic: false,
  dry_run: false,
  created_at: Date.now() - 600_000,
  updated_at: Date.now() - 500_000,
  ended_at: Date.now() - 500_000,
  ...over,
});

export const runStep = (over: Partial<RunStep> = {}): RunStep => ({
  id: 'rs1',
  path: 'steps[0]',
  step_id: 'review',
  kind: 'uses',
  uses: 'review.run',
  state: 'done',
  outputs: {},
  attempt: 1,
  started_at: Date.now() - 590_000,
  finished_at: Date.now() - 520_000,
  ...over,
});

export const runDetail = (over: Partial<RunDetail> = {}): RunDetail => ({
  ...run(),
  steps: [runStep(), runStep({ id: 'rs2', path: 'steps[1]', step_id: 'post', uses: 'review.post' })],
  ...over,
});

export const workflowOutcomes = (over: Partial<WorkflowOutcomes> = {}): WorkflowOutcomes => ({
  workflow_id: 'w1',
  repository_id: 'r1',
  days: 30,
  delay_days: 7,
  windows: [{ step_id: 'triage', uses: 'triage.run', checked: 12, pending: 0, summary: triageOutcomes().summary }],
  ...over,
});

/** The descriptor the backend serves for GitHub. */
export const githubPlatform = (): Platform => ({
  kind: 'github',
  name: 'GitHub',
  identity: 'GitHub App',
  default_base_url: 'https://api.github.com',
  base_url_help: 'Leave empty for github.com. For Enterprise Server use https://your-host/api/v3.',
  fields: [{ key: 'app_id', label: 'App ID', help: 'Shown at the top of the App\'s page.', required: true, max_len: 100 }],
  secret: { key: 'private_key', label: 'Private key', help: 'Download the .pem file of the App.', required: true, max_len: 65536, multiline: true },
  handle: true,
});

/** A platform with a single-line token and nothing else: it must work without any frontend module. */
export const tokenPlatform = (): Platform => ({
  kind: 'faketoken',
  name: 'Fake',
  identity: 'access token',
  default_base_url: '',
  fields: [],
  secret: { key: 'token', label: 'Access token', required: true, max_len: 4096, multiline: false },
  handle: false,
});

export const PEM = '-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAK\n-----END RSA PRIVATE KEY-----\n';

const STEP_TITLES: [string, string][] = [
  ['oakestra', 'Connect to Oakestra'],
  ['public_url', 'Make the addon reachable from your worker nodes'],
  ['forge_connection', 'Create the GitHub App'],
  ['forge_access', 'Install the App on your repositories'],
  ['llm_endpoint', 'Connect a language model'],
  ['decision_model', 'Add a decision model'],
  ['workflow', 'Switch on a first workflow'],
  ['test_run', 'Try a test run'],
];

/** The backend's steps (the decision model and the two code host ones optional, `todo` unless given); `status` maps a step id to its status, the rest is blocked. */
export function setupFixture(
  status: Partial<Record<string, SetupStep['status']>>,
  overrides: Partial<Record<string, Partial<SetupStep>>> = {},
): Setup {
  const steps = STEP_TITLES.map(([id, title]): SetupStep => {
    const optional = id === 'decision_model' || id.startsWith('forge_');
    const s = status[id] ?? (optional ? 'todo' : 'blocked');
    return {
      id,
      title,
      description: `Description of ${title}.`,
      status: s,
      message: s === 'blocked' ? 'Finish the previous step first.' : s === 'done' ? `${title} works.` : '',
      hint: '',
      checks: [],
      optional,
      ...(id.startsWith('forge_') ? { platform: 'github' } : {}),
      ...overrides[id],
    };
  });
  return { complete: steps.filter((s) => !s.optional).every((s) => s.status === 'done'), steps };
}

export const connection = (over: Partial<Connection> = {}): Connection => ({
  id: 'c1',
  kind: 'github',
  name: 'GitHub App',
  base_url: 'https://api.github.com',
  config: { app_id: '12345' },
  has_secret: true,
  accounts: ['oakestra'],
  install_url: '',
  handle: '',
  created_at: Date.now() - 3_600_000,
  updated_at: Date.now() - 3_600_000,
  ...over,
});

export const repository = (over: Partial<Repository> = {}): Repository => ({
  id: 'r1',
  connection_id: 'c1',
  full_name: 'oakestra/oakestra',
  owner: 'oakestra',
  name: 'oakestra',
  enabled: true,
  workflows: [{ id: 'w1', name: 'Pull request review', enabled: true }],
  reproduction_enabled: false,
  setup_command: '',
  test_command: '',
  agent_notes: '',
  placement_cluster: '',
  placement_node: '',
  model: '',
  last_polled_at: Date.now() - 120_000,
  created_at: Date.now() - 86_400_000,
  updated_at: Date.now() - 86_400_000,
  ...over,
});

export const endpoint = (over: Partial<LLMEndpoint> = {}): LLMEndpoint => ({
  id: 'e1',
  name: 'Oakestra OpenAI API',
  base_url: 'http://10.0.0.1:8095/v1',
  default_model: 'qwen-7b',
  kit_models: {},
  is_default: true,
  has_api_key: true,
  decision_model: '',
  decision_api: '',
  decision_verification: null,
  serves_chat: true,
  created_at: Date.now(),
  updated_at: Date.now(),
  ...over,
});

/** The endpoint that provides the decision model; checked and ready unless overridden. */
export const decisionModel = (over: Partial<LLMEndpoint> = {}): LLMEndpoint =>
  endpoint({
    id: 'e2',
    name: 'Local vLLM',
    base_url: 'http://10.0.0.2:8000/v1',
    is_default: false,
    decision_model: 'judge',
    decision_api: 'systemone',
    decision_verification: { checks: [{ id: 'decision', ok: true, message: 'Answered a test decision.' }], checked_at: Date.now() - 180_000, current: true },
    ...over,
  });

export const job = (over: Partial<Job> = {}): Job => ({
  id: 'j1',
  repository_id: 'r1',
  run_id: 'run1',
  kit: 'review',
  subject: { kind: 'pull', number: 42, title: 'Fix the scheduler', url: 'https://github.com/oakestra/oakestra/pull/42' },
  state: 'done',
  created_at: Date.now() - 600_000,
  started_at: Date.now() - 590_000,
  finished_at: Date.now() - 500_000,
  dry_run: false,
  attempt: 1,
  llm_usage: { requests: 5, steps: 5, prompt_tokens: 4000, completion_tokens: 800 },
  limits: { max_steps: 80, token_ceiling: 5_800_000, request_ceiling: 160, context_tokens: 128_000, max_completion_tokens: 8192 },
  ...over,
});

export const jobDetail = (over: Partial<JobDetail> = {}): JobDetail => ({
  ...job(),
  events: [{ seq: 1, at: Date.now() - 590_000, message: 'The job was queued.' }],
  ...over,
});

const labelCounts = { set: 0, kept: 0, removed: 0, suggested: 0, adopted: 0, ignored: 0, missed: 0 };

export const triageOutcomes = (over: Partial<TriageOutcomes> = {}): TriageOutcomes => ({
  days: 30,
  delay_days: 7,
  pending: 0,
  summary: {
    jobs: 12,
    labels: { ...labelCounts, set: 40, kept: 30, removed: 10, suggested: 10, adopted: 4, ignored: 6, missed: 7 },
    per_label: [
      { ...labelCounts, name: 'area/ui', set: 10, kept: 6, removed: 4, missed: 3 },
      { ...labelCounts, name: 'bug', set: 10, kept: 10 },
    ],
    assignee: { set: 5, kept: 4, changed: 1 },
    issue_type: { set: 8, kept: 8, changed: 0 },
    duplicates: { jobs_with_duplicates: 6, closed_as_duplicate: 2 },
    reactions: { up: 6, down: 1 },
    by_depth: {
      fast: { jobs: 8, labels: { ...labelCounts, set: 20, kept: 18, removed: 2, missed: 3 } },
      thorough: { jobs: 4, labels: { ...labelCounts, set: 20, kept: 12, removed: 8, missed: 4 } },
    },
  },
  ...over,
});

export const repositoryLabels = (): { labels: RepositoryLabel[] } => ({
  labels: [
    { name: 'bug', color: 'd73a4a', description: "Something isn't working" },
    { name: 'docs', color: '0075ca', description: 'Improvements or additions to documentation' },
    { name: 'needs-info', color: 'fbca04', description: '' },
    { name: 'perf', color: '', description: 'Speed and memory' },
    { name: 'wontfix', color: 'ffffff', description: 'This will not be worked on' },
  ],
});

export const backfillPlan = (over: Partial<BackfillPlan> = {}): BackfillPlan => ({
  workflow_id: 'w1',
  repository_id: 'r1',
  kind: 'issue',
  truncated: false,
  max_batch: 100,
  items: [
    { number: 31, title: 'Dashboard shows stale nodes', url: 'https://github.com/oakestra/oakestra/issues/31', author: 'alice', labels: [], created_at: Date.now() - 86_400_000, status: 'new' },
    { number: 27, title: 'Scheduler ignores memory', url: 'https://github.com/oakestra/oakestra/issues/27', author: 'bob', labels: ['bug'], created_at: Date.now() - 5 * 86_400_000, status: 'failed', run_id: 'run7' },
    { number: 20, title: 'Docs for the CLI', url: 'https://github.com/oakestra/oakestra/issues/20', author: 'carol', labels: ['docs'], created_at: Date.now() - 9 * 86_400_000, status: 'done', run_id: 'run3' },
    { number: 12, title: 'Crash on start', url: 'https://github.com/oakestra/oakestra/issues/12', author: 'dave', labels: [], created_at: Date.now() - 30 * 86_400_000, status: 'new' },
  ],
  ...over,
});
