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
  PageHeader,
  QueryErrorAlert,
  SectionCard,
  Skeleton,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@oakestra/ui';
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
    <TableRow>
      <TableCell className="oas:font-medium">
        {endpoint.name} {endpoint.is_default ? <Badge className="oas:ml-1">Default</Badge> : null}
        {endpoint.decision_model ? (
          <Badge variant="secondary" className="oas:ml-1">
            Decisions
          </Badge>
        ) : null}
      </TableCell>
      <TableCell className="oas:text-muted-foreground">{endpoint.base_url}</TableCell>
      <TableCell>
        {endpoint.serves_chat ? endpoint.default_model : <span className="oas:text-muted-foreground">Decisions only</span>}
        {overrides.length > 0 ? (
          <ul className="oas:mt-1 oas:text-xs oas:text-muted-foreground" aria-label="Models per feature">
            {overrides.map(([id, model]) => (
              <li key={id}>
                {featureLabel(id)}: {model}
              </li>
            ))}
          </ul>
        ) : null}
      </TableCell>
      <TableCell className="oas:text-muted-foreground">{endpoint.has_api_key ? 'Stored' : 'None'}</TableCell>
      <TableCell>
        {admin ? (
          <div className="oas:flex oas:flex-wrap oas:gap-1">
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
          </div>
        ) : null}
      </TableCell>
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
    </TableRow>
  );
}

export function LLMEndpointsPage() {
  const query = useLLMEndpoints();
  const features = useFeatures();
  const admin = useIsAdmin();
  const [adding, setAdding] = useState(false);
  const featureLabel = (id: string) => features.data?.find((f) => f.id === id)?.label ?? id;
  const rows = query.data;
  const chatRows = rows?.filter((e) => e.serves_chat) ?? [];
  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add endpoint
    </Button>
  ) : undefined;
  return (
    <div className="oas:space-y-6">
      <PageHeader title="Models" description="The language model writes the reviews. An optional decision model makes the quick decisions." />
      <SetupBanner />
      {query.isError ? (
        <QueryErrorAlert title="Could not load models" error={query.error} onRetry={() => void query.refetch()} />
      ) : !rows ? (
        <Skeleton className="oas:h-32 oas:w-full" />
      ) : (
        <>
          <SectionCard
            title="Language model"
            description="The servers that write the reviews. The default one is used unless a repository picks another."
            action={chatRows.length > 0 ? addButton : undefined}
            flush={chatRows.length > 0}
          >
            {chatRows.length === 0 ? (
              <EmptyState
                className="oas:rounded-lg oas:border oas:border-dashed"
                icon={<BrainCircuitIcon />}
                title="No LLM endpoints yet"
                description={admin ? 'Add the address of a language model server so OakAssistant can write reviews.' : 'An administrator has to add a language model server.'}
                action={addButton}
              />
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Name</TableHead>
                    <TableHead>Address</TableHead>
                    <TableHead>Model</TableHead>
                    <TableHead>API key</TableHead>
                    <TableHead>
                      <span className="oas:sr-only">Actions</span>
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {rows.map((e) => (
                    <EndpointRow key={e.id} endpoint={e} admin={admin} featureLabel={featureLabel} />
                  ))}
                </TableBody>
              </Table>
            )}
          </SectionCard>
          <DecisionModelCard endpoints={rows} admin={admin} />
        </>
      )}
      {adding ? <EndpointDialog onClose={() => setAdding(false)} /> : null}
    </div>
  );
}
