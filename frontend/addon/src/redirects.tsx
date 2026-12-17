import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Navigate, useLocation, useParams } from 'react-router';

/**
 * Sends an old address to its new place, keeping the search string and the hash (a link to a
 * finished backfill, a return from GitHub) and the ids in the path. It replaces the entry, so the
 * back button does not land on the old address again.
 */
function Redirect({ to }: { to: (params: Readonly<Record<string, string | undefined>>) => string[] }) {
  const path = useAddonPath();
  const params = useParams();
  const { search, hash } = useLocation();
  return <Navigate replace to={`${path(...to(params))}${search}${hash}`} />;
}

export const ConnectionsRedirect = () => <Redirect to={() => ['integrations']} />;
export const RepositoriesRedirect = () => <Redirect to={() => ['integrations']} />;
export const RepositoryRedirect = () => <Redirect to={({ repositoryId = '' }) => ['integrations', 'repositories', repositoryId]} />;
// A job is only reachable through its run.
export const JobsRedirect = () => <Redirect to={() => ['runs']} />;
