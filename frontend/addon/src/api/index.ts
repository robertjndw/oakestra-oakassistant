import { addonQueryKey, useAddonApi, useNotify, type AddonApi } from '@oakestra/dashboard-sdk';
import {
  keepPreviousData,
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useMemo } from 'react';
import { ADDON_ID } from 'virtual:oakestra-addon';

import type {
  Check,
  Connection,
  ConnectionInput,
  DecisionVerifyResult,
  ErrorBody,
  Feature,
  Job,
  JobDetail,
  JobFilter,
  LLMEndpoint,
  LLMEndpointInput,
  Me,
  ProbeModelsInput,
  ProbeModelsResult,
  Repository,
  RepositoryCreate,
  RepositoryPatch,
  RunJobInput,
  Settings,
  Setup,
  SetupStep,
  SyncResult,
  TriageOutcomes,
} from './types';

export type * from './types';

/** A failed backend call. `message` is the backend's own text and safe to show as it is. */
export class BackendError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: Record<string, unknown>;

  constructor(status: number, code: string, message: string, details: Record<string, unknown> = {}) {
    super(message);
    this.name = 'BackendError';
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

async function errorFrom(response: Response): Promise<BackendError> {
  let body: ErrorBody = {};
  try {
    body = (await response.json()) as ErrorBody;
  } catch {
    // nginx answers 502 and 504 with HTML while the backend is down; the status says enough.
  }
  return new BackendError(
    response.status,
    body.error?.code ?? 'unknown',
    body.error?.message || `The backend answered with HTTP ${response.status}.`,
    body.error?.details,
  );
}

async function request<T>(api: AddonApi, path: string, init: RequestInit = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' };
  if (init.body !== undefined) headers['Content-Type'] = 'application/json';
  let response: Response;
  try {
    response = await api.fetch(path, { ...init, headers });
  } catch (error) {
    if (init.signal?.aborted) throw error;
    throw new BackendError(0, 'network', 'The OakAssistant backend is not reachable.');
  }
  if (!response.ok) throw await errorFrom(response);
  // DELETE answers 204 without a body.
  const text = await response.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

const withBody = (method: string, body: unknown): RequestInit => ({
  method,
  body: JSON.stringify(body),
});
const enc = encodeURIComponent;

/** The typed backend calls, bound to one addon API client. */
export function createClient(api: AddonApi) {
  const get = <T>(path: string, signal?: AbortSignal) => request<T>(api, path, { signal });
  const post = <T>(path: string, body?: unknown) =>
    request<T>(api, path, body === undefined ? { method: 'POST' } : withBody('POST', body));
  const patch = <T>(path: string, body: unknown) => request<T>(api, path, withBody('PATCH', body));
  const del = (path: string) => request<void>(api, path, { method: 'DELETE' });
  return {
    me: (signal?: AbortSignal) => get<Me>('/v1/me', signal),
    features: (signal?: AbortSignal) => get<Feature[]>('/v1/features', signal),

    setup: (signal?: AbortSignal) => get<Setup>('/v1/setup', signal),
    verifyStep: (id: string) => post<SetupStep>(`/v1/setup/${enc(id)}/verify`),

    connections: (signal?: AbortSignal) => get<Connection[]>('/v1/connections', signal),
    githubAppUrl: (org: string, baseUrl?: string) => {
      const params = new URLSearchParams();
      if (org.trim()) params.set('org', org.trim());
      if (baseUrl) params.set('base_url', baseUrl);
      const query = params.toString();
      return get<{ url: string }>(`/v1/connections/github-app-url${query ? `?${query}` : ''}`);
    },
    createConnection: (input: ConnectionInput) => post<Connection>('/v1/connections', input),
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

    jobs: (filter: JobFilter, signal?: AbortSignal) => {
      const params = new URLSearchParams();
      if (filter.repositoryId) params.set('repository_id', filter.repositoryId);
      if (filter.state) params.set('state', filter.state);
      const query = params.toString();
      return get<Job[]>(`/v1/jobs${query ? `?${query}` : ''}`, signal);
    },
    job: (id: string, signal?: AbortSignal) => get<JobDetail>(`/v1/jobs/${enc(id)}`, signal),
    runJob: (input: RunJobInput) => post<Job>('/v1/jobs', input),
    retryJob: (id: string) => post<Job>(`/v1/jobs/${enc(id)}/retry`),
    cancelJob: (id: string) => post<Job>(`/v1/jobs/${enc(id)}/cancel`),

    triageOutcomes: (repositoryId: string, days: number, signal?: AbortSignal) =>
      get<TriageOutcomes>(`/v1/repositories/${enc(repositoryId)}/outcomes/issue_triage?days=${days}`, signal),

    settings: (signal?: AbortSignal) => get<Settings>('/v1/settings', signal),
    saveSettings: (changes: Settings) => patch<Settings>('/v1/settings', changes),
  };
}

export type Client = ReturnType<typeof createClient>;

export function useClient(): Client {
  const api = useAddonApi();
  return useMemo(() => createClient(api), [api]);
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

export const useConnections = () => {
  const client = useClient();
  return useQuery({ queryKey: key('connections'), queryFn: ({ signal }) => client.connections(signal) });
};

/**
 * The repositories the App of a connection can see. It is a POST on the backend (it calls GitHub
 * with the App's credentials), so it is only asked for admins and not refetched on focus.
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

const invalidate = (queryClient: QueryClient, parts: string[]) =>
  Promise.all(parts.map((part) => queryClient.invalidateQueries({ queryKey: key(part) })));

/**
 * Every change can alter what the setup checklist sees, so every mutation refreshes it. Failures
 * are shown by the caller next to the form they belong to; `toastError` is for actions without
 * one (a switch in a table row).
 */
function useApiMutation<V, R>(
  run: (client: Client, variables: V) => Promise<R>,
  options: {
    invalidate: string[];
    success?: (result: R, variables: V) => string;
    toastError?: string;
  },
) {
  const client = useClient();
  const queryClient = useQueryClient();
  const notify = useNotify();
  return useMutation({
    mutationFn: (variables: V) => run(client, variables),
    meta: { silent: true },
    onSuccess: async (result, variables) => {
      await invalidate(queryClient, [...options.invalidate, 'setup']);
      if (options.success) notify.success(options.success(result, variables));
    },
    onError: (error) => {
      if (options.toastError) notify.error(`${options.toastError} ${errorText(error)}`);
    },
  });
}

export const errorText = (error: unknown): string =>
  error instanceof Error && error.message ? error.message : 'Something went wrong.';

/**
 * Runs one setup step's verification and refreshes everything the step may have changed. The
 * returned step is the backend's verdict, which callers show without waiting for the refetch.
 */
export const useVerifyStep = () =>
  useApiMutation((c, id: string) => c.verifyStep(id), {
    invalidate: ['connections', 'repositories', 'llm-endpoints', 'discovery'],
  });

export const useGitHubAppUrl = () =>
  useApiMutation((c, v: { org: string; baseUrl?: string }) => c.githubAppUrl(v.org, v.baseUrl), {
    invalidate: [],
  });

export const useSaveConnection = () =>
  useApiMutation(
    (c, v: { id?: string; input: ConnectionInput }) =>
      v.id ? c.updateConnection(v.id, v.input) : c.createConnection(v.input),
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

export const useUpdateRepository = (options: { toastError?: string; quiet?: boolean } = {}) =>
  useApiMutation((c, v: { id: string; patch: RepositoryPatch }) => c.updateRepository(v.id, v.patch), {
    invalidate: ['repositories'],
    success: options.quiet ? undefined : (repository) => `Saved ${repository.full_name}`,
    toastError: options.toastError,
  });

export const useDeleteRepository = () =>
  useApiMutation((c, repository: Repository) => c.deleteRepository(repository.id), {
    invalidate: ['repositories', 'jobs', 'discovery'],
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
      success: (endpoint) => `LLM endpoint ${endpoint.name} saved`,
    },
  );

/** Asks a model server for its models before any endpoint exists; nothing is saved. */
export const useProbeModels = () => {
  const client = useClient();
  return useMutation({
    mutationFn: (input: ProbeModelsInput) => client.probeModels(input),
    meta: { silent: true },
  });
};

export const useMakeDefaultEndpoint = () =>
  useApiMutation((c, endpoint: LLMEndpoint) => c.updateLLMEndpoint(endpoint.id, { is_default: true }), {
    invalidate: ['llm-endpoints'],
    success: (endpoint) => `${endpoint.name} is now the default`,
    toastError: 'Could not change the default.',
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

export const useRetryJob = () =>
  useApiMutation((c, id: string) => c.retryJob(id), {
    invalidate: ['jobs', 'job'],
    success: () => 'The job was queued again',
    toastError: 'Could not retry the job.',
  });

export const useCancelJob = () =>
  useApiMutation((c, id: string) => c.cancelJob(id), {
    invalidate: ['jobs', 'job'],
    success: () => 'The job was cancelled',
    toastError: 'Could not cancel the job.',
  });

export const useSaveSettings = () =>
  useApiMutation((c, patch: Settings) => c.saveSettings(patch), {
    invalidate: ['settings'],
    success: () => 'Settings saved',
  });
