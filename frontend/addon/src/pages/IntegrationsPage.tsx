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
  DropdownMenuItem,
  DropdownMenuSeparator,
  EmptyState,
  Field,
  FieldDescription,
  FieldLabel,
  Input,
  Item,
  ItemActions,
  ItemContent,
  ItemTitle,
  MetaList,
  Page,
  QueryState,
  RowMenu,
  SectionCard,
  Stack,
} from '@oakestra/ui';
import { DataList } from '@oakestra/ui/data-table';
import { CircleCheckIcon, CircleXIcon, LinkIcon, PencilIcon, PlayIcon, PlugIcon, PlusIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';

import {
  type Connection,
  errorText,
  type Integration,
  useConnections,
  useDeleteIntegration,
  useIntegrations,
  useIsAdmin,
  useRepositories,
  useTestIntegration,
} from '../api';
import { AccountRow } from '../components/account-row';
import { BackendErrorAlert } from '../components/backend-error';
import { PendingStatus } from '../components/checks';
import { ConnectionDialog } from '../components/connection-dialogs';
import { IntegrationForm, KIND_LABELS } from '../components/integration-form';
import { SetupBanner } from '../components/setup-banner';
import { returnHandlers } from '../platforms';

// Module scope: this feeds the row model and must keep its identity.
const accountSearchValue = (connection: Connection) => `${connection.name} ${connection.base_url} ${Object.values(connection.config).join(' ')} ${connection.handle}`;
const searchValue = (integration: Integration) => `${integration.name} ${integration.kind} ${integration.base_url}`;

function IntegrationDialog({ integration, onClose }: { integration?: Integration; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{integration ? `Edit ${integration.name}` : 'Add service'}</DialogTitle>
          <DialogDescription>
            A service lets the steps of a workflow call an HTTP API or post to a chat channel. The credential stays on the server.
          </DialogDescription>
        </DialogHeader>
        <IntegrationForm integration={integration} onSaved={onClose} onCancel={onClose} />
      </DialogContent>
    </Dialog>
  );
}

function TestDialog({ integration, onClose }: { integration: Integration; onClose: () => void }) {
  const test = useTestIntegration();
  const [path, setPath] = useState('');
  const chat = integration.kind !== 'http';
  const result = test.data;
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>Test {integration.name}</DialogTitle>
          <DialogDescription>
            {chat
              ? `A real message is posted to the ${KIND_LABELS[integration.kind]} channel of this webhook. Everyone in that channel will see it.`
              : 'Sends a GET request with the stored credential and reports how the service answered.'}
          </DialogDescription>
        </DialogHeader>
        <Stack>
          {chat ? null : (
            <Field>
              <FieldLabel htmlFor="integration-test-path">Path</FieldLabel>
              <Input
                id="integration-test-path"
                value={path}
                onChange={(e) => setPath(e.target.value)}
                autoComplete="off"
                spellCheck={false}
                placeholder="/health"
              />
              <FieldDescription>Appended to {integration.base_url}. Leave empty to request the address itself.</FieldDescription>
            </Field>
          )}
          {test.isPending ? <PendingStatus>Testing...</PendingStatus> : null}
          <BackendErrorAlert title="Could not run the test" error={test.error} />
          {result ? (
            <p className="oas:flex oas:gap-2 oas:text-sm" role="status" data-ok={result.ok}>
              {result.ok ? (
                <CircleCheckIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-success" aria-hidden />
              ) : (
                <CircleXIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-destructive" aria-hidden />
              )}
              <span>{result.message}</span>
            </p>
          ) : null}
        </Stack>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Close
          </Button>
          <Button onClick={() => test.mutate({ id: integration.id, path: chat ? undefined : path.trim() })} loading={test.isPending}>
            <PlayIcon aria-hidden /> {chat ? 'Post a test message' : 'Run test'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function IntegrationRow({ integration, admin }: { integration: Integration; admin: boolean }) {
  const [dialog, setDialog] = useState<'edit' | 'test' | 'delete'>();
  const remove = useDeleteIntegration();
  const close = () => setDialog(undefined);
  return (
    <Item>
      <ItemContent>
        <ItemTitle>
          {integration.name}
          <Badge variant="secondary">{KIND_LABELS[integration.kind]}</Badge>
        </ItemTitle>
        <MetaList size="xs">
          <span className="oas:min-w-0 oas:truncate" title={integration.base_url}>
            {integration.base_url}
          </span>
          <span>{integration.has_secret ? 'Secret stored' : 'No secret'}</span>
          {integration.allow_private_network ? <span>Private network allowed</span> : null}
        </MetaList>
      </ItemContent>
      {admin ? (
        <ItemActions>
          <RowMenu label={`Actions for ${integration.name}`}>
            <DropdownMenuItem onSelect={() => setDialog('test')}>
              <PlayIcon aria-hidden /> Test
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => setDialog('edit')}>
              <PencilIcon aria-hidden /> Edit
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              variant="destructive"
              onSelect={() => {
                remove.reset();
                setDialog('delete');
              }}
            >
              <Trash2Icon aria-hidden /> Delete
            </DropdownMenuItem>
          </RowMenu>
        </ItemActions>
      ) : null}
      {dialog === 'edit' ? <IntegrationDialog integration={integration} onClose={close} /> : null}
      {dialog === 'test' ? <TestDialog integration={integration} onClose={close} /> : null}
      <ConfirmDialog
        open={dialog === 'delete'}
        onOpenChange={(open) => !open && close()}
        title={`Delete ${integration.name}?`}
        description="This only works when no workflow uses the service."
        error={remove.error ? errorText(remove.error) : undefined}
        confirmLabel="Delete service"
        pendingLabel="Deleting..."
        destructive
        pending={remove.isPending}
        onConfirm={() => remove.mutate(integration, { onSuccess: close })}
      />
    </Item>
  );
}

function Accounts({ admin }: { admin: boolean }) {
  const query = useConnections();
  const repositories = useRepositories();
  const [adding, setAdding] = useState(false);
  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add account
    </Button>
  ) : null;
  return (
    <SectionCard
      title="Accounts"
      description="An account is the login OakAssistant works as on a code host such as GitHub. Once one is connected, a workflow can use the Repository trigger to react to issues and pull requests."
      actions={query.data && query.data.length > 0 ? addButton : undefined}
    >
      <QueryState query={query} scope="section" skeleton="list" errorTitle="Could not load the accounts">
        {(rows) =>
          rows.length > 0 ? (
            <DataList
              label="Accounts"
              noun="account"
              data={rows}
              getRowId={(connection) => connection.id}
              searchValue={accountSearchValue}
              hideSearch
              renderItem={(connection) => (
                <AccountRow
                  connection={connection}
                  admin={admin}
                  repositories={(repositories.data ?? []).filter((r) => r.connection_id === connection.id).length}
                />
              )}
            />
          ) : (
            <EmptyState
              size="sm"
              icon={<LinkIcon />}
              title="No accounts yet"
              description={
                admin
                  ? 'Without an account the Repository trigger is not available. Add one here; where the code host offers it, guided steps set it up for you.'
                  : 'An administrator has to add an account before workflows can use the Repository trigger.'
              }
              actions={addButton}
            />
          )
        }
      </QueryState>
      {adding ? <ConnectionDialog onClose={() => setAdding(false)} /> : null}
    </SectionCard>
  );
}

function Services({ admin }: { admin: boolean }) {
  const query = useIntegrations();
  const [adding, setAdding] = useState(false);
  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add service
    </Button>
  ) : null;
  return (
    <SectionCard
      title="Services"
      description="A service is an outside system that the steps of a workflow send to: an HTTP API or a chat channel. A step names the service. Credentials are kept on the server and never shown."
      actions={query.data && query.data.length > 0 ? addButton : undefined}
    >
      <QueryState query={query} scope="section" skeleton="list" errorTitle="Could not load the services">
        {(rows) =>
          rows.length > 0 ? (
            <DataList
              label="Services"
              noun="service"
              data={rows}
              getRowId={(integration) => integration.id}
              searchValue={searchValue}
              hideSearch
              renderItem={(integration) => <IntegrationRow integration={integration} admin={admin} />}
            />
          ) : (
            <EmptyState
              size="sm"
              icon={<PlugIcon />}
              title="No services yet"
              description={
                admin
                  ? 'Add a service so a workflow can call an HTTP API or post to Slack, Mattermost or Discord, for example to announce a triaged issue.'
                  : 'An administrator can add the services workflows may call or post to.'
              }
              actions={addButton}
            />
          )
        }
      </QueryState>
      {adding ? <IntegrationDialog onClose={() => setAdding(false)} /> : null}
    </SectionCard>
  );
}

export function IntegrationsPage() {
  const admin = useIsAdmin();
  return (
    <Page title="Integrations" description="What workflows connect to: the accounts that enable the Repository trigger, and the services their steps send to.">
      {returnHandlers.map(({ kind, Return }) => (
        <Return key={kind} admin={admin} />
      ))}
      <SetupBanner />
      <Accounts admin={admin} />
      <Services admin={admin} />
    </Page>
  );
}
