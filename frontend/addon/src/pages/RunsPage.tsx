import { Button, EmptyState, Inline, Page, QueryState, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@oakestra/ui';
import { DataList, type DataListSortOption } from '@oakestra/ui/data-table';
import { ListChecksIcon, RefreshCwIcon } from 'lucide-react';
import { useState } from 'react';
import { useSearchParams } from 'react-router';

import { type Run, type RunState, useRepositories, useRuns, useWorkflows } from '../api';
import { RunRow } from '../components/run-row';
import { SetupBanner } from '../components/setup-banner';
import { RUN_STATE_LABELS } from '../lib';

// Module scope: these feed the row model and must keep their identity.
const searchValue = (run: Run) => `${run.item?.title ?? ''} ${run.item ? `#${run.item.number}` : ''} ${run.workflow_name}`;

const SORT_OPTIONS: readonly DataListSortOption<Run>[] = [
  { id: 'newest', label: 'Newest', value: (run) => run.created_at, desc: true },
  { id: 'updated', label: 'Last change', value: (run) => run.updated_at, desc: true },
];

const ALL = '__all';

export function RunsPage() {
  const [params] = useSearchParams();
  // Links from a repository or a workflow hand over what to filter by.
  const [repositoryId, setRepositoryId] = useState(params.get('repository') ?? ALL);
  const [workflowId, setWorkflowId] = useState(params.get('workflow') ?? ALL);
  const [state, setState] = useState(ALL);
  const query = useRuns({
    repositoryId: repositoryId === ALL ? undefined : repositoryId,
    workflowId: workflowId === ALL ? undefined : workflowId,
    state: state === ALL ? undefined : (state as RunState),
  });
  const repositories = useRepositories();
  const workflows = useWorkflows();
  const filtered = repositoryId !== ALL || workflowId !== ALL || state !== ALL;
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
      <Select value={workflowId} onValueChange={setWorkflowId}>
        <SelectTrigger className="oas:w-48" aria-label="Filter by workflow">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={ALL}>All workflows</SelectItem>
          {workflows.data?.map((w) => (
            <SelectItem key={w.id} value={w.id}>
              {w.name}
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
          {(Object.keys(RUN_STATE_LABELS) as RunState[]).map((s) => (
            <SelectItem key={s} value={s}>
              {RUN_STATE_LABELS[s]}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {/* The list polls by itself; this is for when someone does not want to wait. */}
      <Button variant="ghost" size="icon" aria-label="Refresh" title="Refresh" onClick={() => void query.refetch()} loading={query.isFetching}>
        <RefreshCwIcon aria-hidden />
      </Button>
    </Inline>
  );

  return (
    <Page title="Runs" description="Every run of a workflow on an issue or pull request, newest first. A run's agent steps start the jobs.">
      <SetupBanner />
      <QueryState query={query} skeleton="list" errorTitle="Could not load the runs">
        {(rows) => (
          <DataList
            label="Runs"
            noun="run"
            data={rows}
            getRowId={(run) => run.id}
            searchValue={searchValue}
            searchPlaceholder="Search runs"
            sortOptions={SORT_OPTIONS}
            toolbar={toolbar}
            emptyState={
              <EmptyState
                icon={<ListChecksIcon />}
                title={filtered ? 'No runs match these filters' : 'No runs yet'}
                description={
                  filtered
                    ? 'Choose "All repositories", "All workflows" and "All states" to see every run.'
                    : 'Runs appear here once a workflow on a watched repository has an issue or pull request to handle. An administrator can also start one by hand from the workflow.'
                }
              />
            }
            renderItem={(run) => <RunRow run={run} repository={showRepository ? repositories.data?.find((r) => r.id === run.repository_id)?.full_name : undefined} />}
          />
        )}
      </QueryState>
    </Page>
  );
}
