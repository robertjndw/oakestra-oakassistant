import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DisabledReason,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  Label,
  RadioGroup,
  RadioGroupItem,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Stack,
  SubmitButton,
} from '@oakestra/ui';
import { RefreshCwIcon } from 'lucide-react';
import { useRef, useState } from 'react';

import {
  errorText,
  type DecisionVerifyResult,
  type LLMEndpoint,
  type ModelCapability,
  useEndpointModels,
  useProbeModels,
  useSaveLLMEndpoint,
  useSetDecisionModel,
  useVerifyDecision,
} from '../api';
import { errorFor, formLevelError } from '../lib';
import { BackendErrorAlert } from './backend-error';
import { PendingStatus } from './checks';
import { DecisionResult } from './decision-result';

type Source = 'existing' | 'new';

interface Loaded {
  models: string[];
  capabilities?: Record<string, ModelCapability[]>;
}

/** Decision models first, models the server said nothing about next, chat-only ones last (and disabled). */
function rank(model: string, capabilities: Loaded['capabilities']): number {
  const caps = capabilities?.[model];
  if (!caps) return 1;
  return caps.includes('decisions') ? 0 : 2;
}

function ModelField({
  id,
  value,
  onChange,
  loaded,
  loading,
  error,
}: {
  id: string;
  value: string;
  onChange: (value: string) => void;
  loaded: Loaded;
  loading: boolean;
  error?: string;
}) {
  const reported = Object.keys(loaded.capabilities ?? {}).length > 0;
  const options = [...loaded.models].sort((a, b) => rank(a, loaded.capabilities) - rank(b, loaded.capabilities));
  let hint = 'Press "Load models" to choose from the models of the server, or type the name.';
  if (loading) hint = 'Asking the server for its models...';
  else if (reported) hint = 'Only models that serve decisions can be chosen.';
  else if (loaded.models.length > 0) hint = 'The server does not say which models serve decisions. Pick one or type the name.';
  return (
    <Field data-invalid={!!error}>
      <FieldLabel htmlFor={id}>Model</FieldLabel>
      {reported ? (
        <Select value={value} onValueChange={onChange}>
          <SelectTrigger id={id} className="oas:w-full" aria-invalid={!!error}>
            <SelectValue placeholder="Choose a model" />
          </SelectTrigger>
          <SelectContent>
            {options.map((m) => {
              const chatOnly = rank(m, loaded.capabilities) === 2;
              return (
                <SelectItem key={m} value={m} disabled={chatOnly}>
                  <span className="oas:flex oas:items-center oas:gap-2">
                    {m}
                    {rank(m, loaded.capabilities) === 0 ? <Badge variant="secondary">Decisions</Badge> : null}
                    {chatOnly ? <span className="oas:text-xs oas:text-muted-foreground">Chat only</span> : null}
                  </span>
                </SelectItem>
              );
            })}
          </SelectContent>
        </Select>
      ) : (
        <>
          <Input
            id={id}
            value={value}
            onChange={(e) => onChange(e.target.value)}
            list={`${id}-models`}
            autoComplete="off"
            spellCheck={false}
            placeholder="Name of the model"
            aria-invalid={!!error}
          />
          <datalist id={`${id}-models`}>
            {loaded.models.map((m) => (
              <option key={m} value={m} />
            ))}
          </datalist>
        </>
      )}
      <FieldDescription>{hint}</FieldDescription>
      <FieldError>{error}</FieldError>
    </Field>
  );
}

/**
 * Picks the model server and model that answer workflow conditions and decide labels, issue types
 * and the like, saves them and runs the decision check. The model list comes from the server
 * itself, with the models that serve decisions first. A server that is not added yet becomes a
 * decisions-only model server.
 */
export function DecisionModelDialog({
  endpoints,
  current,
  onClose,
}: {
  endpoints: LLMEndpoint[];
  /** The model server that provides the decision model now, when changing it. */
  current?: LLMEndpoint;
  onClose: () => void;
}) {
  const [source, setSource] = useState<Source>(endpoints.length > 0 ? 'existing' : 'new');
  const [endpointId, setEndpointId] = useState(current?.id ?? (endpoints.length === 1 ? (endpoints[0]?.id ?? '') : ''));
  const [name, setName] = useState('Decision model server');
  const [baseUrl, setBaseUrl] = useState('');
  const [apiKey, setApiKey] = useState('');
  const [model, setModel] = useState(current?.decision_model ?? '');
  const [loaded, setLoaded] = useState<Loaded>({ models: [] });
  const [probeError, setProbeError] = useState<string>();
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const [result, setResult] = useState<DecisionVerifyResult>();
  const [busy, setBusy] = useState(false);
  const probe = useProbeModels();
  const setDecision = useSetDecisionModel();
  const create = useSaveLLMEndpoint();
  const verify = useVerifyDecision();
  // A counter so an answer that arrives after the inputs changed is dropped.
  const round = useRef(0);
  const saveError = setDecision.error ?? create.error;
  const selected = endpoints.find((e) => e.id === endpointId);
  const validAddress = /^https?:\/\/\S+$/.test(baseUrl.trim());
  const error = (field: string) => (localError?.field === field ? localError.message : (field === 'base_url' ? probeError : undefined) ?? errorFor(saveError, field));

  async function load(input: { base_url: string; api_key?: string; endpoint_id?: string }) {
    const mine = ++round.current;
    setProbeError(undefined);
    try {
      const answer = await probe.mutateAsync(input);
      if (mine !== round.current) return;
      setLoaded({ models: answer.models, capabilities: answer.capabilities });
    } catch (e) {
      if (mine !== round.current) return;
      setLoaded({ models: [] });
      setProbeError(`${errorText(e)} You can type the model name instead.`);
    }
  }

  function forget() {
    round.current++;
    setLoaded({ models: [] });
    setProbeError(undefined);
    probe.reset();
  }

  // The list of an endpoint that is already stored loads by itself; its key stays on the server.
  const stored = useEndpointModels(selected, source === 'existing');
  const shown: Loaded = source === 'existing' ? (stored.data ?? { models: [] }) : loaded;
  const storedError = stored.error ? `${errorText(stored.error)} You can type the model name instead.` : undefined;

  const loadNew = () => {
    if (validAddress) void load({ base_url: baseUrl.trim(), ...(apiKey.trim() ? { api_key: apiKey.trim() } : {}) });
  };

  function fail(field: string, message: string) {
    setLocalError({ field, message });
    document.getElementById(`decision-${field}`)?.focus();
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    setDecision.reset();
    create.reset();
    if (source === 'existing' && !selected) return fail('endpoint', 'Choose a model server.');
    if (source === 'new') {
      if (!name.trim()) return fail('name', 'Enter a name for the model server.');
      if (!validAddress) return fail('base_url', 'Enter the address of the model server, starting with http:// or https://, for example http://10.0.0.5:8095/v1');
    }
    if (!model.trim()) return fail('model', 'Choose a model, or type its name.');
    setBusy(true);
    try {
      const saved =
        source === 'existing' && selected
          ? await setDecision.mutateAsync({ id: selected.id, model: model.trim() })
          : await create.mutateAsync({
              input: {
                name: name.trim(),
                base_url: baseUrl.trim(),
                default_model: '',
                decision_model: model.trim(),
                ...(apiKey.trim() ? { api_key: apiKey.trim() } : {}),
              },
            });
      setApiKey('');
      setResult(await verify.mutateAsync(saved.id));
    } catch {
      // The save error shows at its field, a failed check in the alert below.
    } finally {
      setBusy(false);
    }
  }

  const saved = setDecision.isSuccess || create.isSuccess;
  const showResult = !!result || (saved && (busy || verify.isError));
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{current ? 'Edit the decision model' : 'Set up a decision model'}</DialogTitle>
          <DialogDescription>
            A decision model answers short questions fast, such as whether a workflow's condition holds or which labels fit an issue. Saving it
            also checks that it answers.
          </DialogDescription>
        </DialogHeader>
        {showResult ? (
          <Stack>
            {busy ? <PendingStatus>Checking. The model answers a test decision.</PendingStatus> : null}
            <BackendErrorAlert title="Could not run the check" error={verify.error} />
            {result ? <DecisionResult result={result} /> : null}
            <DialogFooter>
              {result || verify.isError ? (
                <Button
                  variant="outline"
                  onClick={() => {
                    setResult(undefined);
                    setDecision.reset();
                    create.reset();
                    verify.reset();
                    // A model server created above is stored now.
                    setSource('existing');
                  }}
                  disabled={busy}
                >
                  Back
                </Button>
              ) : null}
              <Button onClick={onClose} disabled={busy}>
                Close
              </Button>
            </DialogFooter>
          </Stack>
        ) : (
          <form onSubmit={(event) => void submit(event)} noValidate className="oas:space-y-4">
            <FieldGroup className="oas:gap-4">
              <BackendErrorAlert
                title="Could not save the decision model"
                error={formLevelError(saveError, 'decision_model', 'model', 'base_url', 'api_key', 'name')}
              />
              <RadioGroup
                value={source}
                onValueChange={(v) => {
                  setSource(v as Source);
                  forget();
                }}
                aria-label="Model server"
              >
                <div className="oas:flex oas:items-center oas:gap-2">
                  <RadioGroupItem value="existing" id="decision-source-existing" disabled={endpoints.length === 0} />
                  <Label htmlFor="decision-source-existing">A model server I already added</Label>
                </div>
                {source === 'existing' ? (
                  <Field className="oas:pl-6" data-invalid={!!error('endpoint')}>
                    <Select
                      value={endpointId}
                      onValueChange={(id) => {
                        setEndpointId(id);
                        setModel('');
                      }}
                    >
                      <SelectTrigger id="decision-endpoint" className="oas:w-full" aria-label="Model server">
                        <SelectValue placeholder="Choose a model server" />
                      </SelectTrigger>
                      <SelectContent>
                        {endpoints.map((e) => (
                          <SelectItem key={e.id} value={e.id}>
                            {e.name} ({e.base_url})
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <FieldError>{error('endpoint')}</FieldError>
                  </Field>
                ) : null}
                <div className="oas:flex oas:items-center oas:gap-2">
                  <RadioGroupItem value="new" id="decision-source-new" />
                  <Label htmlFor="decision-source-new">Another model server</Label>
                </div>
                {source === 'new' ? (
                  <div className="oas:space-y-4 oas:pl-6">
                    <Field data-invalid={!!error('name')}>
                      <FieldLabel htmlFor="decision-name">Name</FieldLabel>
                      <Input id="decision-name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" aria-invalid={!!error('name')} />
                      <FieldError>{error('name')}</FieldError>
                    </Field>
                    <Field data-invalid={!!error('base_url')}>
                      <FieldLabel htmlFor="decision-base_url">Address</FieldLabel>
                      <Input
                        id="decision-base_url"
                        value={baseUrl}
                        onChange={(e) => {
                          setBaseUrl(e.target.value);
                          forget();
                          setLocalError(undefined);
                        }}
                        onBlur={() => apiKey.trim() && loadNew()}
                        autoComplete="off"
                        spellCheck={false}
                        placeholder="http://10.0.0.1:8095/v1"
                        aria-invalid={!!error('base_url')}
                      />
                      <FieldError>{error('base_url')}</FieldError>
                    </Field>
                    <Field data-invalid={!!error('api_key')}>
                      <FieldLabel htmlFor="decision-api_key">API key</FieldLabel>
                      <Input
                        id="decision-api_key"
                        type="password"
                        value={apiKey}
                        onChange={(e) => {
                          setApiKey(e.target.value);
                          forget();
                        }}
                        onBlur={() => validAddress && loadNew()}
                        autoComplete="new-password"
                        placeholder="sk-ooa-..."
                        aria-invalid={!!error('api_key')}
                      />
                      <FieldDescription>This model server only answers decisions; it cannot run agent steps. Leave the key empty if it needs none.</FieldDescription>
                      <FieldError>{error('api_key')}</FieldError>
                    </Field>
                  </div>
                ) : null}
              </RadioGroup>
              <ModelField
                id="decision-model"
                value={model}
                onChange={(m) => {
                  setModel(m);
                  setLocalError(undefined);
                  setDecision.reset();
                  create.reset();
                }}
                loaded={shown}
                loading={source === 'existing' ? stored.isFetching : probe.isPending}
                error={error('model') ?? error('decision_model') ?? (source === 'existing' ? storedError : undefined)}
              />
              {source === 'new' ? (
                <DisabledReason className="oas:w-fit" reason={validAddress ? undefined : 'Enter the address first.'}>
                  <Button type="button" variant="outline" size="sm" className="oas:w-fit" onClick={loadNew} disabled={!validAddress} loading={probe.isPending}>
                    <RefreshCwIcon aria-hidden />
                    Load models
                  </Button>
                </DisabledReason>
              ) : null}
            </FieldGroup>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
                Cancel
              </Button>
              <SubmitButton pending={busy} pendingLabel="Saving and checking...">
                Save and check
              </SubmitButton>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
