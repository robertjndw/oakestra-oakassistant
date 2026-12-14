import {
  Badge,
  Button,
  captionClassName,
  ConfirmDialog,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DropdownMenuItem,
  DropdownMenuSeparator,
  EmptyState,
  Item,
  ItemActions,
  ItemContent,
  ItemTitle,
  MetaList,
  Page,
  QueryState,
  RelativeTime,
  RowMenu,
  Stack,
  StatusBadge,
} from '@oakestra/ui';
import { DataList } from '@oakestra/ui/data-table';
import { PencilIcon, PlugIcon, PlusIcon, SearchIcon, ShieldCheckIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';

import {
  type Check,
  type Connection,
  errorText,
  useConnections,
  useDeleteConnection,
  useIsAdmin,
  usePlatforms,
  useSyncConnection,
  useVerifyConnection,
} from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { CheckDialog, CheckList, PendingStatus } from '../components/checks';
import { ConnectionForm } from '../components/connection-form';
import { InstallLink } from '../components/install-link';
import { SetupBanner } from '../components/setup-banner';
import { upperFirst, useWording } from '../platforms/wording';

// Module scope: this feeds the row model and must keep its identity.
const searchValue = (connection: Connection) => `${connection.name} ${connection.base_url} ${Object.values(connection.config).join(' ')} ${connection.handle}`;

function ConnectionDialog({ connection, onClose }: { connection?: Connection; onClose: () => void }) {
  const { identity, name } = useWording(connection?.kind);
  const verify = useVerifyConnection();
  const [checks, setChecks] = useState<Check[]>();
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{connection ? `Edit ${connection.name}` : 'Add connection'}</DialogTitle>
          <DialogDescription>
            A connection is the {identity} OakAssistant works as. Saving it also checks it with {name}.
          </DialogDescription>
        </DialogHeader>
        {checks ? (
          <Stack>
            <CheckList checks={checks} />
            <DialogFooter>
              <Button onClick={onClose}>Close</Button>
            </DialogFooter>
          </Stack>
        ) : (
          <>
            <BackendErrorAlert title="Could not run the check" error={verify.error} />
            <ConnectionForm
              idPrefix="conn"
              connection={connection}
              submitLabel="Save and check"
              onSaved={async (saved) => setChecks((await verify.mutateAsync(saved.id)).checks)}
              onCancel={onClose}
            />
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}

function ConnectionRow({ connection, admin }: { connection: Connection; admin: boolean }) {
  const [dialog, setDialog] = useState<'edit' | 'check' | 'sync' | 'delete'>();
  const verify = useVerifyConnection();
  const sync = useSyncConnection();
  const remove = useDeleteConnection();
  const { name, identity } = useWording(connection.kind);
  const platforms = usePlatforms();
  const { accounts } = connection;
  const facts = (platforms.data?.find((p) => p.kind === connection.kind)?.fields ?? []).filter((f) => connection.config[f.key]);
  const close = () => setDialog(undefined);

  return (
    <Item>
      <ItemContent>
        <ItemTitle>
          {connection.name}
          {connection.last_error ? (
            <StatusBadge tone="destructive">Problem</StatusBadge>
          ) : (
            <StatusBadge tone="success">No problem reported</StatusBadge>
          )}
        </ItemTitle>
        <MetaList size="xs">
          <span className="oas:min-w-0 oas:truncate" title={connection.base_url}>
            {connection.base_url}
          </span>
          {facts.map((f) => (
            <span key={f.key}>
              {f.label} {connection.config[f.key]}
            </span>
          ))}
          {connection.handle ? <span title={`Request this account as a reviewer to reach the ${identity}`}>Reviewer account @{connection.handle}</span> : null}
          <span>
            Added <RelativeTime value={connection.created_at} />
          </span>
          {accounts.length > 0 ? (
            <span className="oas:min-w-0 oas:truncate" title={accounts.join(', ')}>
              Installed on {accounts.join(', ')}
            </span>
          ) : (
            <span className="oas:inline-flex oas:flex-wrap oas:items-center oas:gap-x-2">
              Not installed yet
              {connection.install_url ? <InstallLink kind={connection.kind} installUrl={connection.install_url} baseUrl={connection.base_url} /> : null}
            </span>
          )}
        </MetaList>
        {connection.last_error ? (
          <p className="oas:truncate oas:text-xs oas:text-destructive" title={connection.last_error}>
            {connection.last_error}
          </p>
        ) : null}
      </ItemContent>
      {admin ? (
        <ItemActions>
          <RowMenu label={`Actions for ${connection.name}`}>
            <DropdownMenuItem onSelect={() => { setDialog('check'); verify.mutate(connection.id); }}>
              <ShieldCheckIcon aria-hidden /> Check
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => { setDialog('sync'); sync.mutate(connection.id); }}>
              <SearchIcon aria-hidden /> Find repositories
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => setDialog('edit')}>
              <PencilIcon aria-hidden /> Edit
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={() => { remove.reset(); setDialog('delete'); }}>
              <Trash2Icon aria-hidden /> Delete
            </DropdownMenuItem>
          </RowMenu>
        </ItemActions>
      ) : null}

      {dialog === 'edit' ? <ConnectionDialog connection={connection} onClose={close} /> : null}
      {dialog === 'check' ? (
        <CheckDialog
          name={connection.name}
          description={`Asks ${name} whether the credentials work and what the ${identity} may do.`}
          pendingText="Checking..."
          pending={verify.isPending}
          error={verify.error}
          checks={verify.data?.checks}
          onClose={close}
        />
      ) : null}
      {dialog === 'sync' ? (
        <Dialog open onOpenChange={(open) => !open && close()}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>What {connection.name} can see</DialogTitle>
              <DialogDescription>The accounts the {identity} is installed on and their repositories.</DialogDescription>
            </DialogHeader>
            {sync.isPending ? <PendingStatus>Asking {name}...</PendingStatus> : null}
            <BackendErrorAlert title="Could not find the repositories" error={sync.error} />
            {sync.data ? (
              <Stack gap="sm" className="oas:text-sm">
                <p>
                  {sync.data.accounts.length > 0
                    ? `Accounts: ${sync.data.accounts.join(', ')}`
                    : `The ${identity} is not installed on any account yet. Install it on ${name} first.`}
                </p>
                {sync.data.accounts.length === 0 && connection.install_url ? (
                  <p>
                    <InstallLink kind={connection.kind} installUrl={connection.install_url} baseUrl={connection.base_url} />
                  </p>
                ) : null}
                {sync.data.repositories.length > 0 ? (
                  <ul className="oas:divide-y oas:rounded-lg oas:border" aria-label="Repositories">
                    {sync.data.repositories.map((r) => (
                      <li key={r.full_name} className="oas:flex oas:items-center oas:justify-between oas:gap-2 oas:px-3 oas:py-2">
                        <span>
                          {r.full_name}
                          {r.private ? <span className="oas:text-muted-foreground"> (private)</span> : null}
                        </span>
                        {r.added ? <Badge variant="secondary">Added</Badge> : <span className="oas:text-xs oas:text-muted-foreground">Not added</span>}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="oas:text-muted-foreground">The {identity} can see no repository.</p>
                )}
                {sync.data.truncated ? <p className={captionClassName}>The list is cut off. {upperFirst(name)} has more.</p> : null}
              </Stack>
            ) : null}
            <DialogFooter>
              <Button onClick={close}>Close</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}
      <ConfirmDialog
        open={dialog === 'delete'}
        onOpenChange={(open) => !open && close()}
        title={`Delete ${connection.name}?`}
        description={`OakAssistant forgets this ${identity} and its stored credentials. This only works when no repository uses the connection: remove those repositories first. The ${identity} itself stays on ${name}.`}
        error={remove.error ? errorText(remove.error) : undefined}
        confirmLabel="Delete connection"
        pendingLabel="Deleting..."
        destructive
        pending={remove.isPending}
        onConfirm={() => remove.mutate(connection, { onSuccess: close })}
      />
    </Item>
  );
}

export function ConnectionsPage() {
  const query = useConnections();
  const admin = useIsAdmin();
  const [adding, setAdding] = useState(false);
  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add connection
    </Button>
  ) : null;
  return (
    <>
      <Page
        title="Connections"
        description="The accounts OakAssistant works as on your forges. Most setups have exactly one."
        actions={query.data && query.data.length > 0 ? addButton : null}
      >
        <SetupBanner />
        <QueryState query={query} skeleton="list" errorTitle="Could not load the connections">
          {(rows) => (
            <DataList
              label="Connections"
              noun="connection"
              data={rows}
              getRowId={(connection) => connection.id}
              searchValue={searchValue}
              searchPlaceholder="Search connections"
              emptyState={
                <EmptyState
                  icon={<PlugIcon />}
                  title="No connections yet"
                  description={admin ? 'Add the connection the setup checklist walks you through.' : 'An administrator has to add a connection.'}
                  actions={addButton}
                />
              }
              renderItem={(connection) => <ConnectionRow connection={connection} admin={admin} />}
            />
          )}
        </QueryState>
      </Page>
      {adding ? <ConnectionDialog onClose={() => setAdding(false)} /> : null}
    </>
  );
}
