import {
  Badge,
  Button,
  ConfirmDialog,
  Dialog,
  DialogContent,
  DialogDescription,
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
  RowMenu,
  SectionCard,
} from '@oakestra/ui';
import { DataList } from '@oakestra/ui/data-table';
import { BrainCircuitIcon, PencilIcon, PlusIcon, ShieldCheckIcon, StarIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';

import {
  type Check,
  errorText,
  type LLMEndpoint,
  useDeleteLLMEndpoint,
  useIsAdmin,
  useLLMEndpoints,
  useMakeDefaultEndpoint,
  useVerifyLLMEndpoint,
} from '../api';
import { CheckDialog, SavedCheckResult } from '../components/checks';
import { KITS, kitLabel } from '../lib';
import { LLMEndpointForm } from '../components/llm-endpoint-form';
import { DecisionModelCard } from '../components/decision-model-card';
import { SetupBanner } from '../components/setup-banner';

// Module scope: this feeds the row model and must keep its identity.
const searchValue = (endpoint: LLMEndpoint) => `${endpoint.name} ${endpoint.base_url} ${endpoint.default_model}`;

function EndpointDialog({ endpoint, onClose }: { endpoint?: LLMEndpoint; onClose: () => void }) {
  const verify = useVerifyLLMEndpoint();
  const [saved, setSaved] = useState<LLMEndpoint>();
  const [checks, setChecks] = useState<Check[]>();
  const check = async (target: LLMEndpoint) => {
    setChecks(undefined);
    try {
      setChecks((await verify.mutateAsync(target.id)).checks);
    } catch {
      // verify.error is shown in the result.
    }
  };
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{endpoint ? `Edit ${endpoint.name}` : 'Add model server'}</DialogTitle>
          <DialogDescription>
            A model server runs a language model and speaks the OpenAI API. Saving it also checks that it answers.
          </DialogDescription>
        </DialogHeader>
        {saved ? (
          <SavedCheckResult
            name={saved.name}
            pendingText="Checking. This can take a minute while the model answers."
            pending={verify.isPending}
            error={verify.error}
            checks={checks}
            onCheckAgain={() => void check(saved)}
            onClose={onClose}
          />
        ) : (
          <LLMEndpointForm
            idPrefix="llm"
            endpoint={endpoint}
            kits={KITS}
            withOverrides
            submitLabel="Save and check"
            onSaved={async (next) => {
              setSaved(next);
              await check(next);
            }}
            onCancel={onClose}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function EndpointRow({ endpoint, admin }: { endpoint: LLMEndpoint; admin: boolean }) {
  const [dialog, setDialog] = useState<'edit' | 'check' | 'delete'>();
  const verify = useVerifyLLMEndpoint();
  const makeDefault = useMakeDefaultEndpoint();
  const remove = useDeleteLLMEndpoint();
  const close = () => setDialog(undefined);
  const overrides = Object.entries(endpoint.kit_models);
  const overrideText = overrides.map(([id, model]) => `${kitLabel(id)} ${model}`).join(', ');
  return (
    <Item>
      <ItemContent>
        <ItemTitle>
          {endpoint.name}
          {endpoint.is_default ? <Badge variant="secondary">Default</Badge> : null}
          {endpoint.decision_model ? <Badge variant="secondary">Decisions</Badge> : null}
        </ItemTitle>
        <MetaList size="xs">
          <span className="oas:min-w-0 oas:truncate" title={endpoint.base_url}>
            {endpoint.base_url}
          </span>
          <span className="oas:min-w-0 oas:truncate" title={endpoint.default_model}>
            {endpoint.default_model}
          </span>
          <span>{endpoint.has_api_key ? 'API key stored' : 'No API key'}</span>
          {overrides.length > 0 ? (
            <span className="oas:min-w-0 oas:truncate" title={overrideText}>
              Per step type: {overrideText}
            </span>
          ) : null}
        </MetaList>
      </ItemContent>
      {admin ? (
        <ItemActions>
          <RowMenu label={`Actions for ${endpoint.name}`}>
            <DropdownMenuItem onSelect={() => { setDialog('check'); verify.mutate(endpoint.id); }}>
              <ShieldCheckIcon aria-hidden /> Check
            </DropdownMenuItem>
            {endpoint.is_default ? null : (
              <DropdownMenuItem disabled={makeDefault.isPending} onSelect={() => makeDefault.mutate(endpoint)}>
                <StarIcon aria-hidden /> Make default
              </DropdownMenuItem>
            )}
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
        description="This only works when no repository is set to use this model server. If one does, point it to another model server or to the default first."
        error={remove.error ? errorText(remove.error) : undefined}
        confirmLabel="Delete model server"
        pendingLabel="Deleting..."
        destructive
        pending={remove.isPending}
        onConfirm={() => remove.mutate(endpoint, { onSuccess: close })}
      />
    </Item>
  );
}

export function LLMEndpointsPage() {
  const query = useLLMEndpoints();
  const admin = useIsAdmin();
  const [adding, setAdding] = useState(false);
  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add model server
    </Button>
  ) : null;
  return (
    <Page title="Models" description="The language model does the work. An optional decision model answers quick questions.">
      <SetupBanner />
      <QueryState query={query} skeleton="cards" errorTitle="Could not load the models">
        {(rows) => {
          // A decisions-only server belongs to the decision model card below, not to this list.
          const chat = rows.filter((e) => e.serves_chat);
          return (
            <>
              <SectionCard
                title="Language model"
                description="The model servers that run the language models. The default one is used unless a repository picks another."
                actions={chat.length > 0 ? addButton : undefined}
              >
                {chat.length > 0 ? (
                  <DataList
                    label="Model servers"
                    noun="model server"
                    data={chat}
                    getRowId={(endpoint) => endpoint.id}
                    searchValue={searchValue}
                    hideSearch
                    renderItem={(endpoint) => <EndpointRow endpoint={endpoint} admin={admin} />}
                  />
                ) : (
                  <EmptyState
                    size="sm"
                    icon={<BrainCircuitIcon />}
                    title="No model servers yet"
                    description={admin ? 'Add a model server so OakAssistant can start working.' : 'An administrator has to add a model server.'}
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
