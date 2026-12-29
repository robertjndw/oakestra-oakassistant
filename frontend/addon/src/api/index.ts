import {
  describeError,
  type AddonClient,
  useAddonClient,
  useAddonMutation,
  useAddonQueryKey,
} from '@oakestra/dashboard-sdk';
import { keepPreviousData, type QueryKey, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { useMemo, useState } from 'react';

import type {
  AssistReply,
  AssistRequest,
  BackfillInput,
  BackfillPlan,
  BackfillResult,
  Catalog,
  Check,
  Connection,
  ConnectionInput,
  DecisionVerifyResult,
  Job,
  JobDetail,
  LLMEndpoint,
  Integration,
  IntegrationInput,
  IntegrationTestResult,
  LLMEndpointInput,
  Me,
  Platform,
  ProbeModelsInput,
  ProbeModelsResult,
  RegistrationForm,
  RegistrationInput,
  Repository,
  RepositoryLabel,
  RepositoryPatch,
  Run,
  RunAnswer,
  RunDetail,
  RunFilter,
  Settings,
  Setup,
  SetupStep,
  StartItemLessRunInput,
  StartRunInput,
  FieldProblem,
  SyncResult,
  Validation,
  Workflow,
  WorkflowDefinition,
  WorkflowOutcomes,
  WorkflowSaved,
  WorkflowTemplate,
  WorkflowVersion,
} from './types';

export type * from './types';

/**
 * The backend words a validation failure as one 422 whose message is "field: text" (dotted for
 * nested fields, `workflows[1]`), not as a field map, so the SDK client finds no
 * `fieldErrors` in it. They are added here, which is what lets a schema form put the text at
 * its field.
 */
function liftFieldError(error: unknown): never {
  const field = fieldOf(error);
  if (field && typeof error === 'object' && error !== null && !('fieldErrors' in error && error.fieldErrors)) {
    (error as { fieldErrors?: Record<string, string[]> }).fieldErrors = { [field.field]: [field.message] };
  }
  throw error;
}

/** A 409: what the action was about changed since it was read. */
export const isConflict = (error: unknown): boolean => (error as { status?: number } | null)?.status === 409;

/** `{ field, message }` of a 422 worded "field: message", else undefined. */
export function fieldOf(error: unknown): { field: string; message: string } | undefined {
  if (typeof error !== 'object' || error === null || (error as { status?: unknown }).status !== 422) return undefined;
  const match = /^([a-z][a-z0-9_.[\]]*): (.+)$/s.exec((error as { message?: string }).message ?? '');
  return match ? { field: match[1] as string, message: match[2] as string } : undefined;
}

const enc = encodeURIComponent;


/** The typed backend calls on top of the SDK's JSON client. */
export function createClient(json: AddonClient) {
  const get = <T>(path: string, signal?: AbortSignal, query?: Record<string, string | number | undefined>) =>
    json.get<T>(path, { signal, query });
  const post = <T>(path: string, body?: unknown) => json.post<T>(path, { body }).catch(liftFieldError);
  const patch = <T>(path: string, body: unknown) => json.patch<T>(path, { body }).catch(liftFieldError);
  const put = <T>(path: string, body: unknown) => json.put<T>(path, { body }).catch(liftFieldError);
  const del = (path: string) => json.delete<void>(path);
  return {
    me: (signal?: AbortSignal) => get<Me>('/v1/me', signal),

    setup: (signal?: AbortSignal) => get<Setup>('/v1/setup', signal),
    verifyStep: (id: string) => post<SetupStep>(`/v1/setup/${enc(id)}/verify`),

    platforms: (signal?: AbortSignal) => get<Platform[]>('/v1/platforms', signal),
    connections: (signal?: AbortSignal) => get<Connection[]>('/v1/connections', signal),
    registrationUrl: (v: { kind?: string; org: string; name: string; isPublic: boolean; baseUrl?: string }) =>
      get<{ url: string }>('/v1/connections/registration-url', undefined, {
        kind: v.kind,
        org: v.org.trim(),
        name: v.name.trim() || undefined,
        public: String(v.isPublic),
        base_url: v.baseUrl,
      }),
    registration: (input: RegistrationInput) => post<RegistrationForm>('/v1/connections/registration', input),
    completeRegistration: (code: string, state: string) =>
      post<Connection>('/v1/connections/registration/complete', { code, state }),
    createConnection: (input: ConnectionInput & { kind?: string }) => post<Connection>('/v1/connections', input),
    updateConnection: (id: string, input: Partial<ConnectionInput>) =>
      patch<Connection>(`/v1/connections/${enc(id)}`, input),
    deleteConnection: (id: string) => del(`/v1/connections/${enc(id)}`),
    syncConnection: (id: string) => post<SyncResult>(`/v1/connections/${enc(id)}/sync`),
    verifyConnection: (id: string) =>
      post<{ checks: Check[] }>(`/v1/connections/${enc(id)}/verify`),

    repositories: (signal?: AbortSignal) => get<Repository[]>('/v1/repositories', signal),
    updateRepository: (id: string, changes: RepositoryPatch) =>
      patch<Repository>(`/v1/repositories/${enc(id)}`, changes),
    deleteRepository: (id: string) => del(`/v1/repositories/${enc(id)}`),
    verifyRepository: (id: string) =>
      post<{ checks: Check[] }>(`/v1/repositories/${enc(id)}/verify`),

    llmEndpoints: (signal?: AbortSignal) => get<LLMEndpoint[]>('/v1/llm-endpoints', signal),
    createLLMEndpoint: (input: LLMEndpointInput) => post<LLMEndpoint>('/v1/llm-endpoints', input),
    updateLLMEndpoint: (id: string, input: Partial<LLMEndpointInput>) =>
      patch<LLMEndpoint>(`/v1/llm-endpoints/${enc(id)}`, input),
    deleteLLMEndpoint: (id: string) => del(`/v1/llm-endpoints/${enc(id)}`),
    verifyLLMEndpoint: (id: string) =>
      post<{ checks: Check[] }>(`/v1/llm-endpoints/${enc(id)}/verify`),
    verifyDecision: (id: string) =>
      post<DecisionVerifyResult>(`/v1/llm-endpoints/${enc(id)}/verify-decision`),
    probeModels: (input: ProbeModelsInput) =>
      post<ProbeModelsResult>('/v1/llm-endpoints/probe-models', input),

    integrations: (signal?: AbortSignal) => get<Integration[]>('/v1/integrations', signal),
    createIntegration: (input: IntegrationInput) => post<Integration>('/v1/integrations', input),
    updateIntegration: (id: string, input: Partial<Omit<IntegrationInput, 'kind'>>) =>
      patch<Integration>(`/v1/integrations/${enc(id)}`, input),
    deleteIntegration: (id: string) => del(`/v1/integrations/${enc(id)}`),
    testIntegration: (id: string, path?: string) =>
      post<IntegrationTestResult>(`/v1/integrations/${enc(id)}/test`, path ? { path } : {}),

    job: (id: string, signal?: AbortSignal) => get<JobDetail>(`/v1/jobs/${enc(id)}`, signal),
    cancelJob: (id: string) => post<Job>(`/v1/jobs/${enc(id)}/cancel`),
    repositoryLabels: (repositoryId: string, signal?: AbortSignal) =>
      get<{ labels: RepositoryLabel[] }>(`/v1/repositories/${enc(repositoryId)}/labels`, signal).then((r) => r.labels),

    workflowTemplates: (signal?: AbortSignal) => get<WorkflowTemplate[]>('/v1/workflow-templates', signal),
    workflowCatalog: (signal?: AbortSignal) => get<Catalog>('/v1/workflow-catalog', signal),
    workflows: (signal?: AbortSignal) => get<Workflow[]>('/v1/workflows', signal),
    workflow: (id: string, signal?: AbortSignal) => get<Workflow>(`/v1/workflows/${enc(id)}`, signal),
    workflowVersions: (id: string, signal?: AbortSignal) => get<WorkflowVersion[]>(`/v1/workflows/${enc(id)}/versions`, signal),
    workflowVersion: (id: string, version: number, signal?: AbortSignal) => get<WorkflowVersion>(`/v1/workflows/${enc(id)}/versions/${version}`, signal),
    /** The canonical YAML of a version, as text. */
    exportWorkflow: (id: string, version?: number, signal?: AbortSignal) =>
      get<string>(`/v1/workflows/${enc(id)}/export`, signal, { version }),
    createWorkflow: (body: { definition?: WorkflowDefinition; yaml?: string; enabled?: boolean }) =>
      post<WorkflowSaved>('/v1/workflows', body),
    validateWorkflow: (body: { definition?: WorkflowDefinition; yaml?: string }) =>
      post<Validation>('/v1/workflows/validate', body),
    assistWorkflow: (body: AssistRequest) => post<AssistReply>('/v1/workflows/assist', body),
    saveWorkflow: (id: string, body: { definition?: WorkflowDefinition; yaml?: string; base_version: number; enabled?: boolean }) =>
      put<WorkflowSaved>(`/v1/workflows/${enc(id)}`, body),
    deleteWorkflow: (id: string) => del(`/v1/workflows/${enc(id)}`),
    setWorkflowEnabled: (id: string, enabled: boolean) =>
      post<Workflow>(`/v1/workflows/${enc(id)}/${enabled ? 'enable' : 'disable'}`),
    /** The key may hold `#`, which would otherwise start a URL fragment. The secret goes in the body, never the URL. */
    setTriggerSecret: (workflowId: string, key: string, secret: string) =>
      put<void>(`/v1/workflows/${enc(workflowId)}/triggers/${enc(key)}/secret`, { secret }),
    startRun: ({ workflowId, ...body }: StartRunInput | StartItemLessRunInput) => post<RunDetail>(`/v1/workflows/${enc(workflowId)}/runs`, body),
    backfillPlan: (workflowId: string, repositoryId: string, kind: BackfillPlan['kind'], signal?: AbortSignal) =>
      get<BackfillPlan>(`/v1/workflows/${enc(workflowId)}/backfill`, signal, { repository_id: repositoryId, kind }),
    backfill: ({ workflowId, ...body }: BackfillInput) =>
      post<BackfillResult>(`/v1/workflows/${enc(workflowId)}/backfill`, body),
    workflowOutcomes: (workflowId: string, repositoryId: string, days: number, signal?: AbortSignal) =>
      get<WorkflowOutcomes>(`/v1/workflows/${enc(workflowId)}/outcomes`, signal, { repository_id: repositoryId, days }),

    runs: (filter: RunFilter, signal?: AbortSignal) =>
      get<Run[]>('/v1/runs', signal, { repository_id: filter.repositoryId, workflow_id: filter.workflowId, state: filter.state, limit: filter.limit }),
    run: (id: string, signal?: AbortSignal) => get<RunDetail>(`/v1/runs/${enc(id)}`, signal),
    retryRun: (id: string) => post<RunDetail>(`/v1/runs/${enc(id)}/retry`),
    cancelRun: (id: string) => post<RunDetail>(`/v1/runs/${enc(id)}/cancel`),
    answerRun: (id: string, answer: RunAnswer) => post<RunDetail>(`/v1/runs/${enc(id)}/answer`, answer),

    settings: (signal?: AbortSignal) => get<Settings>('/v1/settings', signal),
    saveSettings: (changes: Settings) => patch<Settings>('/v1/settings', changes),
  };
}

export type Client = ReturnType<typeof createClient>;

export function useClient(): Client {
  const json = useAddonClient();
  return useMemo(() => createClient(json), [json]);
}

const POLL_MS = 10_000;
const ACTIVE_JOB_POLL_MS = 3_000;

const ACTIVE_STATES = new Set(['queued', 'launching', 'running']);
export const isActiveJob = (state: string) => ACTIVE_STATES.has(state);

export const useMe = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('me'),
    queryFn: ({ signal }) => client.me(signal),
    staleTime: 60_000,
  });
};

/** False until /me has answered, so admin controls stay hidden rather than failing with a 403. */
export const useIsAdmin = (): boolean => useMe().data?.admin ?? false;

export const useSetup = (options: { enabled?: boolean; retryOnMount?: boolean } = {}) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('setup'),
    queryFn: ({ signal }) => client.setup(signal),
    // The backend caches verifications for a few seconds; asking more often only repeats them.
    staleTime: 10_000,
    ...options,
  });
};

// The registry only changes with a backend release.
export const usePlatforms = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('platforms'),
    queryFn: ({ signal }) => client.platforms(signal),
    staleTime: Infinity,
  });
};

export const useConnections = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({ queryKey: key('connections'), queryFn: ({ signal }) => client.connections(signal) });
};

/**
 * The repositories a connection can see. It is a POST on the backend (it calls the forge
 * with the connection's credentials), so it is only asked for admins and not refetched on focus.
 */
const useDiscoveryQuery = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return (connectionId: string | undefined, enabled: boolean) => ({
    queryKey: key('discovery', connectionId ?? ''),
    queryFn: () => client.syncConnection(connectionId as string),
    enabled: enabled && !!connectionId,
    staleTime: 30_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
};

export const useDiscovery = (connectionId: string | undefined, enabled: boolean) => useQuery(useDiscoveryQuery()(connectionId, enabled));

/** The listings of several connections side by side, in the order of the ids. */
export const useDiscoveries = (connectionIds: readonly string[]) => {
  const query = useDiscoveryQuery();
  return useQueries({ queries: connectionIds.map((id) => query(id, true)) });
};

export const useRepositories = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('repositories'),
    queryFn: ({ signal }) => client.repositories(signal),
    refetchInterval: POLL_MS,
  });
};

/** One repository out of the polled list, `null` when there is none with this id. */
export const useRepository = (id: string | undefined) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('repositories'),
    queryFn: ({ signal }) => client.repositories(signal),
    refetchInterval: POLL_MS,
    select: (list) => list.find((r) => r.id === id) ?? null,
  });
};

export const useLLMEndpoints = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('llm-endpoints'),
    queryFn: ({ signal }) => client.llmEndpoints(signal),
  });
};

export const useIntegrations = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('integrations'),
    queryFn: ({ signal }) => client.integrations(signal),
  });
};

const ACTIVE_RUN_STATES = new Set(['running', 'waiting']);
/** Runs that can still change: a waiting one is polled too, since events end its wait. */
export const isLiveRun = (state: string) => ACTIVE_RUN_STATES.has(state);

/** Pass `poll: false` to fetch the list without refreshing it on a timer. */
export const useRuns = (filter: RunFilter = {}, { poll = true }: { poll?: boolean } = {}) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('runs', filter.repositoryId ?? '', filter.workflowId ?? '', filter.state ?? '', String(filter.limit ?? '')),
    queryFn: ({ signal }) => client.runs(filter, signal),
    placeholderData: keepPreviousData,
    refetchInterval: (query) => (!poll ? false : query.state.data?.some((r) => r.state === 'running') ? ACTIVE_JOB_POLL_MS : POLL_MS),
  });
};

export const useRun = (id: string | undefined) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('run', id ?? ''),
    queryFn: ({ signal }) => client.run(id as string, signal),
    enabled: !!id,
    refetchInterval: (query) => {
      if (query.state.status === 'error') return false;
      const state = query.state.data?.state;
      if (!state) return 2_000;
      // A waiting run changes when an event arrives, which the poller finds every minute or so.
      return state === 'running' ? 2_000 : state === 'waiting' ? POLL_MS : false;
    },
  });
};

// The templates only change with a backend release.
export const useWorkflowTemplates = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({ queryKey: key('workflow-templates'), queryFn: ({ signal }) => client.workflowTemplates(signal), staleTime: Infinity });
};

export const useWorkflowCatalog = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({ queryKey: key('workflow-catalog'), queryFn: ({ signal }) => client.workflowCatalog(signal), staleTime: Infinity });
};

export const useWorkflows = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('workflows'),
    queryFn: ({ signal }) => client.workflows(signal),
    refetchInterval: POLL_MS,
  });
};

/** One workflow by id. Not polled: the mutations that change it refresh it. */
export const useWorkflow = (id: string | undefined) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('workflow', id ?? ''),
    queryFn: ({ signal }) => client.workflow(id as string, signal),
    enabled: !!id,
  });
};

export const useWorkflowVersions = (id: string | undefined) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('workflow-versions', id ?? ''),
    queryFn: ({ signal }) => client.workflowVersions(id as string, signal),
    enabled: !!id,
  });
};

/** One version of a workflow, also of a deleted one: what a run pinned. Versions never change, so it is never refetched. */
export const useWorkflowVersion = (id: string | undefined, version: number | undefined) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('workflow-version', id ?? '', String(version ?? '')),
    queryFn: ({ signal }) => client.workflowVersion(id as string, version as number, signal),
    enabled: !!id && version !== undefined,
    staleTime: Infinity,
  });
};

/** The YAML of one version. Not refetched on focus, so the text and the version it was read at stay a pair. */
export const useWorkflowExport = (id: string | undefined, version?: number) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('workflow-export', id ?? '', String(version ?? 'current')),
    queryFn: ({ signal }) => client.exportWorkflow(id as string, version, signal),
    enabled: !!id,
    refetchOnWindowFocus: false,
    staleTime: 0,
  });
};

/**
 * Reads the code host on every fetch, so it only runs while the dialog is open, never polls and is
 * dropped soon after: the dialog should always start from what the forge says now.
 */
export const useBackfillPlan = (workflowId: string, repositoryId: string, kind: BackfillPlan['kind'], enabled: boolean) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('backfill', workflowId, repositoryId, kind),
    queryFn: ({ signal }) => client.backfillPlan(workflowId, repositoryId, kind, signal),
    enabled,
    staleTime: 0,
    gcTime: 30_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
};

/** Outcomes are checked once a day at most, so there is no polling and no refetch on focus. */
export const useWorkflowOutcomes = (workflowId: string, repositoryId: string, days: number) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('outcomes', workflowId, repositoryId, String(days)),
    queryFn: ({ signal }) => client.workflowOutcomes(workflowId, repositoryId, days, signal),
    enabled: !!repositoryId,
    staleTime: 5 * 60_000,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData,
  });
};

/** `poll: false` reads the record once, for a summary that does not follow a live step. */
export const useJob = (id: string | undefined, { poll = true }: { poll?: boolean } = {}) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('job', id ?? ''),
    queryFn: ({ signal }) => client.job(id as string, signal),
    enabled: !!id,
    refetchInterval: (query) => {
      // A failed fetch (gone, forbidden) would otherwise be retried every two seconds forever.
      if (!poll || query.state.status === 'error') return false;
      const state = query.state.data?.state;
      return !state || isActiveJob(state) ? 2_000 : false;
    },
  });
};

export const useSettings = () => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({ queryKey: key('settings'), queryFn: ({ signal }) => client.settings(signal) });
};

/**
 * Every change can alter what the setup checklist sees, so every mutation refreshes it.
 * `errorMessage` is the toast title for actions without a place to show their failure (a switch
 * in a list row); everything else shows the error next to the form it belongs to and passes
 * false, so nothing is toasted twice.
 */
function useApiMutation<V, R>(
  run: (client: Client, variables: V) => Promise<R>,
  options: {
    invalidate: string[];
    success?: (result: R, variables: V) => string;
    errorMessage?: string;
  },
) {
  const client = useClient();
  const key = useAddonQueryKey();
  const keys: QueryKey[] = [...options.invalidate, 'setup'].map((part) => key(part));
  return useAddonMutation({
    mutationFn: (variables: V) => run(client, variables),
    errorMessage: options.errorMessage ?? false,
    invalidate: keys,
    success: options.success,
  });
}

export const errorText = (error: unknown): string => describeError(error);

/**
 * Runs one setup step's verification and refreshes everything the step may have changed. The
 * returned step is the backend's verdict, which callers show without waiting for the refetch.
 */
export const useVerifyStep = () =>
  useApiMutation((c, id: string) => c.verifyStep(id), {
    invalidate: ['connections', 'repositories', 'llm-endpoints', 'discovery'],
  });

export const useRegistrationUrl = () =>
  useApiMutation((c, v: { kind?: string; org: string; name: string; isPublic: boolean; baseUrl?: string }) => c.registrationUrl(v), {
    invalidate: [],
  });

export const useRegistration = () =>
  useApiMutation((c, input: RegistrationInput) => c.registration(input), { invalidate: [] });

/** Hands the forge's one-time code to the backend, which fetches the registration's credentials and stores them. */
export const useCompleteRegistration = () =>
  useApiMutation((c, v: { code: string; state: string }) => c.completeRegistration(v.code, v.state), {
    invalidate: ['connections', 'discovery'],
    success: (connection) => `${connection.name} connected`,
  });

export const useSaveConnection = () =>
  useApiMutation(
    (c, v: { id?: string; kind?: string; input: ConnectionInput }) =>
      v.id ? c.updateConnection(v.id, v.input) : c.createConnection({ ...(v.kind ? { kind: v.kind } : {}), ...v.input }),
    {
      invalidate: ['connections', 'discovery'],
      success: (connection) => `Account ${connection.name} saved`,
    },
  );

export const useDeleteConnection = () =>
  useApiMutation((c, connection: Connection) => c.deleteConnection(connection.id), {
    invalidate: ['connections', 'discovery'],
    success: (_, connection) => `Account ${connection.name} deleted`,
  });

export const useVerifyConnection = () =>
  useApiMutation((c, id: string) => c.verifyConnection(id), { invalidate: ['connections'] });

export const useSyncConnection = () =>
  useApiMutation((c, id: string) => c.syncConnection(id), {
    invalidate: ['connections', 'discovery'],
  });

export const useUpdateRepository = () =>
  useApiMutation((c, v: { id: string; patch: RepositoryPatch }) => c.updateRepository(v.id, v.patch), {
    invalidate: ['repositories'],
    success: (repository) => `Saved ${repository.full_name}`,
  });

export const useDeleteRepository = () =>
  useApiMutation((c, repository: Repository) => c.deleteRepository(repository.id), {
    invalidate: ['repositories', 'runs', 'discovery', 'workflows', 'workflow', 'workflow-versions', 'workflow-export'],
    success: (_, repository) => `Repository ${repository.full_name} removed`,
  });

export const useVerifyRepository = () =>
  useApiMutation((c, id: string) => c.verifyRepository(id), { invalidate: ['repositories'] });

export const useSaveLLMEndpoint = () =>
  useApiMutation(
    (c, v: { id?: string; input: Partial<LLMEndpointInput> & Pick<LLMEndpointInput, 'name' | 'base_url' | 'default_model'> }) =>
      v.id ? c.updateLLMEndpoint(v.id, v.input) : c.createLLMEndpoint(v.input),
    {
      invalidate: ['llm-endpoints'],
      success: (endpoint) => `Model server ${endpoint.name} saved`,
    },
  );

/**
 * The models of a stored endpoint, asked with its stored key. A POST on the backend (it calls
 * the model server), so it is not refetched on focus and a failure is not retried.
 */
export const useEndpointModels = (endpoint: LLMEndpoint | undefined, enabled: boolean) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('models', endpoint?.id ?? '', endpoint?.base_url ?? ''),
    queryFn: () => client.probeModels({ base_url: endpoint?.base_url ?? '', endpoint_id: endpoint?.id }),
    enabled: enabled && !!endpoint,
    staleTime: 30_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
};

/** Asks a model server for its models before any endpoint exists; nothing is saved. */
export const useProbeModels = () => {
  const client = useClient();
  return useAddonMutation({
    mutationFn: (input: ProbeModelsInput) => client.probeModels(input),
    errorMessage: false,
  });
};

export const useMakeDefaultEndpoint = () =>
  useApiMutation((c, endpoint: LLMEndpoint) => c.updateLLMEndpoint(endpoint.id, { is_default: true }), {
    invalidate: ['llm-endpoints'],
    success: (endpoint) => `${endpoint.name} is now the default`,
    errorMessage: 'Could not change the default',
  });

export const useDeleteLLMEndpoint = () =>
  useApiMutation((c, endpoint: LLMEndpoint) => c.deleteLLMEndpoint(endpoint.id), {
    invalidate: ['llm-endpoints'],
    success: (_, endpoint) => `Model server ${endpoint.name} deleted`,
  });

export const useSaveIntegration = () =>
  useApiMutation(
    (c, v: { id?: string; input: IntegrationInput }) => {
      if (!v.id) return c.createIntegration(v.input);
      const { kind: _kind, ...changes } = v.input;
      return c.updateIntegration(v.id, changes);
    },
    { invalidate: ['integrations'], success: (integration) => `Service ${integration.name} saved` },
  );

export const useDeleteIntegration = () =>
  useApiMutation((c, integration: Integration) => c.deleteIntegration(integration.id), {
    invalidate: ['integrations'],
    success: (_, integration) => `Service ${integration.name} deleted`,
  });

export const useTestIntegration = () =>
  useApiMutation((c, v: { id: string; path?: string }) => c.testIntegration(v.id, v.path), { invalidate: [] });

export const useVerifyLLMEndpoint = () =>
  useApiMutation((c, id: string) => c.verifyLLMEndpoint(id), { invalidate: ['llm-endpoints'] });

/** Sets or clears (empty string) the decision model of an endpoint; the backend clears it on every other one. */
export const useSetDecisionModel = () =>
  useApiMutation((c, v: { id: string; model: string }) => c.updateLLMEndpoint(v.id, { decision_model: v.model }), {
    invalidate: ['llm-endpoints'],
  });

export const useVerifyDecision = () =>
  useApiMutation((c, id: string) => c.verifyDecision(id), { invalidate: ['llm-endpoints'] });

/**
 * The repository's labels for the pickers. Every fetch reads the forge, so it is not repeated within
 * a minute and not retried: the picker shows the failure with a button to try again.
 */
export const useRepositoryLabels = (repositoryId: string | undefined, enabled = true) => {
  const client = useClient();
  const key = useAddonQueryKey();
  return useQuery({
    queryKey: key('labels', repositoryId ?? ''),
    queryFn: ({ signal }) => client.repositoryLabels(repositoryId ?? '', signal),
    enabled: enabled && Boolean(repositoryId),
    staleTime: 60_000,
    retry: false,
  });
};

export const useCancelJob = () =>
  useApiMutation((c, id: string) => c.cancelJob(id), {
    invalidate: ['job', 'runs', 'run'],
    success: () => 'The step was cancelled',
  });

const WORKFLOW_KEYS = ['workflows', 'workflow', 'workflow-versions', 'workflow-export', 'repositories'];

export const useCreateWorkflow = () =>
  useApiMutation((c, body: Parameters<Client['createWorkflow']>[0]) => c.createWorkflow(body), {
    invalidate: WORKFLOW_KEYS,
    success: (workflow) => `Workflow ${workflow.name} created`,
  });

export const useValidateWorkflow = () => {
  const client = useClient();
  return useAddonMutation({
    mutationFn: (body: Parameters<Client['validateWorkflow']>[0]) => client.validateWorkflow(body),
    errorMessage: false,
  });
};

/** One turn of the assistant. It stores nothing, so there is nothing to refresh; the thread shows its own errors. */
export const useAssistWorkflow = () => {
  const client = useClient();
  return useAddonMutation({
    mutationFn: (body: AssistRequest) => client.assistWorkflow(body),
    errorMessage: false,
  });
};

export const useSaveWorkflow = () =>
  useApiMutation((c, { id, ...body }: { id: string } & Parameters<Client['saveWorkflow']>[1]) => c.saveWorkflow(id, body), {
    invalidate: WORKFLOW_KEYS,
    success: (workflow) => `Saved version ${workflow.version}`,
  });

export const useDeleteWorkflow = () =>
  useApiMutation((c, workflow: Workflow) => c.deleteWorkflow(workflow.id), {
    invalidate: [...WORKFLOW_KEYS, 'runs', 'run'],
    success: (_, workflow) => `Workflow ${workflow.name} deleted`,
    errorMessage: 'Could not delete the workflow',
  });

export const useSetWorkflowEnabled = () =>
  useApiMutation((c, v: { id: string; enabled: boolean }) => c.setWorkflowEnabled(v.id, v.enabled), {
    invalidate: WORKFLOW_KEYS,
    errorMessage: 'Could not change the workflow',
  });

/** The refused fields of a manual run, from the 422's details; empty for any other error. */
export function fieldProblemsOf(error: unknown): FieldProblem[] {
  // The SDK keeps the response's JSON on `body`; `details` is read too for errors built by hand.
  const e = error as { body?: { error?: { details?: { problems?: unknown } } }; details?: { problems?: unknown } } | null;
  const details = e?.body?.error?.details ?? e?.details;
  const list: unknown = details?.problems;
  if (!Array.isArray(list)) return [];
  return (list as Partial<FieldProblem>[]).flatMap((p): FieldProblem[] => (typeof p.field === 'string' && typeof p.message === 'string' ? [{ field: p.field, message: p.message }] : []));
}

/**
 * Sets a webhook's secret. Deliberately not a mutation: TanStack keeps a mutation's variables in its
 * cache until it is collected, and the secret must live only as long as the call and the one-time
 * display the caller keeps in its own state.
 */
export function useSetTriggerSecret() {
  const client = useClient();
  const queryClient = useQueryClient();
  const key = useAddonQueryKey();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>();
  const set = async (workflowId: string, triggerKey: string, secret: string): Promise<boolean> => {
    setPending(true);
    setError(undefined);
    try {
      await client.setTriggerSecret(workflowId, triggerKey, secret);
      await queryClient.invalidateQueries({ queryKey: key('workflow') });
      return true;
    } catch (e) {
      setError(e);
      return false;
    } finally {
      setPending(false);
    }
  };
  return { set, pending, error, reset: () => setError(undefined) };
}

export const useStartRun = () =>
  useApiMutation((c, input: StartRunInput | StartItemLessRunInput) => c.startRun(input), {
    // A trigger's last firing is part of the workflow.
    invalidate: ['runs', 'run', 'job', 'workflow'],
  });

export const useBackfill = () =>
  useApiMutation((c, input: BackfillInput) => c.backfill(input), {
    invalidate: ['runs', 'run', 'job', 'backfill'],
  });

export const useRetryRun = () =>
  useApiMutation((c, id: string) => c.retryRun(id), {
    invalidate: ['runs', 'run', 'job'],
    success: () => 'The run was started again',
    errorMessage: 'Could not retry the run',
  });

export const useCancelRun = () =>
  useApiMutation((c, id: string) => c.cancelRun(id), {
    invalidate: ['runs', 'run', 'job'],
    success: () => 'The run was cancelled',
  });

/** Answers an open wait from the run's page; errors are shown by the caller, which tells a 409 (the run no longer waits there) apart. */
export const useAnswerRun = () =>
  useApiMutation((c, { runId, ...answer }: RunAnswer & { runId: string }) => c.answerRun(runId, answer), {
    invalidate: ['runs', 'run', 'job'],
    success: (_run, v) => `Answered ${v.case}`,
  });

/** Fetches a run again, for when an action on it found it changed. */
export function useRefreshRun() {
  const queryClient = useQueryClient();
  const key = useAddonQueryKey();
  return (id: string) => queryClient.invalidateQueries({ queryKey: key('run', id) });
}

export const useSaveSettings = () =>
  useApiMutation((c, patch: Settings) => c.saveSettings(patch), {
    invalidate: ['settings'],
    success: () => 'Settings saved',
  });
