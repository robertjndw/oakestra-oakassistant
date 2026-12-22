import {
  Button,
  DialogFooter,
  DisabledReason,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  InlineCode,
  SubmitButton,
} from '@oakestra/ui';
import { RefreshCwIcon } from 'lucide-react';
import { useRef, useState } from 'react';

import { errorText, type LLMEndpoint, useProbeModels, useSaveLLMEndpoint } from '../api';
import { errorFor, formLevelError } from '../lib';
import { BackendErrorAlert } from './backend-error';

function ModelSelect({
  id,
  value,
  onChange,
  models,
  placeholder,
  allowEmpty,
}: {
  id: string;
  value: string;
  onChange: (value: string) => void;
  models: string[];
  placeholder: string;
  allowEmpty?: boolean;
}) {
  const options = value && !models.includes(value) ? [value, ...models] : models;
  return (
    <Select value={value || (allowEmpty ? '__default' : '')} onValueChange={(v) => onChange(v === '__default' ? '' : v)}>
      <SelectTrigger id={id} className="oas:w-full">
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent>
        {allowEmpty ? <SelectItem value="__default">{placeholder}</SelectItem> : null}
        {options.map((m) => (
          <SelectItem key={m} value={m}>
            {m}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

/**
 * Create or edit a model server. The model is picked from the list the server itself reports, so
 * the list can be loaded (with the typed address and key, nothing is saved yet) before saving. When
 * the server cannot be asked, the model name can still be typed by hand.
 */
export function LLMEndpointForm({
  endpoint,
  kits = [],
  idPrefix,
  submitLabel = 'Save',
  withOverrides = false,
  onSaved,
  onCancel,
}: {
  endpoint?: LLMEndpoint;
  /** The step types a model can be set for; stored as `kit_models` by their runner kit id. */
  kits?: readonly { id: string; label: string }[];
  idPrefix: string;
  submitLabel?: string;
  /** A model per step type; the checklist leaves them out. */
  withOverrides?: boolean;
  onSaved: (endpoint: LLMEndpoint) => void | Promise<unknown>;
  /** Given inside a dialog, which then gets the dialog's footer with Cancel next to the submit button. */
  onCancel?: () => void;
}) {
  const [saved, setSaved] = useState<LLMEndpoint | undefined>(endpoint);
  const [name, setName] = useState(endpoint?.name ?? 'My language model');
  const [baseUrl, setBaseUrl] = useState(endpoint?.base_url ?? '');
  const [apiKey, setApiKey] = useState('');
  const [model, setModel] = useState(endpoint?.default_model ?? '');
  const [overrides, setOverrides] = useState<Record<string, string>>(endpoint?.kit_models ?? {});
  const [list, setList] = useState<string[]>([]);
  const [probeError, setProbeError] = useState<string>();
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const [busy, setBusy] = useState(false);
  const save = useSaveLLMEndpoint();
  const probe = useProbeModels();
  // What the last probe was asked, and a counter so an answer that arrives after the inputs
  // changed is dropped instead of filling the list with models of another server.
  const asked = useRef('');
  const round = useRef(0);
  const id = (field: string) => `${idPrefix}-${field}`;
  const error = (field: string) =>
    localError?.field === field
      ? localError.message
      : (field === 'base_url' ? probeError : undefined) ?? errorFor(save.error, field, field === 'default_model' ? 'model' : field);

  const validAddress = /^https?:\/\/\S+$/.test(baseUrl.trim());
  // A stored key is used by the backend when the key is not typed again.
  const canProbe = validAddress && (!!apiKey.trim() || !!saved?.has_api_key);

  function fail(field: string, message: string) {
    setLocalError({ field, message });
    document.getElementById(id(field))?.focus();
  }

  // Errors from the last save refer to the values at that time, so they go stale as soon as
  // their field is edited.
  function clearError(...fields: string[]) {
    if (localError && fields.includes(localError.field)) setLocalError(undefined);
    if (errorFor(save.error, ...fields)) save.reset();
  }

  // The list belongs to the address and key it was loaded with.
  function forgetModels() {
    round.current++;
    asked.current = '';
    setList([]);
    setProbeError(undefined);
    probe.reset();
  }

  async function loadModels(force: boolean) {
    const key = `${baseUrl.trim()}\n${apiKey.trim()}`;
    if (!validAddress || (!force && key === asked.current)) return;
    asked.current = key;
    const mine = ++round.current;
    setProbeError(undefined);
    try {
      const { models, capabilities } = await probe.mutateAsync({
        base_url: baseUrl.trim(),
        ...(apiKey.trim() ? { api_key: apiKey.trim() } : saved ? { endpoint_id: saved.id } : {}),
      });
      if (mine !== round.current) return;
      // A server that says what each model serves may also list embedding and decision models,
      // which cannot run an agent. One that says nothing keeps its whole list.
      setList(models.filter((m) => !capabilities?.[m] || capabilities[m].includes('chat')));
      clearError('base_url', 'api_key', 'default_model');
    } catch (e) {
      if (mine !== round.current) return;
      setList([]);
      asked.current = '';
      setProbeError(`${errorText(e)} You can type the model name instead.`);
    }
  }

  function changeModel(value: string) {
    setModel(value);
    clearError('default_model', 'model');
  }

  // Loading on blur saves a click once address and key are both there; typing never triggers it.
  const autoLoad = () => {
    if (canProbe && apiKey.trim()) void loadModels(false);
  };

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    if (!name.trim()) return fail('name', 'Enter a name, for example "Oakestra OpenAI API".');
    if (!validAddress) {
      return fail('base_url', 'Enter the address of the model server, starting with http:// or https://, for example http://10.0.0.5:8095/v1');
    }
    if (!model.trim()) return fail('default_model', 'Choose a model. Press "Load models" to get the list, or type its name.');
    setBusy(true);
    try {
      const cleanOverrides = Object.fromEntries(Object.entries(overrides).filter(([, v]) => v.trim()));
      const result = await save.mutateAsync({
        id: saved?.id,
        input: {
          name: name.trim(),
          base_url: baseUrl.trim(),
          default_model: model.trim(),
          ...(apiKey.trim() ? { api_key: apiKey.trim() } : {}),
          ...(withOverrides || saved ? { kit_models: cleanOverrides } : {}),
        },
      });
      setSaved(result);
      setApiKey('');
      await onSaved(result);
    } catch {
      // Shown from save.error below.
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={(event) => void submit(event)} noValidate className="oas:space-y-4">
      <FieldGroup className="oas:gap-4">
        <BackendErrorAlert
          title="Could not save the model server"
          error={formLevelError(save.error, 'name', 'base_url', 'default_model', 'api_key', 'model')}
        />
        <Field data-invalid={!!error('name')}>
          <FieldLabel htmlFor={id('name')}>Name</FieldLabel>
          <Input
            id={id('name')}
            value={name}
            onChange={(e) => {
              setName(e.target.value);
              clearError('name');
            }}
            autoComplete="off"
            aria-invalid={!!error('name')}
          />
          <FieldError>{error('name')}</FieldError>
        </Field>
        <Field data-invalid={!!error('base_url')}>
          <FieldLabel htmlFor={id('base_url')}>Address</FieldLabel>
          <Input
            id={id('base_url')}
            value={baseUrl}
            onChange={(e) => {
              setBaseUrl(e.target.value);
              forgetModels();
              clearError('base_url');
            }}
            onBlur={autoLoad}
            autoComplete="off"
            spellCheck={false}
            placeholder="http://10.0.0.5:8000/v1"
            aria-invalid={!!error('base_url')}
            aria-describedby={id('base_url-hint')}
          />
          <FieldDescription id={id('base_url-hint')}>
            The address of any server that speaks the OpenAI API. It usually ends in <InlineCode>/v1</InlineCode>. To use the Oakestra OpenAI API addon,
            enter the address of the machine that runs the Oakestra root orchestrator with port 8095, for example{' '}
            <InlineCode>http://10.0.0.1:8095/v1</InlineCode>.
          </FieldDescription>
          <FieldError>{error('base_url')}</FieldError>
        </Field>
        <Field data-invalid={!!error('api_key')}>
          <FieldLabel htmlFor={id('api_key')}>API key</FieldLabel>
          <Input
            id={id('api_key')}
            type="password"
            value={apiKey}
            onChange={(e) => {
              setApiKey(e.target.value);
              forgetModels();
              clearError('api_key');
            }}
            onBlur={autoLoad}
            autoComplete="new-password"
            placeholder="sk-ooa-..."
            aria-invalid={!!error('api_key')}
            aria-describedby={id('api_key-hint')}
          />
          <FieldDescription id={id('api_key-hint')}>
            {saved?.has_api_key ? 'A key is stored already. Leave this empty to keep it. ' : ''}For the Oakestra OpenAI API addon, create a key on its "API keys" page: it starts with <InlineCode>sk-ooa-</InlineCode>. Leave the field
            empty if your server needs no key.
          </FieldDescription>
          <FieldError>{error('api_key')}</FieldError>
        </Field>
        <Field data-invalid={!!error('default_model')}>
          <FieldLabel htmlFor={id('default_model')}>Model</FieldLabel>
          {list.length > 0 ? (
            <ModelSelect id={id('default_model')} value={model} onChange={changeModel} models={list} placeholder="Choose a model" />
          ) : (
            <Input
              id={id('default_model')}
              value={model}
              onChange={(e) => changeModel(e.target.value)}
              autoComplete="off"
              spellCheck={false}
              placeholder="Name of the model"
              aria-invalid={!!error('default_model')}
              aria-describedby={id('default_model-hint')}
            />
          )}
          <FieldDescription id={id('default_model-hint')}>
            {probe.isPending
              ? 'Asking the server for its models...'
              : probe.isSuccess && list.length === 0
                ? 'The server listed no models. Type the model name instead.'
                : list.length > 0
                  ? 'The model must support tool calling.'
                  : 'Press "Load models" to choose from the models the server has, or type the name. The model must support tool calling.'}
          </FieldDescription>
          <FieldError>{error('default_model')}</FieldError>
          <DisabledReason className="oas:w-fit" reason={validAddress ? undefined : 'Enter the address first.'}>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="oas:w-fit"
              onClick={() => void loadModels(true)}
              disabled={!validAddress}
              loading={probe.isPending}
            >
              <RefreshCwIcon aria-hidden />
              Load models
            </Button>
          </DisabledReason>
        </Field>
        {withOverrides && kits.length > 0 ? (
          <FieldSet className="oas:gap-3">
            <FieldLegend variant="label">Different model per step type (optional)</FieldLegend>
            <FieldDescription>Leave a step type on "same as above" to use the model chosen above for it.</FieldDescription>
            {kits.map((kit) => (
              <Field key={kit.id} className="oas:gap-1">
                <FieldLabel htmlFor={id(`override-${kit.id}`)}>{kit.label}</FieldLabel>
                {list.length > 0 ? (
                  <ModelSelect
                    id={id(`override-${kit.id}`)}
                    value={overrides[kit.id] ?? ''}
                    onChange={(v) => setOverrides((o) => ({ ...o, [kit.id]: v }))}
                    models={list}
                    placeholder="Same as above"
                    allowEmpty
                  />
                ) : (
                  <Input
                    id={id(`override-${kit.id}`)}
                    value={overrides[kit.id] ?? ''}
                    onChange={(e) => setOverrides((o) => ({ ...o, [kit.id]: e.target.value }))}
                    placeholder="Same as above"
                    autoComplete="off"
                  />
                )}
              </Field>
            ))}
          </FieldSet>
        ) : null}
      </FieldGroup>
      {onCancel ? (
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onCancel} disabled={busy}>
            Cancel
          </Button>
          <SubmitButton pending={busy} pendingLabel="Saving and checking...">
            {submitLabel}
          </SubmitButton>
        </DialogFooter>
      ) : (
        <SubmitButton pending={busy} pendingLabel="Saving and checking...">
          {submitLabel}
        </SubmitButton>
      )}
    </form>
  );
}
