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
import { CircleCheckIcon, CircleXIcon, PencilIcon, PlayIcon, PlugIcon, PlusIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';

import { errorText, type Integration, useDeleteIntegration, useIntegrations, useIsAdmin, useTestIntegration } from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { PendingStatus } from '../components/checks';
import { IntegrationForm, KIND_LABELS } from '../components/integration-form';

// Module scope: this feeds the row model and must keep its identity.
const searchValue = (integration: Integration) => `${integration.name} ${integration.kind} ${integration.base_url}`;

function IntegrationDialog({ integration, onClose }: { integration?: Integration; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{integration ? `Edit ${integration.name}` : 'Add integration'}</DialogTitle>
          <DialogDescription>
            An integration lets workflows call an HTTP service or post to a chat channel. The credential stays on the server.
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
              <FieldDescription>Appended to {integration.base_url}. Leave empty to request the base URL itself.</FieldDescription>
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
        description="This only works when no workflow uses the integration."
        error={remove.error ? errorText(remove.error) : undefined}
        confirmLabel="Delete integration"
        pendingLabel="Deleting..."
        destructive
        pending={remove.isPending}
        onConfirm={() => remove.mutate(integration, { onSuccess: close })}
      />
    </Item>
  );
}

export function IntegrationsPage() {
  const query = useIntegrations();
  const admin = useIsAdmin();
  const [adding, setAdding] = useState(false);
  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add integration
    </Button>
  ) : null;
  return (
    <Page title="Integrations" description="The outside services workflows can reach: HTTP APIs and chat channels.">
      <QueryState query={query} skeleton="cards" errorTitle="Could not load the integrations">
        {(rows) => (
          <SectionCard
            title="Services"
            description="Workflows name an integration to send a request or a message. Credentials are kept on the server and never shown."
            actions={rows.length > 0 ? addButton : undefined}
          >
            {rows.length > 0 ? (
              <DataList
                label="Integrations"
                noun="integration"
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
                title="No integrations yet"
                description={
                  admin
                    ? 'Integrations let a workflow call an HTTP service or post to Slack, Mattermost or Discord, for example to announce a triaged issue. Add one to use it in a workflow.'
                    : 'An administrator can add the services workflows may call or post to.'
                }
                actions={addButton}
              />
            )}
          </SectionCard>
        )}
      </QueryState>
      {adding ? <IntegrationDialog onClose={() => setAdding(false)} /> : null}
    </Page>
  );
}
