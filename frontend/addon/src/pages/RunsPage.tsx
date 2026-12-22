import { Alert, AlertDescription, Button, EmptyState, Inline, Page, QueryState, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Stack } from '@oakestra/ui';
import { DataList, type DataListSortOption } from '@oakestra/ui/data-table';
import { InfoIcon, ListChecksIcon, RefreshCwIcon } from 'lucide-react';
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

/** The most runs the backend lists at once (`maxRuns` in internal/api/runs.go); older ones are left out. */
export const MAX_RUNS = 200;

export function RunsPage() {
  // The filters live in the address, so a filtered list can be linked, reloaded and gone back to; links
  // from a repository or a workflow hand them over the same way.
  const [params, setParams] = useSearchParams();
  const repositoryId = params.get('repository') ?? ALL;
  const workflowId = params.get('workflow') ?? ALL;
  const state = params.get('state') ?? ALL;
  const setFilter = (name: string) => (value: string) =>
    setParams(
      (current) => {
        const next = new URLSearchParams(current);
        if (value === ALL) next.delete(name);
        else next.set(name, value);
        return next;
      },
      { replace: true },
    );
  const setRepositoryId = setFilter('repository');
  const setWorkflowId = setFilter('workflow');
  const setState = setFilter('state');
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
    <Page title="Runs" description="Runs of the workflows, newest first. Open one to see its steps and what each one did.">
      <SetupBanner />
      <QueryState query={query} skeleton="list" errorTitle="Could not load the runs">
        {(rows) => (
          <Stack>
          {rows.length >= MAX_RUNS ? (
            <Alert variant="info">
              <InfoIcon aria-hidden />
              <AlertDescription>Showing the newest {MAX_RUNS} runs. Filter by repository, workflow or state to find older ones.</AlertDescription>
            </Alert>
          ) : null}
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
                    : 'Runs appear here once a trigger starts a workflow. An administrator can also start one by hand from the workflow.'
                }
              />
            }
            renderItem={(run) => <RunRow run={run} repository={showRepository ? repositories.data?.find((r) => r.id === run.repository_id)?.full_name : undefined} />}
          />
          </Stack>
        )}
      </QueryState>
    </Page>
  );
}
