import { type AddonCrumbProps, useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  ConfirmDialog,
  DropdownMenuItem,
  EmptyState,
  Fact,
  FactList,
  Item,
  ItemContent,
  ItemGroup,
  ItemTitle,
  Page,
  QueryState,
  RelativeTime,
  RowMenu,
  SectionCard,
  StatusBadge,
} from '@oakestra/ui';
import { ListChecksIcon, ShieldCheckIcon, Trash2Icon, WorkflowIcon } from 'lucide-react';
import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';

import { type Repository, useConnections, useDeleteRepository, useIsAdmin, useLLMEndpoints, useRepository, useVerifyRepository } from '../api';
import { CheckDialog } from '../components/checks';
import { RepositorySettings } from '../components/repository-settings';
import { RepositoryStatus } from '../components/repository-status';
import { SetupBanner } from '../components/setup-banner';
import { useRepositoryWording } from '../platforms/wording';

// Shares the page's query, so the crumb costs no extra request.
export function RepositoryCrumb({ params }: AddonCrumbProps) {
  return useRepository(params.repositoryId).data?.full_name ?? 'Repository';
}

/** Read-only: which workflow listens here is decided in the workflow's Repository trigger. */
function UsedBy({ repository }: { repository: Repository }) {
  const path = useAddonPath();
  return (
    <SectionCard title="Used by" description="The workflows whose Repository trigger names this repository. Change that in the workflow itself.">
      {repository.workflows.length === 0 ? (
        <EmptyState size="sm" icon={<WorkflowIcon />} title="No workflow uses this repository" description="Choose it in the Repository trigger of a workflow to use it." />
      ) : (
        <ItemGroup aria-label="Workflows that use this repository">
          {repository.workflows.map((w) => (
            <Item key={w.id} size="sm">
              <ItemContent>
                <ItemTitle>
                  <Link to={path('workflows', w.id)} className="oas:underline-offset-2 oas:hover:underline">
                    {w.name}
                  </Link>
                  <StatusBadge tone={w.enabled ? 'success' : 'neutral'}>{w.enabled ? 'On' : 'Off'}</StatusBadge>
                </ItemTitle>
              </ItemContent>
            </Item>
          ))}
        </ItemGroup>
      )}
    </SectionCard>
  );
}

function Health({ repository, accountName }: { repository: Repository; accountName?: string }) {
  const path = useAddonPath();
  return (
    <SectionCard title="Health">
      <FactList labelWidth="md">
        <Fact label="Status">
          <RepositoryStatus repository={repository} />
        </Fact>
        <Fact label="Last checked">
          <RelativeTime value={repository.last_polled_at} fallback="never" />
        </Fact>
        <Fact label="Account">
          {accountName ? (
            <Link to={path('integrations', 'accounts', repository.connection_id)} className="oas:underline oas:underline-offset-2">
              {accountName}
            </Link>
          ) : undefined}
        </Fact>
      </FactList>
    </SectionCard>
  );
}

/**
 * One repository: its health, the workflows that use it, and its own settings. Which
 * workflows use it is decided in their Repository triggers.
 */
export function RepositoryPage() {
  const { repositoryId } = useParams();
  const path = useAddonPath();
  const navigate = useNavigate();
  const admin = useIsAdmin();
  const { name: forge } = useRepositoryWording(repositoryId);
  const query = useRepository(repositoryId);
  const connections = useConnections();
  const endpoints = useLLMEndpoints();
  const repository = query.data;
  const verify = useVerifyRepository();
  const remove = useDeleteRepository();
  const [dialog, setDialog] = useState<'check' | 'remove'>();
  const close = () => setDialog(undefined);

  return (
    <Page
      title={repository?.full_name}
      fallbackTitle="Repository"
      pending={query.isPending}
      description="Changes apply from the next check of the repository."
      meta={repository ? <RepositoryStatus repository={repository} /> : null}
      actions={
        repository ? (
          <>
            <Button variant="outline" asChild>
              <Link to={`${path('runs')}?repository=${encodeURIComponent(repository.id)}`}>
                <ListChecksIcon aria-hidden /> View runs
              </Link>
            </Button>
            {admin ? (
              <RowMenu label="More actions" size="icon">
                <DropdownMenuItem
                  onSelect={() => {
                    setDialog('check');
                    verify.mutate(repository.id);
                  }}
                >
                  <ShieldCheckIcon aria-hidden /> Check access
                </DropdownMenuItem>
                <DropdownMenuItem variant="destructive" onSelect={() => setDialog('remove')}>
                  <Trash2Icon aria-hidden /> Remove repository
                </DropdownMenuItem>
              </RowMenu>
            ) : null}
          </>
        ) : null
      }
    >
      <SetupBanner />
      <QueryState
        query={query}
        errorTitle="Could not load the repository"
        notFound={{
          title: 'Repository not found',
          description: 'No workflow uses a repository with this id (any more).',
          back: { href: path('integrations'), label: 'Back to integrations' },
        }}
      >
        {(found) => (
          <>
            {found.last_error ? (
              <Alert variant="destructive">
                <AlertTitle>The last check of this repository failed</AlertTitle>
                <AlertDescription>{found.last_error}</AlertDescription>
              </Alert>
            ) : null}
            <Health repository={found} accountName={connections.data?.find((c) => c.id === found.connection_id)?.name} />
            <UsedBy repository={found} />
            {/* The servers only fill a drop-down, so the form does not wait for them. */}
            <RepositorySettings repository={found} endpoints={endpoints.data ?? []} admin={admin} />
            {dialog === 'check' ? (
              <CheckDialog
                name={found.full_name}
                description="Checks that the account can still read this repository and that it can be polled for news."
                pendingText="Checking..."
                pending={verify.isPending}
                error={verify.error}
                checks={verify.data?.checks}
                onClose={close}
              />
            ) : null}
            <ConfirmDialog
              open={dialog === 'remove'}
              onOpenChange={(open) => !open && close()}
              title={`Remove ${found.full_name}?`}
              description={`OakAssistant stops watching this repository and its runs are deleted. Comments it already posted stay on ${forge}. A workflow that still names it adds it again when it is saved.`}
              confirmLabel="Remove"
              pendingLabel="Removing..."
              destructive
              pending={remove.isPending}
              onConfirm={() => remove.mutate(found, { onSuccess: () => void navigate(path('integrations')), onSettled: close })}
            />
          </>
        )}
      </QueryState>
    </Page>
  );
}
