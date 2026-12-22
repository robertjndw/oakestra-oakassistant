import { type Platform, useConnections, usePlatforms, useRepositories } from '../api';

/** How the UI names a code host and what OakAssistant is on it. */
export interface Wording {
  /** "GitHub". */
  name: string;
  /** "GitHub App". */
  identity: string;
}

/** For a sentence that starts with a code host's name, which falls back to "the code host". */
export const upperFirst = (text: string): string => text.charAt(0).toUpperCase() + text.slice(1);

/** Used while the descriptors load or when an account's kind is unknown. */
export const NEUTRAL_WORDING: Wording = { name: 'the code host', identity: 'account' };

export function wordingOf(kind: string | undefined, platforms: readonly Platform[] | undefined): Wording {
  const platform = platforms?.find((p) => p.kind === kind);
  return platform ? { name: platform.name, identity: platform.identity } : NEUTRAL_WORDING;
}

/** The wording of one platform kind; a single registered platform speaks for a kind not given. */
export function useWording(kind?: string): Wording {
  const platforms = usePlatforms().data;
  if (!kind && platforms?.length === 1) return wordingOf(platforms[0]?.kind, platforms);
  return wordingOf(kind, platforms);
}

export function useConnectionWording(connectionId: string | null | undefined): Wording {
  const connections = useConnections().data;
  return useWording(connections?.find((c) => c.id === connectionId)?.kind);
}

export function useRepositoryWording(repositoryId: string | null | undefined): Wording {
  const repositories = useRepositories().data;
  return useConnectionWording(repositories?.find((r) => r.id === repositoryId)?.connection_id);
}
