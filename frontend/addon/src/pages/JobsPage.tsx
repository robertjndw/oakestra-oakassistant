import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Button, EmptyState, Inline, Page, QueryState, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@oakestra/ui';
import { DataList, type DataListSortOption } from '@oakestra/ui/data-table';
import { ListChecksIcon, PlayIcon, RefreshCwIcon } from 'lucide-react';
import { useState } from 'react';
import { useNavigate, useSearchParams } from 'react-router';

import { type Job, type JobState, useFeatures, useIsAdmin, useJobs, useRepositories } from '../api';
import { JobRow, runMs, tokensOf } from '../components/job-row';
import { RunNowDialog } from '../components/run-now-dialog';
import { SetupBanner } from '../components/setup-banner';
import { JOB_STATE_LABELS } from '../lib';

// Module scope: these feed the row model and must keep their identity.
const searchValue = (job: Job) => `${job.subject.title} #${job.subject.number} ${job.feature}`;

const SORT_OPTIONS: readonly DataListSortOption<Job>[] = [
  { id: 'newest', label: 'Newest', value: (job) => job.created_at, desc: true },
  { id: 'duration', label: 'Longest run', value: runMs, desc: true },
  { id: 'tokens', label: 'Most tokens', value: tokensOf, desc: true },
];

const ALL = '__all';

export function JobsPage() {
  const [params] = useSearchParams();
  // `?repository=` comes from links that hand over a repository's jobs, such as a finished backfill.
  const [repositoryId, setRepositoryId] = useState(params.get('repository') ?? ALL);
  const [state, setState] = useState(ALL);
  const query = useJobs({
    repositoryId: repositoryId === ALL ? undefined : repositoryId,
    state: state === ALL ? undefined : (state as JobState),
  });
  const repositories = useRepositories();
  // Load features alongside the jobs. If only the rows asked, they would show raw feature ids
  // on the first render.
  useFeatures();
  const admin = useIsAdmin();
  const [running, setRunning] = useState(false);
  const path = useAddonPath();
  const navigate = useNavigate();
  const filtered = repositoryId !== ALL || state !== ALL;
  // With one repository in view its name on every row is noise.
  const showRepository = repositoryId === ALL && (repositories.data?.length ?? 0) > 1;

  const toolbar = (
    <Inline gap="sm">
      <Select value={repositoryId} onValueChange={setRepositoryId}>
        <SelectTrigger className="oas:w-48" aria-label="Filter by repository">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={ALL}>All repositories</SelectItem>
          {repositories.data?.map((r) => (
            <SelectItem key={r.id} value={r.id}>
              {r.full_name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <Select value={state} onValueChange={setState}>
        <SelectTrigger className="oas:w-36" aria-label="Filter by state">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={ALL}>All states</SelectItem>
          {(Object.keys(JOB_STATE_LABELS) as JobState[]).map((s) => (
            <SelectItem key={s} value={s}>
              {JOB_STATE_LABELS[s]}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {/* The list polls by itself; this is for when someone does not want to wait. */}
      <Button
        variant="ghost"
        size="icon"
        aria-label="Refresh"
        title="Refresh"
        onClick={() => void query.refetch()}
        loading={query.isFetching}
      >
        <RefreshCwIcon aria-hidden />
      </Button>
    </Inline>
  );

  const runButton = admin ? (
    <Button onClick={() => setRunning(true)}>
      <PlayIcon aria-hidden /> Run now
    </Button>
  ) : null;

  return (
    <>
      <Page
        title="Jobs"
        description="Every review, triage, enrichment and fix run, newest first."
        actions={runButton}
      >
        <SetupBanner />
        <QueryState query={query} skeleton="list" errorTitle="Could not load the jobs">
          {(rows) => (
            <DataList
              label="Jobs"
              noun="job"
              data={rows}
              getRowId={(job) => job.id}
              searchValue={searchValue}
              searchPlaceholder="Search jobs"
              sortOptions={SORT_OPTIONS}
              toolbar={toolbar}
              emptyState={
                <EmptyState
                  icon={<ListChecksIcon />}
                  title={filtered ? 'No jobs match these filters' : 'No jobs yet'}
                  description={
                    filtered
                      ? 'Choose "All repositories" and "All states" to see every job.'
                      : 'Jobs appear here once a watched repository has a pull request or issue to handle. You can also start one by hand.'
                  }
                  actions={filtered ? undefined : runButton}
                />
              }
              renderItem={(job) => (
                <JobRow job={job} repository={showRepository ? repositories.data?.find((r) => r.id === job.repository_id)?.full_name : undefined} />
              )}
            />
          )}
        </QueryState>
      </Page>
      <RunNowDialog
        open={running}
        onOpenChange={setRunning}
        onStarted={(job) => {
          setRunning(false);
          // Straight to the new job: whoever starts one by hand wants to watch it.
          void navigate(path('jobs', job.id));
        }}
        onViewJobs={(id) => {
          setRunning(false);
          setRepositoryId(id);
          setState(ALL);
        }}
      />
    </>
  );
}
