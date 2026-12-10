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
  ItemTitle,
  Page,
  QueryState,
  SectionCard,
} from '@oakestra/ui';
import { DataList } from '@oakestra/ui/data-table';
import { BrainCircuitIcon, PlusIcon } from 'lucide-react';
import { useState } from 'react';

import {
  type Check,
  type LLMEndpoint,
  useDeleteLLMEndpoint,
  useFeatures,
  useIsAdmin,
  useLLMEndpoints,
  useMakeDefaultEndpoint,
  useVerifyLLMEndpoint,
} from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { CheckDialog, CheckList, PendingStatus } from '../components/checks';
import { LLMEndpointForm } from '../components/llm-endpoint-form';
import { DecisionModelCard } from '../components/decision-model-card';
import { SetupBanner } from '../components/setup-banner';

// Module scope: this feeds the row model and must keep its identity.
const searchValue = (endpoint: LLMEndpoint) => `${endpoint.name} ${endpoint.base_url} ${endpoint.default_model}`;

function EndpointDialog({ endpoint, onClose }: { endpoint?: LLMEndpoint; onClose: () => void }) {
  const features = useFeatures();
  const verify = useVerifyLLMEndpoint();
  const [checks, setChecks] = useState<Check[]>();
  const [checking, setChecking] = useState(false);
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="oas:max-h-[90vh] oas:overflow-y-auto oas:sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{endpoint ? `Edit ${endpoint.name}` : 'Add an LLM endpoint'}</DialogTitle>
          <DialogDescription>
            An LLM endpoint is a server that runs a language model and speaks the OpenAI API. Saving it also checks that it answers.
          </DialogDescription>
        </DialogHeader>
        {checking || checks ? (
          <div className="oas:space-y-4">
            {checking ? <PendingStatus>Checking. This can take a minute while the model answers.</PendingStatus> : null}
            <BackendErrorAlert title="The check could not be run" error={verify.error} />
            {checks ? <CheckList checks={checks} /> : null}
            <DialogFooter>
              <Button onClick={onClose} disabled={checking}>
                Close
              </Button>
            </DialogFooter>
          </div>
        ) : (
          <LLMEndpointForm
            idPrefix="llm"
            endpoint={endpoint}
            features={features.data}
            withOverrides
            submitLabel="Save and check"
            onSaved={async (saved) => {
              setChecking(true);
              try {
                setChecks((await verify.mutateAsync(saved.id)).checks);
              } catch {
                // verify.error is shown above.
              } finally {
                setChecking(false);
              }
            }}
            onCancel={onClose}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function EndpointRow({ endpoint, admin, featureLabel }: { endpoint: LLMEndpoint; admin: boolean; featureLabel: (id: string) => string }) {
  const [dialog, setDialog] = useState<'edit' | 'check' | 'delete'>();
  const verify = useVerifyLLMEndpoint();
  const makeDefault = useMakeDefaultEndpoint();
  const remove = useDeleteLLMEndpoint();
  const close = () => setDialog(undefined);
  const overrides = Object.entries(endpoint.feature_models);
  return (
    <Item>
      <ItemContent>
        <ItemTitle>
          {endpoint.name}
          {endpoint.is_default ? <Badge>Default</Badge> : null}
          {endpoint.decision_model ? <Badge variant="secondary">Decisions</Badge> : null}
        </ItemTitle>
        <FactList layout="inline">
          <Fact label="Address">{endpoint.base_url}</Fact>
          <Fact label="Model">
            {endpoint.serves_chat ? endpoint.default_model : <span className="oas:text-muted-foreground">Decisions only</span>}
          </Fact>
          <Fact label="API key">{endpoint.has_api_key ? 'Stored' : 'None'}</Fact>
        </FactList>
        {overrides.length > 0 ? (
          <ul className="oas:text-xs oas:text-muted-foreground" aria-label="Models per feature">
            {overrides.map(([id, model]) => (
              <li key={id}>
                {featureLabel(id)}: {model}
              </li>
            ))}
          </ul>
        ) : null}
      </ItemContent>
      {admin ? (
        <ItemActions>
          {endpoint.serves_chat ? (
            <Button size="sm" variant="outline" onClick={() => { setDialog('check'); verify.mutate(endpoint.id); }}>
              Check
            </Button>
          ) : null}
          {endpoint.is_default || !endpoint.serves_chat ? null : (
            <Button size="sm" variant="outline" onClick={() => makeDefault.mutate(endpoint)} disabled={makeDefault.isPending}>
              Make default
            </Button>
          )}
          {endpoint.serves_chat ? (
            <Button size="sm" variant="outline" onClick={() => setDialog('edit')}>
              Edit
            </Button>
          ) : null}
          <Button size="sm" variant="ghost" onClick={() => { remove.reset(); setDialog('delete'); }}>
            Delete
          </Button>
        </ItemActions>
      ) : null}
      {dialog === 'edit' ? <EndpointDialog endpoint={endpoint} onClose={close} /> : null}
      {dialog === 'check' ? (
        <CheckDialog
          name={endpoint.name}
          description="Tries the server with your key, looks for the model and lets it answer once, including a call of a tool."
          pendingText="Checking. This can take a minute while the model answers."
          pending={verify.isPending}
          error={verify.error}
          checks={verify.data?.checks}
          onClose={close}
        />
      ) : null}
      <ConfirmDialog
        open={dialog === 'delete'}
        onOpenChange={(open) => !open && close()}
        title={`Delete ${endpoint.name}?`}
        description={
          <>
            <span className="oas:block">
              This only works when no repository is set to use this endpoint. If one does, point it to another endpoint or to the default
              first.
            </span>
            {remove.error ? <BackendErrorAlert className="oas:mt-3" title="It could not be deleted" error={remove.error} /> : null}
          </>
        }
        confirmLabel="Delete endpoint"
        destructive
        pending={remove.isPending}
        onConfirm={() => remove.mutate(endpoint, { onSuccess: close })}
      />
    </Item>
  );
}

export function LLMEndpointsPage() {
  const query = useLLMEndpoints();
  const features = useFeatures();
  const admin = useIsAdmin();
  const [adding, setAdding] = useState(false);
  const featureLabel = (id: string) => features.data?.find((f) => f.id === id)?.label ?? id;
  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add endpoint
    </Button>
  ) : null;
  return (
    <Page title="Models" description="The language model writes the reviews. An optional decision model makes the quick decisions.">
      <SetupBanner />
      <QueryState query={query} skeleton="cards" errorTitle="Could not load models">
        {(rows) => {
          const hasChat = rows.some((e) => e.serves_chat);
          return (
            <>
              <SectionCard
                title="Language model"
                description="The servers that write the reviews. The default one is used unless a repository picks another."
                actions={hasChat ? addButton : undefined}
              >
                {hasChat ? (
                  <DataList
                    label="LLM endpoints"
                    noun="endpoint"
                    data={rows}
                    getRowId={(endpoint) => endpoint.id}
                    searchValue={searchValue}
                    hideSearch
                    renderItem={(endpoint) => <EndpointRow endpoint={endpoint} admin={admin} featureLabel={featureLabel} />}
                  />
                ) : (
                  <EmptyState
                    icon={<BrainCircuitIcon />}
                    title="No LLM endpoints yet"
                    description={admin ? 'Add the address of a language model server so OakAssistant can write reviews.' : 'An administrator has to add a language model server.'}
                    actions={addButton}
                  />
                )}
              </SectionCard>
              <DecisionModelCard endpoints={rows} admin={admin} />
            </>
          );
        }}
      </QueryState>
      {adding ? <EndpointDialog onClose={() => setAdding(false)} /> : null}
    </Page>
  );
}
