import { Button, Input, OptionSelect, Switch, Textarea } from '@oakestra/ui';
import { PlusIcon, Trash2Icon } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import type { Json, WorkflowDefinition } from '../../api/types';
import { EDITABLE_TYPES, inferType, readSettings, type Setting } from '../../workflows/settings';
import { FieldRow, ListRows, MapRows, ReadOnlyValue } from './controls';
import { takeRequestedSetting } from './setting-request';

const NAME = /^[a-z][a-z0-9_]*$/;
const NUMBER_TYPES = ['number', 'integer'];
const TEXT_TYPES = ['text', 'longtext', 'label', 'labels', 'list', 'logins', 'map'];
const LIST_TYPES = ['labels', 'list', 'logins', 'map'];

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

/** What a new value of a type starts as. */
export function defaultOf(type: string): Json {
  if (type === 'boolean') return false;
  if (NUMBER_TYPES.includes(type)) return 0;
  if (LIST_TYPES.includes(type)) return type === 'map' ? {} : [];
  return '';
}

type Block = Record<string, unknown>;

/** The raw entry in long form, whatever it was written as, so a field can be added without losing the rest. */
function longOf(raw: unknown, type: string): Block {
  return isRecord(raw) && 'value' in raw ? { ...raw } : { value: raw, type };
}

/** A setting with nothing but a value of the type its value implies is written as its value alone, as an author would. */
function tidy(entry: Block): unknown {
  const keys = Object.keys(entry).filter((k) => k !== 'value' && !(k === 'type' && entry.type === inferType(entry.value)));
  return keys.length === 0 ? entry.value : entry;
}

export function put(entry: Block, key: string, value: unknown): Block {
  if (value === undefined || value === '') return Object.fromEntries(Object.entries(entry).filter(([k]) => k !== key));
  return key in entry ? Object.fromEntries(Object.entries(entry).map(([k, v]) => [k, k === key ? value : v])) : { ...entry, [key]: value };
}

export function ValueControl({ setting, id, readOnly, onChange }: { setting: Setting; id: string; readOnly: boolean; onChange: (v: Json) => void }) {
  const v = setting.value as Json;
  switch (setting.type) {
    case 'boolean':
      return <Switch id={id} aria-label="Default value" checked={v === true} disabled={readOnly} onCheckedChange={onChange} />;
    case 'number':
    case 'integer':
      return <Input id={id} type="number" value={typeof v === 'number' ? v : 0} readOnly={readOnly} onChange={(e) => onChange(e.target.value === '' ? 0 : Number(e.target.value))} />;
    case 'longtext':
      return <Textarea id={id} rows={3} value={typeof v === 'string' ? v : ''} readOnly={readOnly} onChange={(e) => onChange(e.target.value)} />;
    case 'choice':
      return setting.options.length > 0 ? (
        <OptionSelect id={id} disabled={readOnly} value={typeof v === 'string' ? v : ''} emptyOption={{ label: 'None' }} options={setting.options.map((o) => ({ value: o.value, label: o.label }))} onValueChange={onChange} />
      ) : (
        <Input id={id} value={typeof v === 'string' ? v : ''} readOnly={readOnly} onChange={(e) => onChange(e.target.value)} />
      );
    case 'labels':
    case 'list':
    case 'logins':
      return <ListRows label="Default value" value={Array.isArray(v) ? (v as string[]) : []} readOnly={readOnly} onChange={onChange} />;
    case 'map':
      return <MapRows label="Default value" value={isRecord(v) ? (v) : {}} readOnly={readOnly} onChange={onChange} />;
    default:
      return <Input id={id} value={typeof v === 'string' ? v : ''} readOnly={readOnly} onChange={(e) => onChange(e.target.value)} />;
  }
}

export function numberField(label: string, id: string, value: unknown, readOnly: boolean, onChange: (n: number | undefined) => void, description?: string) {
  return (
    <FieldRow label={label} htmlFor={id} description={description}>
      <Input id={id} type="number" value={typeof value === 'number' ? value : ''} readOnly={readOnly} onChange={(e) => onChange(e.target.value === '' ? undefined : Number(e.target.value))} />
    </FieldRow>
  );
}

function SettingEditor({ setting, raw, block, readOnly, onBlock }: { setting: Setting; raw: unknown; block: Block; readOnly: boolean; onBlock: (next: Block) => void }) {
  const [text, setText] = useState(setting.name);
  const [error, setError] = useState<string>();
  const { name } = setting;
  const id = `setting-${name}`;
  const entry = longOf(raw, setting.type);
  const patch = (key: string, value: unknown) => onBlock({ ...block, [name]: tidy(put(entry, key, value)) });
  const commit = () => {
    if (text === name) return setError(undefined);
    if (!NAME.test(text)) return setError('Use lowercase letters, digits and underscores, starting with a letter.');
    if (text in block) return setError('Another setting has this name.');
    setError(undefined);
    onBlock(Object.fromEntries(Object.entries(block).map(([k, v]) => [k === name ? text : k, v])));
  };
  const meta = isRecord(raw) ? raw : {};
  const options = Array.isArray(meta.options) ? (meta.options as { value: string; label?: string }[]) : [];

  if (!setting.editable) {
    return (
      <div className="oas:flex oas:flex-col oas:gap-2">
        <ReadOnlyValue label={`Setting ${name}`} value={raw} />
        {readOnly ? null : (
          <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => onBlock(Object.fromEntries(Object.entries(block).filter(([k]) => k !== name)))}>
            <Trash2Icon aria-hidden /> Remove setting {name}
          </Button>
        )}
      </div>
    );
  }
  return (
    <div className="oas:flex oas:flex-col oas:gap-3">
      <FieldRow label="Setting name" htmlFor={`${id}-name`} description={`Read as {{ settings.${name} }}. Renaming does not rewrite those references.`} error={error}>
        <Input
          id={`${id}-name`}
          value={text}
          readOnly={readOnly}
          aria-invalid={error ? true : undefined}
          onChange={(e) => setText(e.target.value)}
          onBlur={commit}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              commit();
            } else if (e.key === 'Escape') {
              e.stopPropagation();
              setText(name);
              setError(undefined);
            }
          }}
        />
      </FieldRow>
      <FieldRow label="Setting type" htmlFor={`${id}-type`}>
        <OptionSelect
          id={`${id}-type`}
          disabled={readOnly}
          value={setting.type}
          options={EDITABLE_TYPES.map((t) => ({ value: t, label: t }))}
          onValueChange={(t) => {
            if (t === setting.type) return;
            // Bounds and options belong to the old type, so they go with it; the label and help stay.
            const kept = Object.fromEntries(Object.entries(entry).filter(([k]) => ['label', 'help', 'group'].includes(k)));
            onBlock({ ...block, [name]: tidy({ value: defaultOf(t), type: t, ...kept }) });
          }}
        />
      </FieldRow>
      <FieldRow label="Default value" htmlFor={`${id}-value`}>
        <ValueControl setting={setting} id={`${id}-value`} readOnly={readOnly} onChange={(v) => patch('value', v)} />
      </FieldRow>
      <FieldRow label="Setting label" htmlFor={`${id}-label`} description="What the Settings tab calls it.">
        <Input id={`${id}-label`} value={typeof meta.label === 'string' ? meta.label : ''} readOnly={readOnly} onChange={(e) => patch('label', e.target.value)} />
      </FieldRow>
      <FieldRow label="Setting description" htmlFor={`${id}-help`}>
        <Textarea id={`${id}-help`} rows={2} value={typeof meta.help === 'string' ? meta.help : ''} readOnly={readOnly} onChange={(e) => patch('help', e.target.value)} />
      </FieldRow>
      <FieldRow label="Setting group" htmlFor={`${id}-group`} description="Settings with the same group share a heading.">
        <Input id={`${id}-group`} value={typeof meta.group === 'string' ? meta.group : ''} readOnly={readOnly} onChange={(e) => patch('group', e.target.value)} />
      </FieldRow>
      {NUMBER_TYPES.includes(setting.type) ? (
        <div className="oas:grid oas:grid-cols-2 oas:gap-2">
          {numberField('Smallest', `${id}-min`, meta.min, readOnly, (n) => patch('min', n))}
          {numberField('Largest', `${id}-max`, meta.max, readOnly, (n) => patch('max', n))}
        </div>
      ) : null}
      {TEXT_TYPES.includes(setting.type) ? numberField('Longest text', `${id}-max-length`, meta.max_length, readOnly, (n) => patch('max_length', n), 'Bounds the text, or each entry of a list.') : null}
      {LIST_TYPES.includes(setting.type) ? numberField('Most entries', `${id}-max-items`, meta.max_items, readOnly, (n) => patch('max_items', n)) : null}
      {setting.type === 'choice' ? (
        <FieldRow label="Choices" description="The values a person may pick.">
          <div role="group" aria-label="Choices" className="oas:flex oas:flex-col oas:gap-1.5">
            {options.map((o, i) => (
              <div key={i} className="oas:flex oas:gap-1.5">
                <Input aria-label={`Choice value ${i + 1}`} value={o.value ?? ''} readOnly={readOnly} onChange={(e) => patch('options', options.map((x, j) => (j === i ? { ...x, value: e.target.value } : x)))} />
                <Input aria-label={`Choice label ${i + 1}`} value={o.label ?? ''} readOnly={readOnly} onChange={(e) => patch('options', options.map((x, j) => (j === i ? put(x, 'label', e.target.value) : x)))} />
                {readOnly ? null : (
                  <Button type="button" variant="ghost" size="icon" aria-label={`Remove choice ${i + 1}`} onClick={() => patch('options', options.filter((_x, j) => j !== i).length === 0 ? undefined : options.filter((_x, j) => j !== i))}>
                    <Trash2Icon aria-hidden />
                  </Button>
                )}
              </div>
            ))}
            {readOnly ? null : (
              <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => patch('options', [...options, { value: `choice_${options.length + 1}` }])}>
                <PlusIcon aria-hidden /> Add a choice
              </Button>
            )}
          </div>
        </FieldRow>
      ) : null}
      {readOnly ? null : (
        <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => onBlock(Object.fromEntries(Object.entries(block).filter(([k]) => k !== name)))}>
          <Trash2Icon aria-hidden /> Remove setting {name}
        </Button>
      )}
    </div>
  );
}

/** The declarations of the workflow's settings: name, type, default and what the Settings tab shows. */
export function SettingsEditor({ def, readOnly, onChange }: { def: WorkflowDefinition; readOnly: boolean; onChange: (block: Block | undefined) => void }) {
  const settings = readSettings(def);
  const raw = isRecord(def.settings) ? (def.settings as Block) : {};
  const set = (next: Block) => onChange(Object.keys(next).length === 0 ? undefined : next);
  const [wanted] = useState(takeRequestedSetting);
  const wantedRef = useRef<HTMLElement>(null);
  useEffect(() => {
    wantedRef.current?.scrollIntoView?.({ block: 'nearest' });
    wantedRef.current?.focus();
  }, []);
  return (
    <div className="oas:flex oas:flex-col oas:gap-2" role="group" aria-label="Settings">
      <span className="oas:text-sm oas:font-medium">Settings</span>
      <p className="oas:text-xs oas:text-muted-foreground">Fixed values the steps read as {'{{ settings.<name> }}'}. People change their values in the Settings tab.</p>
      {settings.map((s) => (
        <details key={s.name} open={s.name === wanted ? true : undefined} className="oas:rounded-md oas:border oas:p-2">
          <summary ref={s.name === wanted ? wantedRef : undefined} className="oas:cursor-pointer oas:text-sm">
            {s.name}
          </summary>
          <div className="oas:mt-3">
            <SettingEditor setting={s} raw={raw[s.name]} block={raw} readOnly={readOnly} onBlock={set} />
          </div>
        </details>
      ))}
      {readOnly ? null : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="oas:self-start"
          onClick={() => {
            let n = settings.length + 1;
            while (`setting_${n}` in raw) n++;
            set({ ...raw, [`setting_${n}`]: false });
          }}
        >
          <PlusIcon aria-hidden /> Add a setting
        </Button>
      )}
    </div>
  );
}
