import { Button, Input, OptionSelect, Switch, Textarea } from '@oakestra/ui';
import { PlusIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';

import type { Json, WorkflowDefinition } from '../../api/types';
import { EDITABLE_TYPES, inferType, readSettings, type Setting, TYPE_WORDS } from '../../workflows/settings';
import { renameSetting, settingHome } from '../../workflows/setting-uses';
import { titleOf } from '../catalog';
import { useDesigner } from '../context';
import { stepAt, withKey } from '../model';
import { FieldRow, ListRows, MapRows, ReadOnlyValue } from './controls';
import { SettingField } from './setting-field';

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

// An empty text clears a key just like undefined: a setting's label or group is either written or absent.
export const put = (entry: Block, key: string, value: unknown): Block => withKey(entry, key, value === '' ? undefined : value);

/**
 * A number value that may be emptied while typing: the field keeps its text and only a number is passed on,
 * so clearing it to type another does not write 0. A change from outside (undo, YAML) replaces the text.
 */
function NumberValue({ id, value, min, max, readOnly, onChange }: { id: string; value: number | undefined; min?: number; max?: number; readOnly: boolean; onChange: (v: number) => void }) {
  const [text, setText] = useState(value === undefined ? '' : String(value));
  const [seen, setSeen] = useState(value);
  if (value !== seen) {
    setSeen(value);
    setText(value === undefined ? '' : String(value));
  }
  return (
    <Input
      id={id}
      type="number"
      min={min}
      max={max}
      value={text}
      readOnly={readOnly}
      onChange={(e) => {
        setText(e.target.value);
        const n = Number(e.target.value);
        if (e.target.value !== '' && Number.isFinite(n)) onChange(n);
      }}
    />
  );
}

export function ValueControl({ setting, id, readOnly, onChange, label = 'Default value' }: { setting: Setting; id: string; label?: string; readOnly: boolean; onChange: (v: Json) => void }) {
  const v = setting.value as Json;
  switch (setting.type) {
    case 'boolean':
      return <Switch id={id} aria-label={label} checked={v === true} disabled={readOnly} onCheckedChange={onChange} />;
    case 'number':
    case 'integer':
      return <NumberValue id={id} min={setting.min} max={setting.max} value={typeof v === 'number' ? v : undefined} readOnly={readOnly} onChange={onChange} />;
    case 'longtext':
      return <Textarea id={id} rows={3} value={typeof v === 'string' ? v : ''} readOnly={readOnly} onChange={(e) => onChange(e.target.value)} />;
    case 'choice':
      return setting.options.length > 0 ? (
        <OptionSelect id={id} disabled={readOnly} value={typeof v === 'string' ? v : ''} emptyOption={{ label: 'Not set' }} options={setting.options.map((o) => ({ value: o.value, label: o.label }))} onValueChange={onChange} />
      ) : (
        <Input id={id} value={typeof v === 'string' ? v : ''} readOnly={readOnly} onChange={(e) => onChange(e.target.value)} />
      );
    case 'labels':
    case 'list':
    case 'logins':
      return <ListRows label={label} value={Array.isArray(v) ? (v as string[]) : []} readOnly={readOnly} onChange={onChange} />;
    case 'map':
      return <MapRows label={label} value={isRecord(v) ? (v) : {}} readOnly={readOnly} onChange={onChange} />;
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

function SettingEditor({ setting, raw, block, readOnly, onBlock, onRename }: { setting: Setting; raw: unknown; block: Block; readOnly: boolean; onBlock: (next: Block) => void; onRename: (from: string, to: string) => void }) {
  const { name } = setting;
  const [text, setText] = useState(name);
  const [error, setError] = useState<string>();
  // Undo or the YAML can rename the setting under the field; then the field shows the new name.
  const [seen, setSeen] = useState(name);
  if (name !== seen) {
    setSeen(name);
    setText(name);
    setError(undefined);
  }
  const id = `setting-${name}`;
  const entry = longOf(raw, setting.type);
  const patch = (key: string, value: unknown) => onBlock({ ...block, [name]: tidy(put(entry, key, value)) });
  const commit = () => {
    if (text === name) return setError(undefined);
    if (!NAME.test(text)) return setError('Use lowercase letters, digits and underscores, starting with a letter.');
    if (text in block) return setError('Another setting has this name.');
    setError(undefined);
    onRename(name, text);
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
      <FieldRow label="Setting name" htmlFor={`${id}-name`} description={`Read as {{ settings.${name} }}. Renaming it rewrites those references too.`} error={error}>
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
          options={EDITABLE_TYPES.map((t) => ({ value: t, label: TYPE_WORDS[t] ?? t }))}
          onValueChange={(t) => {
            if (t === setting.type) return;
            // Bounds and options belong to the old type, so they go with it; the label and help stay.
            const kept = Object.fromEntries(Object.entries(entry).filter(([k]) => ['label', 'help', 'group'].includes(k)));
            onBlock({ ...block, [name]: tidy({ value: defaultOf(t), type: t, ...kept }) });
          }}
        />
      </FieldRow>
      <FieldRow label="Setting label" htmlFor={`${id}-label`} description="The name people see.">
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

function Declaration({ setting, raw, readOnly, onBlock, onRename }: { setting: Setting; raw: Block; readOnly: boolean; onBlock: (next: Block) => void; onRename: (from: string, to: string) => void }) {
  return (
    <details className="oas:text-sm">
      <summary className="oas:cursor-pointer oas:text-xs oas:text-muted-foreground">Name, type and limits</summary>
      <div className="oas:mt-2 oas:border-l-2 oas:pl-3">
        <SettingEditor setting={setting} raw={raw[setting.name]} block={raw} readOnly={readOnly} onBlock={onBlock} onRename={onRename} />
      </div>
    </details>
  );
}

/**
 * The workflow's settings, values that several steps share or that the author must fill in. A
 * setting used by a single step is edited in that step, so here it is only a link to it.
 */
export function SettingsEditor({ def, readOnly, onChange }: { def: WorkflowDefinition; readOnly: boolean; onChange: (block: Block | undefined) => void }) {
  const { catalog, actions } = useDesigner();
  const settings = readSettings(def);
  const raw = isRecord(def.settings) ? (def.settings as Block) : {};
  const set = (next: Block) => onChange(Object.keys(next).length === 0 ? undefined : next);
  const rename = (from: string, to: string) => actions.change(renameSetting(def, from, to));
  const placed = settings.map((setting) => ({ setting, home: settingHome(def, setting.name) }));
  const shared = placed.filter((p) => p.home === undefined);
  const inSteps = placed.filter((p): p is { setting: Setting; home: string } => p.home !== undefined);
  return (
    <div className="oas:flex oas:flex-col oas:gap-3" role="group" aria-label="Settings">
      <div>
        <p className="oas:text-sm oas:font-medium">Settings</p>
        <p className="oas:text-xs oas:text-muted-foreground">Values that several steps use.</p>
      </div>
      {shared.map(({ setting }) => (
        <div key={setting.name} className="oas:flex oas:flex-col oas:gap-2 oas:border-b oas:pb-3">
          <SettingField setting={setting} id={`setting-${setting.name}-value`} />
          <Declaration setting={setting} raw={raw} readOnly={readOnly} onBlock={set} onRename={rename} />
        </div>
      ))}
      {inSteps.length > 0 ? (
        <details className="oas:text-sm">
          <summary className="oas:cursor-pointer">Set in a step ({inSteps.length})</summary>
          <ul className="oas:mt-2 oas:flex oas:flex-col oas:gap-2">
            {inSteps.map(({ setting, home }) => (
              <li key={setting.name} className="oas:flex oas:flex-col oas:gap-1 oas:border-b oas:pb-2">
                <button type="button" className="oas:text-left oas:underline-offset-2 oas:hover:underline" onClick={() => actions.select(home)}>
                  {setting.label} <span className="oas:text-muted-foreground">in {titleOf(catalog, stepAt(def, home)!).title}</span>
                </button>
                <Declaration setting={setting} raw={raw} readOnly={readOnly} onBlock={set} onRename={rename} />
              </li>
            ))}
          </ul>
        </details>
      ) : null}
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
