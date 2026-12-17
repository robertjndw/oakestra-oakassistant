import { useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DisabledReason,
  EmptyState,
  Item,
  ItemActions,
  ItemContent,
  ItemTitle,
  MetaList,
  Page,
  QueryState,
  RelativeTime,
  Switch,
  stretchedLinkClassName,
} from '@oakestra/ui';
import { DataList } from '@oakestra/ui/data-table';
import { FolderGit2Icon, PlusIcon } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';

import { type Repository, useIsAdmin, useRepositories, useUpdateRepository } from '../api';
import { AddRepositoryForm } from '../components/repository-form';
import { RepositoryStatus } from '../components/repository-status';
import { SetupBanner } from '../components/setup-banner';
import { useWording } from '../platforms/wording';

// Module scope: these feed the row model and must keep their identity.
const searchValue = (repository: Repository) => repository.full_name;
const sortOptions = [
  { id: 'name', label: 'Name', value: (repository: Repository) => repository.full_name },
  { id: 'checked', label: 'Checked most recently', value: (repository: Repository) => repository.last_polled_at ?? 0, desc: true },
] as const;

/** The workflows that apply, switched-off ones named after so nothing is hidden. */
function WorkflowSummary({ repository }: { repository: Repository }) {
  const on = repository.workflows.filter((w) => w.enabled);
  const off = repository.workflows.filter((w) => !w.enabled);
  if (repository.workflows.length === 0) return <span>No workflows</span>;
  return (
    <span className="oas:block oas:min-w-0 oas:truncate" title={repository.workflows.map((w) => `${w.name}${w.enabled ? '' : ' (off)'}`).join(', ')}>
      {on.length > 0 ? on.map((w) => w.name).join(', ') : 'All workflows off'}
      {on.length > 0 && off.length > 0 ? `, off: ${off.map((w) => w.name).join(', ')}` : null}
    </span>
  );
}

/** Pausing is the whole change for one row, so it saves at once. */
function EnabledSwitch({ repository, admin }: { repository: Repository; admin: boolean }) {
  const update = useUpdateRepository({ errorMessage: 'Could not change the repository' });
  return (
    <DisabledReason className="oas:relative oas:z-10" reason={admin ? undefined : 'Only an administrator can pause a repository.'}>
      <Switch
        className="oas:relative oas:z-10"
        checked={repository.enabled}
        disabled={!admin || update.isPending}
        aria-label={`Watch ${repository.full_name}`}
        onCheckedChange={(enabled) => update.mutate({ id: repository.id, patch: { enabled } })}
      />
    </DisabledReason>
  );
}

export function RepositoriesPage() {
  const query = useRepositories();
  const { identity } = useWording();
  const admin = useIsAdmin();
  const path = useAddonPath();
  const [adding, setAdding] = useState(false);

  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add repository
    </Button>
  ) : null;

  return (
    <Page
      title="Repositories"
      description="The repositories OakAssistant watches. Open one to see which workflows run there."
      actions={query.data && query.data.length > 0 ? addButton : null}
    >
      <SetupBanner />
      <QueryState query={query} skeleton="list" errorTitle="Could not load the repositories">
        {(rows) => (
          <DataList
            label="Repositories"
            noun="repository"
            data={rows}
            getRowId={(repository) => repository.id}
            searchValue={searchValue}
            searchPlaceholder="Search repositories"
            sortOptions={sortOptions}
            emptyState={
              <EmptyState
                icon={<FolderGit2Icon />}
                title="No repositories yet"
                description={
                  admin
                    ? `Add a repository the ${identity} can see, and choose which workflows run on it.`
                    : 'An administrator has to add the first repository.'
                }
                actions={addButton}
              />
            }
            renderItem={(repository) => (
              <Item>
                <ItemContent>
                  <ItemTitle>
                    <Link to={path('repositories', repository.id)} className={stretchedLinkClassName}>
                      {repository.full_name}
                    </Link>
                    <RepositoryStatus repository={repository} />
                  </ItemTitle>
                  <MetaList size="xs">
                    <span>
                      Last checked <RelativeTime value={repository.last_polled_at} fallback="never" />
                    </span>
                    <WorkflowSummary repository={repository} />
                  </MetaList>
                  {repository.last_error ? (
                    <p className="oas:truncate oas:text-xs oas:text-destructive" title={repository.last_error}>
                      {repository.last_error}
                    </p>
                  ) : null}
                </ItemContent>
                <ItemActions>
                  <EnabledSwitch repository={repository} admin={admin} />
                </ItemActions>
              </Item>
            )}
          />
        )}
      </QueryState>
      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>Add repository</DialogTitle>
            <DialogDescription>Pick a repository and choose which workflows run there.</DialogDescription>
          </DialogHeader>
          <AddRepositoryForm idPrefix="add-repo" onAdded={() => setAdding(false)} onCancel={() => setAdding(false)} />
        </DialogContent>
      </Dialog>
    </Page>
  );
}
