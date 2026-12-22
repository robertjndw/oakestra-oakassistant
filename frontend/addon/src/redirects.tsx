import { useAddonPath } from '@oakestra/dashboard-sdk';
import { BodySkeleton, Page } from '@oakestra/ui';
import { Navigate, useLocation, useParams } from 'react-router';

import { useJob } from './api';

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
export const ModelsRedirect = () => <Redirect to={() => ['models']} />;
export const JobsRedirect = () => <Redirect to={() => ['runs']} />;

/**
 * A link to one job by its id: a job is the detail of its run's step, so it goes there once the job
 * says which run it belongs to. A job of no run, one that is gone or one that cannot be read ends on
 * the list of runs.
 */
export function JobRedirect() {
  const { jobId = '' } = useParams();
  const job = useJob(jobId, { poll: false });
  if (job.isPending) {
    return (
      <Page title={undefined} fallbackTitle="Step" pending>
        <BodySkeleton preset="detail" />
      </Page>
    );
  }
  const runId = job.data?.run_id;
  return <Redirect to={() => (runId ? ['runs', runId, 'jobs', jobId] : ['runs'])} />;
}
