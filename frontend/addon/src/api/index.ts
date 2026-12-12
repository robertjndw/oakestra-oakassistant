import {
  addonQueryKey,
  describeError,
  type AddonClient,
  useAddonClient,
  useAddonMutation,
} from '@oakestra/dashboard-sdk';
import { keepPreviousData, type QueryKey, useQuery } from '@tanstack/react-query';
import { useMemo } from 'react';
import { ADDON_ID } from 'virtual:oakestra-addon';

import type {
  BackfillInput,
  BackfillPlan,
  BackfillResult,
  Check,
  Connection,
  ConnectionInput,
  DecisionVerifyResult,
  Feature,
  Job,
  JobDetail,
  JobFilter,
  LLMEndpoint,
  LLMEndpointInput,
  Me,
  Platform,
  ProbeModelsInput,
  ProbeModelsResult,
  RegistrationForm,
  RegistrationInput,
  Repository,
  RepositoryCreate,
  RepositoryLabel,
  RepositoryPatch,
  RunJobInput,
  Settings,
  Setup,
  SetupStep,
  SyncResult,
  TriageOutcomes,
} from './types';

export type * from './types';

/**
 * The backend words a validation failure as one 422 whose message is "field: text" (dotted for
 * nested fields, `features.pr_review.options`), not as a field map, so the SDK client finds no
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

/** `{ field, message }` of a 422 worded "field: message", else undefined. */
export function fieldOf(error: unknown): { field: string; message: string } | undefined {
  if (typeof error !== 'object' || error === null || (error as { status?: unknown }).status !== 422) return undefined;
  const match = /^([a-z][a-z0-9_.]*): (.+)$/s.exec((error as { message?: string }).message ?? '');
  return match ? { field: match[1] as string, message: match[2] as string } : undefined;
}

const enc = encodeURIComponent;

/** The typed backend calls on top of the SDK's JSON client. */
export function createClient(json: AddonClient) {
  const get = <T>(path: string, signal?: AbortSignal, query?: Record<string, string | number | undefined>) =>
    json.get<T>(path, { signal, query });
  const post = <T>(path: string, body?: unknown) => json.post<T>(path, { body }).catch(liftFieldError);
  const patch = <T>(path: string, body: unknown) => json.patch<T>(path, { body }).catch(liftFieldError);
  const del = (path: string) => json.delete<void>(path);
  return {
    me: (signal?: AbortSignal) => get<Me>('/v1/me', signal),
    features: (signal?: AbortSignal) => get<Feature[]>('/v1/features', signal),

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
    createRepository: (input: RepositoryCreate) => post<Repository>('/v1/repositories', input),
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

    jobs: (filter: JobFilter, signal?: AbortSignal) =>
      get<Job[]>('/v1/jobs', signal, { repository_id: filter.repositoryId, state: filter.state }),
    job: (id: string, signal?: AbortSignal) => get<JobDetail>(`/v1/jobs/${enc(id)}`, signal),
    runJob: (input: RunJobInput) => post<Job>('/v1/jobs', input),
    backfillPlan: (repositoryId: string, feature: string, signal?: AbortSignal) =>
      get<BackfillPlan>(`/v1/repositories/${enc(repositoryId)}/backfill/${enc(feature)}`, signal),
    backfill: ({ repositoryId, feature, ...body }: BackfillInput) =>
      post<BackfillResult>(`/v1/repositories/${enc(repositoryId)}/backfill/${enc(feature)}`, body),
    repositoryLabels: (repositoryId: string, signal?: AbortSignal) =>
      get<{ labels: RepositoryLabel[] }>(`/v1/repositories/${enc(repositoryId)}/labels`, signal).then((r) => r.labels),
    retryJob: (id: string) => post<Job>(`/v1/jobs/${enc(id)}/retry`),
    cancelJob: (id: string) => post<Job>(`/v1/jobs/${enc(id)}/cancel`),

    triageOutcomes: (repositoryId: string, days: number, signal?: AbortSignal) =>
      get<TriageOutcomes>(`/v1/repositories/${enc(repositoryId)}/outcomes/issue_triage`, signal, { days }),

    settings: (signal?: AbortSignal) => get<Settings>('/v1/settings', signal),
    saveSettings: (changes: Settings) => patch<Settings>('/v1/settings', changes),
  };
}

export type Client = ReturnType<typeof createClient>;

export function useClient(): Client {
  const json = useAddonClient();
  return useMemo(() => createClient(json), [json]);
}

// The shell and all addons share one QueryClient, so the addon id keeps the keys apart.
const key = (...parts: string[]) => addonQueryKey(ADDON_ID, ...parts);

const POLL_MS = 10_000;
const ACTIVE_JOB_POLL_MS = 3_000;

const ACTIVE_STATES = new Set(['queued', 'launching', 'running', 'publishing']);
export const isActiveJob = (state: string) => ACTIVE_STATES.has(state);

export const useMe = () => {
  const client = useClient();
  return useQuery({
    queryKey: key('me'),
    queryFn: ({ signal }) => client.me(signal),
    staleTime: 60_000,
  });
};

/** False until /me has answered, so admin controls stay hidden rather than failing with a 403. */
export const useIsAdmin = (): boolean => useMe().data?.admin ?? false;

// The registry only changes with a backend release.
export const useFeatures = () => {
  const client = useClient();
  return useQuery({
    queryKey: key('features'),
    queryFn: ({ signal }) => client.features(signal),
    staleTime: Infinity,
  });
};

export const useSetup = (options: { enabled?: boolean } = {}) => {
  const client = useClient();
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
  return useQuery({
    queryKey: key('platforms'),
    queryFn: ({ signal }) => client.platforms(signal),
    staleTime: Infinity,
  });
};

export const useConnections = () => {
  const client = useClient();
  return useQuery({ queryKey: key('connections'), queryFn: ({ signal }) => client.connections(signal) });
};

/**
 * The repositories a connection can see. It is a POST on the backend (it calls the forge
 * with the connection's credentials), so it is only asked for admins and not refetched on focus.
 */
export const useDiscovery = (connectionId: string | undefined, enabled: boolean) => {
  const client = useClient();
  return useQuery({
    queryKey: key('discovery', connectionId ?? ''),
    queryFn: () => client.syncConnection(connectionId as string),
    enabled: enabled && !!connectionId,
    staleTime: 30_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
};

export const useRepositories = () => {
  const client = useClient();
  return useQuery({
    queryKey: key('repositories'),
    queryFn: ({ signal }) => client.repositories(signal),
    refetchInterval: POLL_MS,
  });
};

/** One repository out of the polled list, `null` when there is none with this id. */
export const useRepository = (id: string | undefined) => {
  const client = useClient();
  return useQuery({
    queryKey: key('repositories'),
    queryFn: ({ signal }) => client.repositories(signal),
    refetchInterval: POLL_MS,
    select: (list) => list.find((r) => r.id === id) ?? null,
  });
};

export const useLLMEndpoints = () => {
  const client = useClient();
  return useQuery({
    queryKey: key('llm-endpoints'),
    queryFn: ({ signal }) => client.llmEndpoints(signal),
  });
};

export const useJobs = (filter: JobFilter = {}) => {
  const client = useClient();
  return useQuery({
    queryKey: key('jobs', filter.repositoryId ?? '', filter.state ?? ''),
    queryFn: ({ signal }) => client.jobs(filter, signal),
    // Changing a filter keeps the old rows up, so the filter bar does not vanish and lose focus.
    placeholderData: keepPreviousData,
    // Fast while something is running, so a run shows its progress without a manual refresh.
    refetchInterval: (query) =>
      query.state.data?.some((j) => isActiveJob(j.state)) ? ACTIVE_JOB_POLL_MS : POLL_MS,
  });
};

/** Outcomes are checked once a day at most, so there is no polling and no refetch on focus. */
export const useTriageOutcomes = (repositoryId: string, days: number) => {
  const client = useClient();
  return useQuery({
    queryKey: key('outcomes', repositoryId, 'issue_triage', String(days)),
    queryFn: ({ signal }) => client.triageOutcomes(repositoryId, days, signal),
    staleTime: 5 * 60_000,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData,
  });
};

export const useJob = (id: string | undefined) => {
  const client = useClient();
  return useQuery({
    queryKey: key('job', id ?? ''),
    queryFn: ({ signal }) => client.job(id as string, signal),
    enabled: !!id,
    refetchInterval: (query) => {
      // A failed fetch (gone, forbidden) would otherwise be retried every two seconds forever.
      if (query.state.status === 'error') return false;
      const state = query.state.data?.state;
      return !state || isActiveJob(state) ? 2_000 : false;
    },
  });
};

export const useSettings = () => {
  const client = useClient();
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
      success: (connection) => `Connection ${connection.name} saved`,
    },
  );

export const useDeleteConnection = () =>
  useApiMutation((c, connection: Connection) => c.deleteConnection(connection.id), {
    invalidate: ['connections', 'discovery'],
    success: (_, connection) => `Connection ${connection.name} deleted`,
  });

export const useVerifyConnection = () =>
  useApiMutation((c, id: string) => c.verifyConnection(id), { invalidate: ['connections'] });

export const useSyncConnection = () =>
  useApiMutation((c, id: string) => c.syncConnection(id), {
    invalidate: ['connections', 'discovery'],
  });

export const useCreateRepository = () =>
  useApiMutation((c, input: RepositoryCreate) => c.createRepository(input), {
    invalidate: ['repositories', 'discovery'],
    success: (repository) => `Repository ${repository.full_name} added`,
  });

export const useUpdateRepository = (options: { errorMessage?: string; quiet?: boolean } = {}) =>
  useApiMutation((c, v: { id: string; patch: RepositoryPatch }) => c.updateRepository(v.id, v.patch), {
    invalidate: ['repositories'],
    success: options.quiet ? undefined : (repository) => `Saved ${repository.full_name}`,
    errorMessage: options.errorMessage,
  });

export const useDeleteRepository = () =>
  useApiMutation((c, repository: Repository) => c.deleteRepository(repository.id), {
    invalidate: ['repositories', 'jobs', 'discovery'],
    success: (_, repository) => `Repository ${repository.full_name} removed`,
    errorMessage: 'Could not remove the repository',
  });

export const useVerifyRepository = () =>
  useApiMutation((c, id: string) => c.verifyRepository(id), { invalidate: ['repositories'] });

export const useSaveLLMEndpoint = () =>
  useApiMutation(
    (c, v: { id?: string; input: Partial<LLMEndpointInput> & Pick<LLMEndpointInput, 'name' | 'base_url' | 'default_model'> }) =>
      v.id ? c.updateLLMEndpoint(v.id, v.input) : c.createLLMEndpoint(v.input),
    {
      invalidate: ['llm-endpoints'],
      success: (endpoint) => `LLM endpoint ${endpoint.name} saved`,
    },
  );

/**
 * The models of a stored endpoint, asked with its stored key. A POST on the backend (it calls
 * the model server), so it is not refetched on focus and a failure is not retried.
 */
export const useEndpointModels = (endpoint: LLMEndpoint | undefined, enabled: boolean) => {
  const client = useClient();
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
    success: (_, endpoint) => `LLM endpoint ${endpoint.name} deleted`,
  });

export const useVerifyLLMEndpoint = () =>
  useApiMutation((c, id: string) => c.verifyLLMEndpoint(id), { invalidate: ['llm-endpoints'] });

/** Sets or clears (empty string) the decision model of an endpoint; the backend clears it on every other one. */
export const useSetDecisionModel = () =>
  useApiMutation((c, v: { id: string; model: string }) => c.updateLLMEndpoint(v.id, { decision_model: v.model }), {
    invalidate: ['llm-endpoints'],
  });

export const useVerifyDecision = () =>
  useApiMutation((c, id: string) => c.verifyDecision(id), { invalidate: ['llm-endpoints'] });

export const useRunJob = () =>
  useApiMutation((c, input: RunJobInput) => c.runJob(input), {
    invalidate: ['jobs', 'job'],
  });

/**
 * Reads the forge on every fetch, so it only runs while the dialog is open, never polls and is
 * dropped soon after: the dialog should always start from what the forge says now.
 */
export const useBackfillPlan = (repositoryId: string, feature: string, enabled: boolean) => {
  const client = useClient();
  return useQuery({
    queryKey: key('backfill', repositoryId, feature),
    queryFn: ({ signal }) => client.backfillPlan(repositoryId, feature, signal),
    enabled,
    staleTime: 0,
    gcTime: 30_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
};

/**
 * The repository's labels for the pickers. Every fetch reads the forge, so it is not repeated within
 * a minute and not retried: the picker shows the failure with a button to try again.
 */
export const useRepositoryLabels = (repositoryId: string | undefined, enabled = true) => {
  const client = useClient();
  return useQuery({
    queryKey: key('labels', repositoryId ?? ''),
    queryFn: ({ signal }) => client.repositoryLabels(repositoryId ?? '', signal),
    enabled: enabled && Boolean(repositoryId),
    staleTime: 60_000,
    retry: false,
  });
};

export const useBackfill = () =>
  useApiMutation((c, input: BackfillInput) => c.backfill(input), {
    invalidate: ['jobs', 'job', 'backfill'],
  });

export const useRetryJob = () =>
  useApiMutation((c, id: string) => c.retryJob(id), {
    invalidate: ['jobs', 'job'],
    success: () => 'The job was queued again',
    errorMessage: 'Could not retry the job',
  });

export const useCancelJob = () =>
  useApiMutation((c, id: string) => c.cancelJob(id), {
    invalidate: ['jobs', 'job'],
    success: () => 'The job was cancelled',
    errorMessage: 'Could not cancel the job',
  });

export const useSaveSettings = () =>
  useApiMutation((c, patch: Settings) => c.saveSettings(patch), {
    invalidate: ['settings'],
    success: () => 'Settings saved',
  });
