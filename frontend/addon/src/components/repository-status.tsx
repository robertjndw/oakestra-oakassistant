import { StatusBadge } from '@oakestra/ui';

import type { Repository } from '../api';

/** Where a repository stands, from its switch and its last check; the error text is shown by the caller. */
export function RepositoryStatus({ repository }: { repository: Repository }) {
  if (!repository.enabled) return <StatusBadge tone="neutral">Paused</StatusBadge>;
  if (repository.last_error) return <StatusBadge tone="destructive">Problem</StatusBadge>;
  if (!repository.last_polled_at) return <StatusBadge tone="info">Waiting for the first check</StatusBadge>;
  return <StatusBadge tone="success">Working</StatusBadge>;
}
