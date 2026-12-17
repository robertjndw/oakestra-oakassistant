import { type AddonCrumbProps, useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  DropdownMenuItem,
  DropdownMenuSeparator,
  EmptyState,
  Fact,
  FactList,
  Item,
  ItemContent,
  ItemGroup,
  ItemTitle,
  MetaList,
  Page,
  QueryState,
  RelativeTime,
  RowMenu,
  SectionCard,
  stretchedLinkClassName,
} from '@oakestra/ui';
import { FolderGit2Icon, PencilIcon, SearchIcon, ShieldCheckIcon, Trash2Icon } from 'lucide-react';
import { Link, useNavigate, useParams } from 'react-router';

import { type Connection, type Repository, useConnections, useIsAdmin, useRepositories } from '../api';
import { AccountStatus, useAccountFacts } from '../components/account-row';
import { useConnectionDialogs } from '../components/connection-dialogs';
import { InstallLink } from '../components/install-link';
import { RepositoryStatus } from '../components/repository-status';

/** One account out of the connections list, `null` when there is none with this id. */
const useConnection = (id: string | undefined) => {
  const query = useConnections();
  return { ...query, data: query.data?.find((c) => c.id === id) ?? null };
};

// Shares the page's query, so the crumb costs no extra request.
export function AccountCrumb({ params }: AddonCrumbProps) {
  return useConnections().data?.find((c) => c.id === params.connectionId)?.name ?? 'Account';
}

function RepositoriesInUse({ connection }: { connection: Connection }) {
  const query = useRepositories();
  const path = useAddonPath();
  const rows = (query.data ?? []).filter((r) => r.connection_id === connection.id);
  return (
    <SectionCard
      title="Repositories in use"
      description="A repository is in use once a workflow's Repository trigger names it. Open one for its own settings."
      flush
    >
      <QueryState query={query} scope="section" errorTitle="Could not load the repositories">
        {() =>
          rows.length === 0 ? (
            <EmptyState
              icon={<FolderGit2Icon />}
              title="No repository in use yet"
              description="Choose a repository in the Repository trigger of a workflow and it appears here. There is nothing to add by hand."
              actions={
                <Button asChild variant="outline">
                  <Link to={path('workflows')}>Go to the workflows</Link>
                </Button>
              }
            />
          ) : (
            <ItemGroup aria-label="Repositories in use">
              {rows.map((repository) => (
                <RepositoryItem key={repository.id} repository={repository} />
              ))}
            </ItemGroup>
          )
        }
      </QueryState>
    </SectionCard>
  );
}

function RepositoryItem({ repository }: { repository: Repository }) {
  const path = useAddonPath();
  return (
    <Item size="sm" className="oas:relative">
      <ItemContent>
        <ItemTitle>
          <Link to={path('integrations', 'repositories', repository.id)} className={stretchedLinkClassName}>
            {repository.full_name}
          </Link>
          <RepositoryStatus repository={repository} />
        </ItemTitle>
        <MetaList size="xs">
          <span>
            Last checked <RelativeTime value={repository.last_polled_at} fallback="never" />
          </span>
          <span>{repository.workflows.length === 1 ? '1 workflow' : `${repository.workflows.length} workflows`}</span>
        </MetaList>
        {repository.last_error ? (
          <p className="oas:truncate oas:text-xs oas:text-destructive" title={repository.last_error}>
            {repository.last_error}
          </p>
        ) : null}
      </ItemContent>
    </Item>
  );
}

function Facts({ connection }: { connection: Connection }) {
  const { fields, identity } = useAccountFacts(connection);
  const { accounts } = connection;
  return (
    <SectionCard title="State">
      <FactList labelWidth="md">
        <Fact label="Status">
          <AccountStatus connection={connection} />
        </Fact>
        <Fact label="Address">{connection.base_url}</Fact>
        {fields.map((f) => (
          <Fact key={f.key} label={f.label}>
            {connection.config[f.key]}
          </Fact>
        ))}
        {connection.handle ? <Fact label="Reviewer account">@{connection.handle}</Fact> : null}
        <Fact label="Installed on">
          {accounts.length > 0 ? (
            accounts.join(', ')
          ) : (
            <span className="oas:inline-flex oas:flex-wrap oas:items-center oas:gap-x-2">
              Not installed yet
              {connection.install_url ? <InstallLink kind={connection.kind} installUrl={connection.install_url} baseUrl={connection.base_url} /> : null}
            </span>
          )}
        </Fact>
        <Fact label="Added">
          <RelativeTime value={connection.created_at} />
        </Fact>
      </FactList>
      <p className="oas:mt-3 oas:text-sm oas:text-muted-foreground">
        Workflows use the {identity} to read and write on the repositories it can see. They reach it through the Repository trigger.
      </p>
    </SectionCard>
  );
}

/**
 * One account: its state, the checks an admin can run, and the repositories workflows use through
 * it. Adding a repository happens in a workflow's trigger, so there is no form for it here.
 */
export function AccountPage() {
  const { connectionId } = useParams();
  const path = useAddonPath();
  const navigate = useNavigate();
  const admin = useIsAdmin();
  const query = useConnection(connectionId);
  const connection = query.data;
  return (
    <Page
      title={connection?.name}
      fallbackTitle="Account"
      pending={query.isPending}
      description="An account enables the Repository trigger for the repositories it can see."
      meta={connection ? <AccountStatus connection={connection} /> : null}
      actions={connection && admin ? <AccountActions connection={connection} onDeleted={() => void navigate(path('integrations'))} /> : null}
    >
      <QueryState
        query={query}
        errorTitle="Could not load the account"
        notFound={{
          title: 'Account not found',
          description: 'There is no account with this id (any more).',
          back: { href: path('integrations'), label: 'Back to integrations' },
        }}
      >
        {(found) => (
          <>
            {found.last_error ? (
              <Alert variant="destructive">
                <AlertTitle>The last check of this account failed</AlertTitle>
                <AlertDescription>{found.last_error}</AlertDescription>
              </Alert>
            ) : null}
            <Facts connection={found} />
            <RepositoriesInUse connection={found} />
          </>
        )}
      </QueryState>
    </Page>
  );
}

function AccountActions({ connection, onDeleted }: { connection: Connection; onDeleted: () => void }) {
  const { open, dialogs } = useConnectionDialogs(connection, { onDeleted });
  return (
    <>
      <Button onClick={() => open('check')}>
        <ShieldCheckIcon aria-hidden /> Check
      </Button>
      <Button variant="outline" onClick={() => open('edit')}>
        <PencilIcon aria-hidden /> Edit
      </Button>
      <RowMenu label="More actions" size="icon">
        <DropdownMenuItem onSelect={() => open('sync')}>
          <SearchIcon aria-hidden /> List what it can see
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" onSelect={() => open('delete')}>
          <Trash2Icon aria-hidden /> Delete
        </DropdownMenuItem>
      </RowMenu>
      {dialogs}
    </>
  );
}
