// Shapes of the admin API (internal/api). Where this file and the backend differ, the backend wins.

export interface Me {
  username: string;
  admin: boolean;
}

/** Only old jobs of the removed fixed features carry a mode. */
export type Mode = 'off' | 'suggest' | 'apply';

/** One line of a verification: what was looked at and, when it failed, how to fix it. */
export interface Check {
  id: string;
  ok: boolean;
  message: string;
  hint?: string;
}

/** One admin-entered, non-secret value of a connection, such as an App ID. */
export interface PlatformField {
  key: string;
  label: string;
  help?: string;
  required: boolean;
  max_len: number;
}

/** The one sealed credential of a connection. `multiline` means a key file, else a single-line token. */
export interface PlatformSecret extends PlatformField {
  multiline: boolean;
}

/** What the backend says about a forge platform (GET /platforms); the connection UI is drawn from it. */
export interface Platform {
  kind: string;
  /** The forge as people name it, such as "GitHub". */
  name: string;
  /** What OakAssistant is on that forge, such as "GitHub App" or "access token". */
  identity: string;
  default_base_url: string;
  base_url_help?: string;
  fields: PlatformField[];
  secret: PlatformSecret;
  /** Whether the stand-in account field is offered. */
  handle: boolean;
  /** Whether the registration routes work for this platform. */
  registration: boolean;
}

export interface Connection {
  id: string;
  kind: string;
  name: string;
  /** The forge's API address, such as https://api.github.com. */
  base_url: string;
  /** The platform's non-secret values, keyed by `Platform.fields[].key`. */
  config: Record<string, string>;
  has_secret: boolean;
  /** Where OakAssistant is installed on the forge; empty while unknown. */
  install_url: string;
  /**
   * Login of an ordinary account that stands in for the bot: people request it as reviewer
   * or mention it ("@name review"). Empty for none.
   */
  handle: string;
  /** Account names the connection is installed on or can act for, sorted; empty when unknown. */
  accounts: string[];
  /** Unix milliseconds. */
  created_at: number;
  updated_at: number;
  last_error?: string;
}

/** What the setup page asks the backend to prepare a platform registration for. */
export interface RegistrationInput {
  /** Left out when exactly one platform is registered. */
  kind?: string;
  /** Organization that owns the registration; empty for the signed-in account. */
  org: string;
  /** The registration's name, unique on the forge; left out for the backend's suggestion. */
  name?: string;
  /** Whether accounts other than the owner may install it. */
  public: boolean;
  /** Left out for the platform's default. Ignored with `connection_id`, whose address counts. */
  base_url?: string;
  /** The dashboard page the forge sends the browser back to. */
  redirect_url: string;
  /** The account that stands in for the bot; empty for none, left out to keep the connection's. */
  handle?: string;
  /** The connection the new registration replaces; left out to create a connection. */
  connection_id?: string;
}

/** A form for the browser to post to the forge: `manifest` is its one field. */
export interface RegistrationForm {
  url: string;
  manifest: string;
}

export interface ConnectionInput {
  name: string;
  /** Left out for the platform's default. */
  base_url?: string;
  /** On an update this replaces the whole config object. */
  config?: Record<string, string>;
  /** Left out on an update to keep the stored secret. */
  secret?: string;
  /** Empty for none. */
  handle?: string;
}

export interface SyncedRepository {
  full_name: string;
  private: boolean;
  /** True when a repository with this name is already added. */
  added: boolean;
  repository_id?: string;
}

export interface SyncResult {
  accounts: string[];
  repositories: SyncedRepository[];
  truncated?: boolean;
}

export interface Repository {
  id: string;
  connection_id: string;
  /** `owner/name`. */
  full_name: string;
  owner: string;
  name: string;
  enabled: boolean;
  /** The workflows whose current version listens here. */
  workflows: WorkflowRef[];
  poll_interval_seconds?: number;
  reproduction_enabled: boolean;
  setup_command: string;
  test_command: string;
  agent_notes: string;
  placement_cluster: string;
  placement_node: string;
  /** Empty means the default endpoint. */
  llm_endpoint_id?: string;
  /** Empty means the endpoint's model for the feature. */
  model: string;
  /** Unix milliseconds. */
  last_polled_at?: number;
  last_error?: string;
  created_at: number;
  updated_at: number;
}

export interface RepositoryCreate {
  connection_id: string;
  full_name: string;
  /** Workflows to attach it to, as new versions of each. All or nothing. */
  workflows?: string[];
  enabled?: boolean;
}

/** PATCH body; `null` for the two nullable fields clears them back to the default. */
export interface RepositoryPatch {
  enabled?: boolean;
  poll_interval_seconds?: number | null;
  /** An empty string selects the default endpoint. */
  llm_endpoint_id?: string | null;
  model?: string;
  reproduction_enabled?: boolean;
  setup_command?: string;
  test_command?: string;
  agent_notes?: string;
  placement_cluster?: string;
  placement_node?: string;
}

export interface LLMEndpoint {
  id: string;
  name: string;
  base_url: string;
  default_model: string;
  /** Model override per runner kit id. */
  feature_models: Record<string, string>;
  is_default: boolean;
  /** The key itself is never returned. */
  has_api_key: boolean;
  /** The model this endpoint serves for decisions; empty when it provides none. At most one endpoint has one. */
  decision_model: string;
  /** Which decision route the last check found working; empty until a check ran. */
  decision_api: DecisionApi;
  decision_verification: DecisionVerification | null;
  /** False for a decisions-only server (no chat model). Such an endpoint cannot be the default. */
  serves_chat: boolean;
  created_at: number;
  updated_at: number;
}

export type DecisionApi = '' | 'systemone' | 'decisions';

export interface DecisionVerification {
  checks: Check[];
  /** Unix milliseconds. */
  checked_at: number;
  /** False once the model, address or key changed after the check. */
  current: boolean;
}

export interface DecisionSample {
  question: string;
  answers: { label: string; probability: number }[];
}

export interface DecisionVerifyResult {
  checks: Check[];
  api: DecisionApi;
  latency_ms?: number;
  sample?: DecisionSample;
}

export type ModelCapability = 'chat' | 'decisions';

export interface ProbeModelsResult {
  models: string[];
  /** Only for the models the server reported capabilities for. */
  capabilities?: Record<string, ModelCapability[]>;
}

export interface LLMEndpointInput {
  name: string;
  base_url: string;
  /** Left out on an update to keep the stored key. */
  api_key?: string;
  /** Empty only together with a decision model (a decisions-only server). */
  default_model: string;
  feature_models?: Record<string, string>;
  is_default?: boolean;
  /** Empty clears it. */
  decision_model?: string;
}

export interface ProbeModelsInput {
  base_url: string;
  api_key?: string;
  /** Lets the backend use the stored key of an endpoint whose key is not retyped. */
  endpoint_id?: string;
}

export type JobState =
  | 'queued'
  | 'launching'
  | 'running'
  | 'publishing'
  | 'done'
  | 'failed'
  | 'cancelled';

export interface JobSubject {
  kind: 'pull' | 'issue' | (string & {});
  number: number;
  title: string;
  url: string;
}

export interface LLMUsage {
  requests: number;
  /** Model turns the job took; 0 until the runner delivered a result. */
  steps: number;
  prompt_tokens: number;
  completion_tokens: number;
}

/** What bounded the job, stored on it at launch; absent until the first launch. */
export interface JobLimits {
  max_steps: number;
  /** Tokens, summed over prompt and completion. */
  token_ceiling: number;
  request_ceiling: number;
  context_tokens: number;
  max_completion_tokens: number;
}

/** Why a job failed, as a class: auth, quota, steps, budget, bad_request, model_not_found, context_length, transient, workspace, invalid_result, agent. */
export type JobErrorKind = string;

export type JobPhase = 'plan' | 'implement' | 'feedback' | '';

export interface Job {
  id: string;
  repository_id: string;
  /** The runner kit: pr_review, issue_triage, bug_enrichment, fix_issue or agent. */
  feature: string;
  /** The run of a workflow this job belongs to; absent on old jobs of the removed features. */
  run_id?: string;
  /** fix_issue only: which step of the fix this job is. */
  phase?: JobPhase;
  subject: JobSubject;
  state: JobState;
  error?: string;
  error_kind?: JobErrorKind;
  limits?: JobLimits;
  /** Unix milliseconds. */
  created_at: number;
  started_at?: number;
  finished_at?: number;
  dry_run: boolean;
  /** Only on jobs of the removed fixed features. */
  mode?: Mode;
  head_sha?: string;
  attempt: number;
  model?: string;
  /** The decision model the job was given at launch; it may still have fallen back to the language model. */
  decision_model?: string;
  llm_usage: LLMUsage;
}

/** Probabilities the decision model gave, per answer. Only present when it produced (part of) the result. */
export interface Decisions {
  model: string;
  /** `fast`: the decision model produced the whole result. */
  depth: 'fast' | 'thorough';
  duration_ms: number;
  /** Labels and duplicates were kept at this probability or higher. */
  threshold: number;
  type?: Record<string, number>;
  labels?: Record<string, number>;
  /** Issue number as a string. */
  duplicates?: Record<string, number>;
  missing?: Record<string, number>;
  severity?: Record<string, number>;
}

export interface JobEvent {
  seq: number;
  /** Unix milliseconds. */
  at: number;
  message: string;
}

export interface PreviewComment {
  path: string;
  line: number;
  start_line?: number;
  body: string;
}

/** What the publisher wrote, or would write on a dry run. */
export interface Preview {
  kind: 'review' | 'comment' | 'plan' | 'pull' | 'feedback' | (string & {});
  verdict?: string;
  /** Pull request: its title; the body is then the description alone. */
  title?: string;
  body: string;
  comments?: PreviewComment[];
  labels?: string[];
  assignees?: string[];
  issue_type?: string;
  posted: boolean;
  already_posted?: boolean;
  url?: string;
  /** The body was rendered but left out on purpose by the repository's options; other changes were still made. */
  no_comment?: boolean;
  notes?: string[];
  /** Pull request and feedback: what the change touches. */
  files?: PreviewFile[];
  branch?: string;
  commit?: string;
}

export interface PreviewFile {
  path: string;
  deleted?: boolean;
}

export interface TranscriptCall {
  step: number;
  tool: string;
  args?: string;
  error?: boolean;
}

export interface Transcript {
  steps: number;
  tool_calls: number;
  prompt_tokens: number;
  completion_tokens: number;
  duration_ms: number;
  calls?: TranscriptCall[];
}

export interface JobDetail extends Job {
  outcome?: string;
  /** The runner's raw result; the preview is what people should read. */
  result?: unknown;
  preview?: Preview;
  transcript?: Transcript;
  events: JobEvent[];
}

export interface JobFilter {
  repositoryId?: string;
  state?: JobState;
}

/** A label of a repository as the forge has it now. */
export interface RepositoryLabel {
  name: string;
  /** Six hex digits without "#", or empty when the forge gave none. */
  color: string;
  description: string;
}

export type SetupStepId =
  | 'oakestra'
  | 'public_url'
  | 'forge_connection'
  | 'forge_access'
  | 'llm_endpoint'
  | 'decision_model'
  | 'repository'
  | 'test_run'
  | (string & {});

export type SetupStatus = 'done' | 'todo' | 'failing' | 'blocked';

export interface SetupAction {
  kind: string;
  label?: string;
  method?: string;
  route?: string;
  /** The platform the action belongs to. */
  platform?: string;
  /** For `install`: the page on the forge where the installation happens. */
  url?: string;
}

export interface SetupStep {
  id: SetupStepId;
  title: string;
  description: string;
  status: SetupStatus;
  message: string;
  hint: string;
  checks: Check[];
  /** Never counts against `complete` and never blocks the steps after it. */
  optional?: boolean;
  action?: SetupAction;
  /** The kind whose wording the step shows; left out when unknown. */
  platform?: string;
  /**
   * When the shown result was found (unix ms). For the language model step it is the last check an
   * admin asked for, since loading the checklist never calls the model.
   */
  checked_at?: number;
}

export interface Setup {
  complete: boolean;
  steps: SetupStep[];
}

export type Settings = Record<string, string>;

export interface LabelOutcomes {
  set: number;
  kept: number;
  removed: number;
  suggested: number;
  adopted: number;
  ignored: number;
  missed: number;
}

export interface LabelOutcome extends LabelOutcomes {
  name: string;
}

export interface TriageDepthOutcomes {
  jobs: number;
  labels: LabelOutcomes;
}

/** What people did with the triage of the checked jobs in the window. */
export interface TriageOutcomeSummary {
  jobs: number;
  labels: LabelOutcomes;
  /** Worst first, at most 20. */
  per_label: LabelOutcome[];
  assignee: { set: number; kept: number; changed: number };
  issue_type: { set: number; kept: number; changed: number };
  duplicates: { jobs_with_duplicates: number; closed_as_duplicate: number };
  reactions: { up: number; down: number };
  by_depth: { fast?: TriageDepthOutcomes; thorough?: TriageDepthOutcomes };
}

/** What the triage panel shows: one window of a workflow's outcomes with the period it covers. */
export interface TriageOutcomes {
  days: number;
  /** Each triage is checked once, this many days after it was posted. */
  delay_days: number;
  /** Published triages in the window that have not been checked yet. */
  pending: number;
  /** Null while no triage in the window has been checked. */
  summary: TriageOutcomeSummary | null;
}

/** The backend's error envelope. */
export interface ErrorBody {
  error?: { code?: string; message?: string; details?: Record<string, unknown> };
}

// Workflows. A definition is edited as the backend's canonical JSON; only the parts the settings form
// and the pickers read are typed, the rest passes through untouched.

export type Json = null | boolean | number | string | Json[] | { [key: string]: Json };

export interface Match {
  event?: string;
  command?: string;
  on?: string;
  of?: string;
  from?: string[];
  early?: boolean;
  once_per?: string;
  [key: string]: Json | undefined;
}

export type Cases = Record<string, Match[]>;

export interface Condition {
  all?: Condition[];
  any?: Condition[];
  not?: Condition;
  field?: string;
  is?: Json;
  in?: Json[];
  contains?: Json;
  ask?: string;
  [key: string]: Json | Condition | Condition[] | undefined;
}

export interface WorkflowStep {
  id?: string;
  uses?: string;
  with?: Record<string, Json>;
  if?: Condition;
  wait?: { for: Cases; timeout: string; on_timeout?: string };
  repeat?: { max: number; until?: Condition; cancel_on?: Cases; steps: WorkflowStep[] };
  end?: { state: string; outcome?: string; reason?: string };
  on_failure?: string;
  [key: string]: unknown;
}

export interface WorkflowDefinition {
  name: string;
  description?: string;
  repositories: string[];
  triggers: Match[];
  once_per?: string;
  if_running?: string;
  cancel_on?: Cases;
  if?: Condition;
  steps: WorkflowStep[];
  finally?: WorkflowStep[];
  allow_private_to_public?: boolean;
  [key: string]: unknown;
}

export interface WorkflowRef {
  id: string;
  name: string;
  enabled: boolean;
}

export interface Workflow {
  id: string;
  name: string;
  description: string;
  enabled: boolean;
  version: number;
  definition: WorkflowDefinition;
  /** As written in the definition: `connection:owner/name`. */
  repositories: string[];
  /** What the references resolved to. */
  repository_ids: string[];
  created_at: number;
  updated_at: number;
}

/** What a save answers: the workflow as stored, with what the server found worth saying. */
export interface WorkflowSaved extends Workflow {
  warnings: string[];
}

export interface WorkflowVersion {
  version: number;
  definition: WorkflowDefinition;
  created_by: string;
  created_at: number;
}

export interface WorkflowTemplate {
  id: string;
  name: string;
  description: string;
  yaml: string;
  definition: WorkflowDefinition;
}

export interface Problem {
  path: string;
  message: string;
}

export interface Validation {
  problems: Problem[];
  warnings: string[];
}

export interface CatalogInput {
  name: string;
  type: string;
  description: string;
  required?: boolean;
  default?: Json;
  literal?: boolean;
  enum?: string[];
}

export interface CatalogStep {
  id: string;
  kind: 'agent' | 'action' | (string & {});
  description: string;
  kit?: string;
  reads?: boolean;
  writes?: boolean;
  inputs: CatalogInput[];
}

export interface CatalogEvent {
  name: string;
  description: string;
}

export interface Catalog {
  events: CatalogEvent[];
  steps: CatalogStep[];
  types: { name: string; description: string }[];
}

export type RunState = 'running' | 'waiting' | 'done' | 'skipped' | 'failed' | 'cancelled';

export interface RunItem {
  kind: 'issue' | 'pull' | (string & {});
  number: number;
  title: string;
  url: string;
}

/** What the model that decided a condition answered, kept before anything acted on it. */
export interface RunDecision {
  yes: boolean;
  probability: number;
  reason?: string;
  source?: string;
  model?: string;
  fallback?: boolean;
}

export interface Run {
  id: string;
  workflow_id: string;
  workflow_name: string;
  version: number;
  repository_id: string;
  item: RunItem;
  state: RunState;
  finally_state?: string;
  outcome?: string;
  reason?: string;
  end_step?: string;
  note?: string;
  problem?: string;
  problem_since?: number;
  decisions: Record<string, RunDecision>;
  automatic: boolean;
  author?: string;
  dry_run: boolean;
  imported?: boolean;
  parent_run_id?: string;
  created_at: number;
  updated_at: number;
  ended_at?: number;
}

export type RunStepState = 'pending' | 'running' | 'waiting' | 'done' | 'skipped' | 'failed' | 'cancelled' | (string & {});

export interface RunWait {
  cases: Cases;
  timeout: string;
  on_timeout: string;
}

export interface RunStep {
  id: string;
  /** `steps[2].repeat.steps[0]` or `finally[1]`. */
  path: string;
  /** Which round of a repeat, as text; absent outside repeats. */
  iteration?: string;
  step_id?: string;
  kind: string;
  uses?: string;
  state: RunStepState;
  outcome?: string;
  outputs: Record<string, unknown>;
  event?: Record<string, unknown>;
  preview?: Preview;
  inputs?: Record<string, unknown>;
  error?: string;
  note?: string;
  attempt: number;
  job_id?: string;
  deadline?: number;
  waits_for?: RunWait;
  started_at: number;
  finished_at?: number;
}

export interface RunDetail extends Run {
  steps: RunStep[];
}

export interface RunFilter {
  repositoryId?: string;
  workflowId?: string;
  state?: RunState;
}

export interface StartRunInput {
  workflowId: string;
  repository_id: string;
  kind: 'issue' | 'pull';
  number: number;
  dry_run: boolean;
}

/** Where an existing issue stands for a backfill: only `new` and `failed` can be started. */
export type BackfillStatus = 'new' | 'failed' | 'active' | 'done';

export interface BackfillItem {
  number: number;
  title: string;
  url: string;
  author: string;
  labels: string[];
  created_at: number;
  status: BackfillStatus;
  /** The run behind the status, absent for `new`. */
  run_id?: string;
}

export interface BackfillPlan {
  workflow_id: string;
  repository_id: string;
  /** The forge's listing stopped at its cap, so older issues are missing. */
  truncated: boolean;
  /** The most numbers one request may start. */
  max_batch: number;
  /** Newest first. */
  items: BackfillItem[];
}

export interface BackfillInput {
  workflowId: string;
  repository_id: string;
  numbers: number[];
  dry_run: boolean;
}

export interface BackfillResult {
  started: Run[];
  skipped: { number: number; reason: string }[];
}

export interface OutcomeWindow {
  step_id: string;
  uses: string;
  checked: number;
  before_workflows: number;
  pending: number;
  /** The step type's aggregate; null when nothing counts. For triage it is a TriageOutcomeSummary. */
  summary: unknown;
}

export interface WorkflowOutcomes {
  workflow_id: string;
  repository_id: string;
  days: number;
  delay_days: number;
  windows: OutcomeWindow[];
}

export interface ImportProblem {
  repository_id: string;
  repository: string;
  feature: string;
  issue?: number;
  message: string;
}

export interface ImportReport {
  at: number;
  workflows: { id: string; name: string; feature: string; mode: string; repositories: string[] }[];
  waiting_runs: number;
  ended_runs: number;
  handled_items: number;
  cancelled_jobs: number;
  problems: ImportProblem[];
}

export interface ImportState {
  done: boolean;
  report: ImportReport | null;
}
