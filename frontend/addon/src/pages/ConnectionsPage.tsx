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
  StatusBadge,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@oakestra/ui';
import { LoaderCircleIcon, PlugIcon, PlusIcon } from 'lucide-react';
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
import { CheckList } from '../components/checks';
import { ConnectionForm } from '../components/connection-form';
import { InstallLink } from '../components/install-link';
import { ListPage } from '../components/list-page';
import { formatRelative } from '../lib';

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
    <TableRow>
      <TableCell className="oas:font-medium">{connection.name}</TableCell>
      <TableCell className="oas:text-muted-foreground">{connection.base_url}</TableCell>
      <TableCell className="oas:text-muted-foreground">{connection.app_id}</TableCell>
      <TableCell>
        {accounts.length > 0 ? (
          <div className="oas:flex oas:flex-wrap oas:gap-1">
            {accounts.map((a) => (
              <Badge key={a} variant="secondary">
                {a}
              </Badge>
            ))}
          </div>
        ) : (
          <div className="oas:space-y-1 oas:text-sm">
            <span className="oas:block oas:text-muted-foreground">Not installed yet</span>
            {connection.install_url ? <InstallLink installUrl={connection.install_url} baseUrl={connection.base_url} /> : null}
          </div>
        )}
      </TableCell>
      <TableCell>
        {connection.last_error ? (
          <div className="oas:max-w-xs oas:space-y-1">
            <StatusBadge tone="destructive">Problem</StatusBadge>
            <p className="oas:text-xs oas:break-words oas:whitespace-normal oas:text-muted-foreground">{connection.last_error}</p>
          </div>
        ) : (
          <StatusBadge tone="success">No problem reported</StatusBadge>
        )}
        <p className="oas:mt-1 oas:text-xs oas:text-muted-foreground">Added {formatRelative(connection.created_at)}</p>
      </TableCell>
      <TableCell>
        {admin ? (
          <div className="oas:flex oas:flex-wrap oas:gap-1">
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
          </div>
        ) : null}
      </TableCell>

      {dialog === 'edit' ? <ConnectionDialog connection={connection} onClose={close} /> : null}
      {dialog === 'check' ? (
        <Dialog open onOpenChange={(open) => !open && close()}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>Check {connection.name}</DialogTitle>
              <DialogDescription>Asks GitHub whether the App's ID and key work and what the App may do.</DialogDescription>
            </DialogHeader>
            {verify.isPending ? (
              <p className="oas:flex oas:items-center oas:gap-2 oas:text-sm" role="status">
                <LoaderCircleIcon className="oas:size-4 oas:animate-spin" aria-hidden /> Checking...
              </p>
            ) : null}
            <BackendErrorAlert title="The check could not be run" error={verify.error} />
            {verify.data ? <CheckList checks={verify.data.checks} /> : null}
            <DialogFooter>
              <Button onClick={close}>Close</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}
      {dialog === 'sync' ? (
        <Dialog open onOpenChange={(open) => !open && close()}>
          <DialogContent className="oas:max-h-[90vh] oas:overflow-y-auto">
            <DialogHeader>
              <DialogTitle>What {connection.name} can see</DialogTitle>
              <DialogDescription>The accounts the App is installed on and their repositories.</DialogDescription>
            </DialogHeader>
            {sync.isPending ? (
              <p className="oas:flex oas:items-center oas:gap-2 oas:text-sm" role="status">
                <LoaderCircleIcon className="oas:size-4 oas:animate-spin" aria-hidden /> Asking GitHub...
              </p>
            ) : null}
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
    </TableRow>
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
  ) : undefined;
  return (
    <>
      <ListPage
        title="Connections"
        description="The GitHub Apps OakAssistant works as. Most setups have exactly one."
        query={query}
        icon={<PlugIcon />}
        emptyTitle="No connections yet"
        emptyDescription={admin ? 'Add the GitHub App you created. The setup checklist walks you through it.' : 'An administrator has to add the GitHub App.'}
        emptyAction={addButton}
        actions={query.data && query.data.length > 0 ? addButton : undefined}
      >
        {(rows) => (
          <div className="oas:rounded-lg oas:border oas:bg-card">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>GitHub</TableHead>
                  <TableHead>App ID</TableHead>
                  <TableHead>Installed on</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead>
                    <span className="oas:sr-only">Actions</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((c) => (
                  <ConnectionRow key={c.id} connection={c} admin={admin} />
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </ListPage>
      {adding ? <ConnectionDialog onClose={() => setAdding(false)} /> : null}
    </>
  );
}
