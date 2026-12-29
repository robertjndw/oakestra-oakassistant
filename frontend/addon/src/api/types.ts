// Shapes of the admin API, copied from the Go handlers in internal/api: the handlers are the reference, so
// change them first and this file after.

export interface Me {
  username: string;
  admin: boolean;
}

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
  /** Empty means the endpoint's model for the step type. */
  model: string;
  /** Unix milliseconds. */
  last_polled_at?: number;
  last_error?: string;
  /** The last poll whose triggers met a cap on automatic runs. Kept when later polls go fine. */
  cap_skips?: CapSkips | null;
  created_at: number;
  updated_at: number;
}

export interface CapSkips {
  /** When it happened, unix milliseconds. */
  at: number;
  count: number;
  /** A sentence that names the cap and the issues or pull requests. */
  text: string;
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
  /** Model override per runner kit id (the step type's kit, such as review). */
  kit_models: Record<string, string>;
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
  kit_models?: Record<string, string>;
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
  /** Null for a job of a run that has no repository. */
  repository_id: string | null;
  /** The runner kit: review, triage, enrich, fix or agent. */
  kit: string;
  /** The run of a workflow this job belongs to; absent on old jobs of the removed features. */
  run_id?: string;
  /** fix only: which step of the fix this job is. */
  phase?: JobPhase;
  /** Null for a job of a run that has no item. */
  subject: JobSubject | null;
  state: JobState;
  error?: string;
  error_kind?: JobErrorKind;
  limits?: JobLimits;
  /** Unix milliseconds. */
  created_at: number;
  started_at?: number;
  finished_at?: number;
  dry_run: boolean;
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
  | 'workflow'
  | 'test_run'
  | (string & {});

export type SetupStatus = 'done' | 'todo' | 'failing' | 'blocked';

export interface SetupAction {
  kind: string;
  label?: string;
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

// Workflows. A definition is edited as the backend's canonical JSON; only the parts the settings form
// and the pickers read are typed, the rest passes through untouched.

export type Json = null | boolean | number | string | Json[] | { [key: string]: Json };

export interface Match {
  /** Names a trigger so its webhook address or schedule survives edits. */
  id?: string;
  event?: string;
  command?: string;
  on?: string;
  of?: string;
  from?: string[];
  /** `item_author`: only a comment of the item's own author (comment.created, never with a command). */
  by?: string;
  early?: boolean;
  once_per?: string;
  /** What an event type with inputs needs (cron, secret, form fields). */
  with?: Record<string, Json>;
  [key: string]: Json | undefined;
}

export type Cases = Record<string, Match[]>;

/** Where a repository trigger listens and what it listens for. */
export interface RepositoryTrigger {
  /** `connection:owner/name`; empty in a draft or a template. */
  repositories: string[];
  /** The events and commands that start a run, as matchers without id and with. */
  events: Match[];
}

/**
 * One trigger node: either `repository` (repositories and the events inside them) or `event` (an
 * event without an item: webhook, schedule, manual). `id` and `if` may stand next to either.
 */
export interface Trigger {
  id?: string;
  repository?: RepositoryTrigger;
  event?: string;
  /** What an event type with inputs needs (cron, secret, form fields). */
  with?: Record<string, Json>;
  [key: string]: unknown;
}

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

/** One arm of a branch: the first whose `if` holds runs. */
export interface BranchCase {
  name: string;
  if?: Condition;
  steps: WorkflowStep[];
}

/** One lane of a parallel block; all lanes must finish. */
export interface ParallelLane {
  name: string;
  steps: WorkflowStep[];
}

export interface WorkflowStep {
  id?: string;
  uses?: string;
  with?: Record<string, Json>;
  if?: Condition;
  wait?: { for: Cases; timeout: string; on_timeout?: string; message?: string };
  /** A pause: a whole number plus m, h or d (`2h`), or a template built from settings (`{{ settings.hours }}h`). */
  delay?: string;
  repeat?: { max: number; until?: Condition; cancel_on?: Cases; steps: WorkflowStep[] };
  end?: { state: string; outcome?: string; reason?: string };
  branch?: { cases: BranchCase[]; else?: WorkflowStep[] };
  parallel?: { lanes: ParallelLane[] };
  on_failure?: string;
  [key: string]: unknown;
}

export interface WorkflowDefinition {
  name: string;
  description?: string;
  triggers: Trigger[];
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

/** A trigger without an item as the workflow page shows it. The secret itself is never returned. */
export interface TriggerInfo {
  /** The trigger's id, else its event and place (`webhook.received#0`). It may hold `#`. */
  key: string;
  event: string;
  /** The address a webhook is called at; absent for other triggers or when the server knows no public address. */
  url?: string;
  has_secret: boolean;
  needs_secret: boolean;
  min_secret?: number;
  next_due_at?: number;
  last_error?: string;
  last_fired_at?: number;
}

export interface Workflow {
  id: string;
  /** Only the triggers without an item (webhook, schedule, manual); empty or absent otherwise. */
  triggers?: TriggerInfo[];
  name: string;
  description: string;
  enabled: boolean;
  version: number;
  definition: WorkflowDefinition;
  /** As written in the definition: `connection:owner/name`. */
  repositories: string[];
  /** What the references resolved to. */
  repository_ids: string[];
  /** The workflows that start or call this one by its name; only on the workflow's own route. */
  used_by?: { id: string; name: string }[];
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
  /** The domain it is listed under (Code, Issues, ...); absent from older servers. */
  category?: string;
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
  /** The canonical definition, present whenever the text could be decoded, even with problems. */
  definition?: WorkflowDefinition;
  /** The same as YAML, under the same condition. */
  yaml?: string;
}

export interface AssistMessage {
  role: 'user' | 'assistant';
  content: string;
}

/** Oldest first, the last one the user's. The server keeps no conversation, so every turn carries all of it. */
export interface AssistRequest {
  messages: AssistMessage[];
  /** The draft or the last proposal, which a follow-up changes. */
  definition?: WorkflowDefinition;
}

export interface AssistQuestion {
  topic?: string;
  question: string;
  /** What the assistant went with in its draft; leaving the question alone keeps it. */
  assumption?: string;
  options?: string[];
  /** The trigger or step the question is about, such as `steps[1]`. */
  path?: string;
}

export interface AssistReply {
  message: string;
  /** Missing when the assistant only asked. May still have problems after its last repair round. */
  definition?: WorkflowDefinition;
  yaml?: string;
  questions: AssistQuestion[];
  problems: Problem[];
  warnings: string[];
  attempts: number;
  model: string;
}

export interface CatalogInput {
  name: string;
  type: string;
  description: string;
  required?: boolean;
  default?: Json;
  literal?: boolean;
  fenced?: boolean;
  verbatim?: boolean;
  enum?: string[];
  min?: number;
  max?: number;
  max_length?: number;
  max_items?: number;
  format?: string;
  /** A key of what the step writes: two steps in different lanes of one parallel may not give it the same value. */
  exclusive?: boolean;
}

/** One typed output of a step type or field of an object type, read as `steps.<id>.<name>`. */
export interface CatalogOutput {
  name: string;
  type: string;
  description: string;
  enum?: string[];
  rendered?: boolean;
  /** The output exists only when that input (or its default) has this value. */
  requires?: { input: string; value: string };
}

export interface CatalogStep {
  id: string;
  kind: 'agent' | 'action' | (string & {});
  title?: string;
  /** Groups the palette. */
  category: string;
  /** A lucide icon name. */
  icon?: string;
  description: string;
  /** What the step needs to run: an `item`, a `repository`, or nothing. */
  needs?: 'item' | 'repository' | (string & {});
  kit?: string;
  reads?: boolean;
  writes?: boolean;
  /** Does more on the forge than write comments: adds labels, assigns, opens pull requests. */
  changes?: boolean;
  inputs: CatalogInput[];
  outputs?: CatalogOutput[];
  outcomes?: string[];
  dynamic_output?: string;
  /** Ready-made ways to use the step type, each a set of inputs the author then edits. */
  presets?: CatalogPreset[];
}

export interface CatalogPreset {
  id: string;
  title: string;
  description: string;
  icon?: string;
  with: Record<string, Json>;
}

/** A tab of the step palette: the step categories it holds, in order. */
export interface CatalogGroup {
  id: string;
  title: string;
  categories: string[];
}

export interface CatalogEvent {
  name: string;
  title?: string;
  category?: string;
  icon?: string;
  description: string;
  forge_event?: string;
  item?: string;
  sender?: boolean;
  watched?: boolean;
  target?: string;
  rerun?: boolean;
  /** Where it comes from: repository, workflow, webhook, schedule, manual or dashboard. Only the first two have an issue or pull request. */
  source?: string;
  inputs?: CatalogInput[];
  /** What event.* holds in a run of an event without an item. */
  fields?: CatalogOutput[];
  /** A trigger on it must have an id, because something outside the definition belongs to it. */
  needs_id?: boolean;
  /** Answered with a button on the run's page: only in a wait's cases, without of or from. */
  dashboard?: boolean;
}

/** What a builder offers as a trigger node: Repository first, then one per trigger without an item. */
export interface CatalogTrigger {
  id: string;
  title: string;
  description: string;
  icon?: string;
  category: string;
  /** The event types this node starts runs on. */
  events: string[];
  /** What has to exist before it can be used. */
  requires?: 'connection' | (string & {});
}

export interface Catalog {
  triggers: CatalogTrigger[];
  events: CatalogEvent[];
  steps: CatalogStep[];
  groups: CatalogGroup[];
  types: { name: string; description: string; fields?: CatalogOutput[] }[];
  settings?: { name: string; description: string; max_length?: number; max_items?: number }[];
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

/** What started a run; the server always says. */
export interface RunStartedBy {
  kind: 'event' | 'command' | 'webhook' | 'schedule' | 'manual' | 'workflow' | 'backfill' | (string & {});
  name: string;
  /** The id of the webhook, schedule or manual trigger of the workflow, for those kinds. */
  trigger?: string;
}

export interface Run {
  id: string;
  workflow_id: string;
  workflow_name: string;
  version: number;
  /** Empty for a run of a workflow without an item. */
  repository_id: string;
  item: RunItem | null;
  /** The event that started the run; for a run without an item, the one thing that says what it was about. */
  trigger_event?: string;
  started_by: RunStartedBy;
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
  parent_run_id?: string;
  /** What a live run waits for, on lists only: an admin's answer on its page, an event, or a delay to pass. */
  waiting?: RunWaiting;
  /** The run ended done with every step skipped, on lists only. */
  nothing_done?: boolean;
  /** The first values of the form it was started with, on lists and for admins only. */
  started_with?: string;
  created_at: number;
  updated_at: number;
  ended_at?: number;
}

export interface RunWaiting {
  kind: 'dashboard' | 'event' | 'delay' | (string & {});
  deadline?: number;
}

export type RunStepState = 'pending' | 'running' | 'waiting' | 'done' | 'skipped' | 'failed' | 'cancelled' | (string & {});

export interface RunWait {
  cases: Cases;
  timeout: string;
  on_timeout: string;
  /** The wait's message, rendered when it opened. Plain text that may carry what a model or a webhook wrote. */
  message?: string;
  /** The cases an admin answers with a button on the run's page, sorted. */
  answers?: string[];
}

/** An admin's answer to an open wait from the run's page. */
export interface RunAnswer {
  /** The wait's step id. */
  step: string;
  case: string;
  note?: string;
}

/** What an agent step's job used against its limits. */
export interface StepUsage {
  model?: string;
  /** Set when the job was given a decision model at launch. */
  decision_model?: string;
  tokens_used: number;
  /** 0 before the job's first launch, as `max_turns`. */
  token_ceiling: number;
  turns_used: number;
  max_turns: number;
  /** 0 until the job has started and finished. */
  duration_ms: number;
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
  /** What the step's agent used; set once the step has a job. */
  usage?: StepUsage;
  /** Where the job of an agent step stands while the step has not ended. */
  job?: { state: JobState; attempt: number; error?: string };
  deadline?: number;
  waits_for?: RunWait;
  started_at: number;
  finished_at?: number;
}

/** The event a run was started by, as its steps read it under `event`: a form's `inputs`, a webhook's `body`, a comment. */
export interface RunEvent {
  name: string;
  data: Record<string, unknown>;
  /** Values were cut or left out because they are too large to show. */
  truncated: boolean;
}

export interface RunDetail extends Run {
  steps: RunStep[];
  /** For admins only: it can hold what an outside service or a form sent. */
  event?: RunEvent;
}

export interface RunFilter {
  repositoryId?: string;
  workflowId?: string;
  state?: RunState;
  /** The most runs to list, newest first; the backend's own bound without it. */
  limit?: number;
}

export interface StartRunInput {
  workflowId: string;
  repository_id: string;
  kind: 'issue' | 'pull';
  number: number;
  dry_run: boolean;
}

/** A run of a workflow without an item: from a trigger's key, a form's inputs or a sample webhook body. */
export interface StartItemLessRunInput {
  workflowId: string;
  trigger?: string;
  inputs?: Record<string, Json>;
  body?: Json;
  dry_run: boolean;
}

/** One refused field of a manual run: `inputs.<name>`, `body` or `trigger`. */
export interface FieldProblem {
  field: string;
  message: string;
}

/** Where an existing issue or pull request stands for a backfill: only `new` and `failed` can be started. */
export type BackfillStatus = 'new' | 'failed' | 'active' | 'done';

export interface BackfillItem {
  number: number;
  title: string;
  url: string;
  author: string;
  labels: string[];
  created_at: number;
  /** Only ever set on a pull request. */
  draft?: boolean;
  status: BackfillStatus;
  /** The run behind the status, absent for `new`. */
  run_id?: string;
}

export interface BackfillPlan {
  workflow_id: string;
  repository_id: string;
  kind: 'issue' | 'pull';
  /** The forge's listing stopped at its cap, so older items are missing. */
  truncated: boolean;
  /** The most numbers one request may start. */
  max_batch: number;
  /** Newest first. */
  items: BackfillItem[];
}

export interface BackfillInput {
  workflowId: string;
  repository_id: string;
  kind: 'issue' | 'pull';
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

export type IntegrationKind = 'http' | 'slack' | 'mattermost' | 'discord';
export type IntegrationAuth = 'none' | 'bearer' | 'basic' | 'header';

/** The secret itself is never returned; for a chat kind base_url is only the webhook's scheme and host. */
export interface Integration {
  id: string;
  name: string;
  kind: IntegrationKind;
  base_url: string;
  auth: IntegrationAuth;
  username: string;
  header_name: string;
  has_secret: boolean;
  allow_private_network: boolean;
  created_at: number;
  updated_at: number;
}

export interface IntegrationInput {
  name: string;
  kind: IntegrationKind;
  base_url?: string;
  auth?: IntegrationAuth;
  username?: string;
  header_name?: string;
  secret?: string;
  allow_private_network?: boolean;
}

export interface IntegrationTestResult {
  ok: boolean;
  status?: number;
  message: string;
}
