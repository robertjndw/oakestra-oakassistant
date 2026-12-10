import {
  Badge,
  Button,
  ConfirmDialog,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  EmptyState,
  Fact,
  FactList,
  Item,
  ItemActions,
  ItemContent,
  ItemFooter,
  ItemTitle,
  Page,
  QueryState,
  RelativeTime,
  StatusBadge,
} from '@oakestra/ui';
import { DataList } from '@oakestra/ui/data-table';
import { PlugIcon, PlusIcon } from 'lucide-react';
import { useState } from 'react';

import {
  type Check,
  type Connection,
  useConnections,
  useDeleteConnection,
  useIsAdmin,
  useSyncConnection,
  useVerifyConnection,
} from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { CheckDialog, CheckList, PendingStatus } from '../components/checks';
import { ConnectionForm } from '../components/connection-form';
import { InstallLink } from '../components/install-link';
import { SetupBanner } from '../components/setup-banner';

// Module scope: this feeds the row model and must keep its identity.
const searchValue = (connection: Connection) => `${connection.name} ${connection.base_url} ${connection.app_id}`;

function ConnectionDialog({ connection, onClose }: { connection?: Connection; onClose: () => void }) {
  const verify = useVerifyConnection();
  const [checks, setChecks] = useState<Check[]>();
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="oas:max-h-[90vh] oas:overflow-y-auto oas:sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{connection ? `Edit ${connection.name}` : 'Add a GitHub App connection'}</DialogTitle>
          <DialogDescription>
            A connection is the GitHub App OakAssistant works as. Saving it also checks it with GitHub.
          </DialogDescription>
        </DialogHeader>
        {checks ? (
          <div className="oas:space-y-4">
            <CheckList checks={checks} />
            <DialogFooter>
              <Button onClick={onClose}>Close</Button>
            </DialogFooter>
          </div>
        ) : (
          <>
            <BackendErrorAlert title="The check could not be run" error={verify.error} />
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
  const accounts = Object.keys(connection.installations);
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
        {connection.last_error ? (
          <p className="oas:max-w-readable oas:text-sm oas:break-words oas:text-muted-foreground">{connection.last_error}</p>
        ) : null}
        <FactList layout="inline">
          <Fact label="GitHub">{connection.base_url}</Fact>
          <Fact label="App ID">{connection.app_id}</Fact>
          <Fact label="Added">
            <RelativeTime value={connection.created_at} />
          </Fact>
        </FactList>
      </ItemContent>
      {admin ? (
        <ItemActions>
          <Button size="sm" variant="outline" onClick={() => { setDialog('check'); verify.mutate(connection.id); }}>
            Check
          </Button>
          <Button size="sm" variant="outline" onClick={() => { setDialog('sync'); sync.mutate(connection.id); }}>
            Find repositories
          </Button>
          <Button size="sm" variant="outline" onClick={() => setDialog('edit')}>
            Edit
          </Button>
          <Button size="sm" variant="ghost" onClick={() => { remove.reset(); setDialog('delete'); }}>
            Delete
          </Button>
        </ItemActions>
      ) : null}
      <ItemFooter>
        <FactList layout="inline">
          <Fact label="Installed on">
            {accounts.length > 0 ? (
              <span className="oas:flex oas:flex-wrap oas:gap-1">
                {accounts.map((a) => (
                  <Badge key={a} variant="secondary">
                    {a}
                  </Badge>
                ))}
              </span>
            ) : (
              <span className="oas:inline-flex oas:flex-wrap oas:items-center oas:gap-x-3">
                <span className="oas:text-muted-foreground">Not installed yet</span>
                {connection.install_url ? <InstallLink installUrl={connection.install_url} baseUrl={connection.base_url} /> : null}
              </span>
            )}
          </Fact>
        </FactList>
      </ItemFooter>

      {dialog === 'edit' ? <ConnectionDialog connection={connection} onClose={close} /> : null}
      {dialog === 'check' ? (
        <CheckDialog
          name={connection.name}
          description="Asks GitHub whether the App's ID and key work and what the App may do."
          pendingText="Checking..."
          pending={verify.isPending}
          error={verify.error}
          checks={verify.data?.checks}
          onClose={close}
        />
      ) : null}
      {dialog === 'sync' ? (
        <Dialog open onOpenChange={(open) => !open && close()}>
          <DialogContent className="oas:max-h-[90vh] oas:overflow-y-auto">
            <DialogHeader>
              <DialogTitle>What {connection.name} can see</DialogTitle>
              <DialogDescription>The accounts the App is installed on and their repositories.</DialogDescription>
            </DialogHeader>
            {sync.isPending ? <PendingStatus>Asking GitHub...</PendingStatus> : null}
            <BackendErrorAlert title="Could not ask GitHub" error={sync.error} />
            {sync.data ? (
              <div className="oas:space-y-3 oas:text-sm">
                <p>
                  Accounts: {sync.data.accounts.length > 0 ? sync.data.accounts.join(', ') : 'none. Install the App on GitHub first.'}
                </p>
                {sync.data.accounts.length === 0 && connection.install_url ? (
                  <p>
                    <InstallLink installUrl={connection.install_url} baseUrl={connection.base_url} />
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
                        {r.added ? <Badge variant="secondary">Added</Badge> : <span className="oas:text-muted-foreground">Not added</span>}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="oas:text-muted-foreground">The App can see no repository.</p>
                )}
                {sync.data.truncated ? <p className="oas:text-muted-foreground">The list is cut off; GitHub has more.</p> : null}
              </div>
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
        description={
          <>
            <span className="oas:block">
              OakAssistant forgets this GitHub App and its private key. This only works when no repository uses the connection: remove
              those repositories first. The App itself stays on GitHub.
            </span>
            {remove.error ? <BackendErrorAlert className="oas:mt-3" title="It could not be deleted" error={remove.error} /> : null}
          </>
        }
        confirmLabel="Delete connection"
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
        description="The GitHub Apps OakAssistant works as. Most setups have exactly one."
        actions={query.data && query.data.length > 0 ? addButton : null}
      >
        <SetupBanner />
        <QueryState query={query} skeleton="list" errorTitle="Could not load connections">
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
                  description={admin ? 'Add the GitHub App you created. The setup checklist walks you through it.' : 'An administrator has to add the GitHub App.'}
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
