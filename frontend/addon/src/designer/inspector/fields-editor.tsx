import { Button, Input, OptionSelect, Switch, Textarea } from '@oakestra/ui';
import { PlusIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';

import type { Json } from '../../api/types';
import { type Setting, TYPE_WORDS } from '../../workflows/settings';
import { FieldRow, ListRows } from './controls';
import { defaultOf, numberField, put, ValueControl } from './settings-editor';

const NAME = /^[a-z][a-z0-9_]*$/;
const FIELD_TYPES = ['text', 'longtext', 'choice', 'boolean', 'number', 'integer'] as const;
const NUMBER_TYPES: readonly string[] = ['number', 'integer'];
const TEXT_TYPES: readonly string[] = ['text', 'longtext'];
const MAX_FIELDS = 20;

type Decl = Record<string, unknown>;
type Block = Record<string, unknown>;

const isRecord = (v: unknown): v is Decl => typeof v === 'object' && v !== null && !Array.isArray(v);

/** A form field as the settings controls read a setting, so one control draws the default of both. */
function asSetting(name: string, d: Decl): Setting {
  const type = typeof d.type === 'string' ? d.type : 'text';
  const options = Array.isArray(d.enum) ? (d.enum as unknown[]).filter((v): v is string => typeof v === 'string').map((v) => ({ value: v, label: v })) : [];
  return { name, type, editable: true, short: false, value: d.default ?? defaultOf(type), label: name, help: '', group: '', options };
}

function FieldEditor({ name, decl, all, readOnly, onAll }: { name: string; decl: Decl; all: Block; readOnly: boolean; onAll: (next: Block) => void }) {
  const [text, setText] = useState(name);
  const [error, setError] = useState<string>();
  // Undo or the YAML can rename the field under the input; then it shows the new name.
  const [seen, setSeen] = useState(name);
  if (name !== seen) {
    setSeen(name);
    setText(name);
    setError(undefined);
  }
  const id = `field-${name}`;
  const type = typeof decl.type === 'string' ? decl.type : 'text';
  const patch = (key: string, value: unknown) => onAll({ ...all, [name]: put(decl, key, value) });
  const commit = () => {
    if (text === name) return setError(undefined);
    if (!NAME.test(text)) return setError('Use lowercase letters, digits and underscores, starting with a letter.');
    if (text in all) return setError('Another field has this name.');
    setError(undefined);
    onAll(Object.fromEntries(Object.entries(all).map(([k, v]) => [k === name ? text : k, v])));
  };
  const setting = asSetting(name, decl);
  const remove = () => onAll(Object.fromEntries(Object.entries(all).filter(([k]) => k !== name)));
  return (
    <div className="oas:flex oas:flex-col oas:gap-3">
      <FieldRow label="Field name" htmlFor={`${id}-name`} description={`Read as {{ event.inputs.${name} }}.`} error={error}>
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
      <FieldRow label="Field type" htmlFor={`${id}-type`}>
        <OptionSelect
          id={`${id}-type`}
          disabled={readOnly}
          value={type}
          options={FIELD_TYPES.map((t) => ({ value: t, label: TYPE_WORDS[t] ?? t }))}
          onValueChange={(t) => {
            if (t === type) return;
            // Bounds, choices and the default belong to the old type; the words stay.
            const kept = Object.fromEntries(Object.entries(decl).filter(([k]) => ['label', 'description', 'required'].includes(k)));
            onAll({ ...all, [name]: { type: t, ...kept, ...(t === 'choice' ? { enum: ['option_1'] } : {}) } });
          }}
        />
      </FieldRow>
      <FieldRow label="Field label" htmlFor={`${id}-label`}>
        <Input id={`${id}-label`} value={typeof decl.label === 'string' ? decl.label : ''} readOnly={readOnly} onChange={(e) => patch('label', e.target.value)} />
      </FieldRow>
      <FieldRow label="Field description" htmlFor={`${id}-description`}>
        <Textarea id={`${id}-description`} rows={2} value={typeof decl.description === 'string' ? decl.description : ''} readOnly={readOnly} onChange={(e) => patch('description', e.target.value)} />
      </FieldRow>
      <div className="oas:flex oas:items-center oas:gap-2">
        <Switch id={`${id}-required`} checked={decl.required === true} disabled={readOnly} onCheckedChange={(on) => patch('required', on ? true : undefined)} />
        <label htmlFor={`${id}-required`} className="oas:text-sm">
          Required
        </label>
      </div>
      {type === 'choice' ? (
        <FieldRow label="Choices" description="The values a person may pick.">
          <ListRows label="Choice" value={Array.isArray(decl.enum) ? (decl.enum as string[]) : []} readOnly={readOnly} onChange={(next) => patch('enum', next)} />
        </FieldRow>
      ) : null}
      {decl.default !== undefined || !readOnly ? (
        <FieldRow label="Field default" htmlFor={`${id}-default`} description="Used when the field is left empty.">
          <div className="oas:flex oas:items-start oas:gap-2">
            <div className="oas:min-w-0 oas:flex-1">
              <ValueControl setting={setting} id={`${id}-default`} readOnly={readOnly} onChange={(v: Json) => patch('default', v)} />
            </div>
            {decl.default !== undefined && !readOnly ? (
              <Button type="button" variant="ghost" size="sm" onClick={() => patch('default', undefined)}>
                No default
              </Button>
            ) : null}
          </div>
        </FieldRow>
      ) : null}
      {NUMBER_TYPES.includes(type) ? (
        <div className="oas:grid oas:grid-cols-2 oas:gap-2">
          {numberField('Smallest', `${id}-min`, decl.min, readOnly, (n) => patch('min', n))}
          {numberField('Largest', `${id}-max`, decl.max, readOnly, (n) => patch('max', n))}
        </div>
      ) : null}
      {TEXT_TYPES.includes(type) ? numberField('Longest text', `${id}-max-length`, decl.max_length, readOnly, (n) => patch('max_length', n)) : null}
      {readOnly ? null : (
        <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={remove}>
          <Trash2Icon aria-hidden /> Remove field {name}
        </Button>
      )}
    </div>
  );
}

/** The form a manual trigger asks for: its fields, in the order they were written. */
export function FieldsEditor({ value, readOnly, onChange }: { value: unknown; readOnly: boolean; onChange: (next: Record<string, Json> | undefined) => void }) {
  const raw: Block = isRecord(value) ? value : {};
  const entries = Object.entries(raw);
  const set = (next: Block) => onChange(Object.keys(next).length === 0 ? undefined : (next as Record<string, Json>));
  return (
    <div role="group" aria-label="Form fields" className="oas:flex oas:flex-col oas:gap-2">
      <span className="oas:text-sm oas:font-medium">Form fields</span>
      <p className="oas:text-xs oas:text-muted-foreground">What a person fills in when starting a run by hand. The steps read the values as event.inputs.&lt;name&gt;.</p>
      {entries.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">No fields yet, so the run starts right away.</p> : null}
      {entries.map(([name, decl]) =>
        isRecord(decl) ? (
          <details key={name} className="oas:rounded-md oas:border oas:p-2">
            <summary className="oas:cursor-pointer oas:text-sm">{name}</summary>
            <div className="oas:mt-3">
              <FieldEditor name={name} decl={decl} all={raw} readOnly={readOnly} onAll={set} />
            </div>
          </details>
        ) : (
          <div key={name} className="oas:text-sm">
            <span className="oas:font-mono">{name}</span> is declared in a shape this form cannot show, and is kept as it is. Change it in the YAML view.
          </div>
        ),
      )}
      {readOnly || entries.length >= MAX_FIELDS ? null : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="oas:self-start"
          onClick={() => {
            let n = entries.length + 1;
            while (`field_${n}` in raw) n++;
            set({ ...raw, [`field_${n}`]: { type: 'text' } });
          }}
        >
          <PlusIcon aria-hidden /> Add a field
        </Button>
      )}
    </div>
  );
}
