import { Input, OptionSelect, Switch, Textarea } from '@oakestra/ui';
import { type RefObject, useImperativeHandle, useRef, useState } from 'react';

import { useConnections, useRepositories } from '../../api';

import type { CatalogInput, Json } from '../../api/types';
import { LabelMultiSelect, LabelSelect, useLabelSource } from '../../components/label-picker';
import { wordsOf } from '../../workflows/settings';
import { useDesigner } from '../context';
import { type DataGroup, SCHEMA_TYPES } from '../data';
import { ID_PATTERN } from '../model';
import { FieldRow, isScalar, ListRows, MapRows, ReadOnlyValue } from './controls';
import { IntegrationSelect, isIntegrationInput } from './integration-input';
import { SettingBound, settingOf } from './setting-bound';
import { TemplateText } from './template-text';
import { offered, templateOf, ValuePicker } from './value-picker';

const LONG = 200;
/** A default longer than this is not repeated in the description: the control shows it. */
const SHORT_DEFAULT = 60;

/** An input's name in words: label_allowlist is "Label allowlist". */
export const inputLabel = (input: Pick<CatalogInput, 'name'>): string => wordsOf(input.name);

/** What an input is for, with its default only when the default is short. */
function inputDescription(input: CatalogInput): string {
  const shown = input.default === undefined ? undefined : JSON.stringify(input.default);
  const short = shown !== undefined && shown.length <= SHORT_DEFAULT && !shown.includes('\\n');
  return [input.description, input.literal ? 'Must be written out; a value from an event or step is not accepted.' : '', short ? `Default: ${shown}.` : ''].filter(Boolean).join(' ');
}

/** The repositories a `connection:owner/name` input may name, offered as suggestions while it stays free text. */
function RepositoryOptions() {
  const repositories = useRepositories();
  const connections = useConnections();
  return (
    <datalist id="oas-repository-options">
      {(repositories.data ?? []).flatMap((r) => {
        const c = connections.data?.find((x) => x.id === r.connection_id);
        return c ? [<option key={r.id} value={`${c.name}:${r.full_name}`} />] : [];
      })}
    </datalist>
  );
}

const isTemplate = (v: unknown): v is string => typeof v === 'string' && v.includes('{{');

type Mode = 'json' | 'integration' | 'label' | 'labels' | 'text' | 'number' | 'boolean' | 'enum' | 'list' | 'map' | 'schema' | 'readonly';

/**
 * How an input is shown. A string with a template in it is always text, whatever the type says,
 * because `{{ steps.x.count }}` is a legitimate value of a number, a boolean or a list.
 */
function modeFor(input: CatalogInput, value: Json | undefined): Mode {
  if (input.type === 'data') return 'json';
  if (isTemplate(value)) return 'text';
  const type = input.type;
  if (isIntegrationInput(input) && type === 'string' && (value === undefined || typeof value === 'string')) return 'integration';
  if (type === 'schema') return value === undefined || (typeof value === 'object' && value !== null && !Array.isArray(value) && Object.values(value).every((v) => typeof v === 'string')) ? 'schema' : 'readonly';
  if (type.startsWith('list<')) {
    if (value !== undefined && !(Array.isArray(value) && value.every((v) => typeof v === 'string'))) return 'readonly';
    return input.format === 'label' && (value ?? []).every((v) => !isTemplate(v)) ? 'labels' : 'list';
  }
  if (type.startsWith('map<')) return value === undefined || (typeof value === 'object' && value !== null && !Array.isArray(value)) ? 'map' : 'readonly';
  if (type === 'boolean') return value === undefined || typeof value === 'boolean' ? 'boolean' : 'readonly';
  if (type === 'integer' || type === 'number') return value === undefined || typeof value === 'number' ? 'number' : 'readonly';
  if (value !== undefined && typeof value !== 'string') return 'readonly';
  if (input.format === 'label' && type === 'string') return 'label';
  return input.enum && (value === undefined || input.enum.includes(value)) ? 'enum' : 'text';
}

/** Puts a snippet where the caret was, or at the end. */
function insertAt(el: HTMLInputElement | HTMLTextAreaElement | null, current: string, snippet: string): string {
  const at = el?.selectionStart ?? current.length;
  const end = el?.selectionEnd ?? at;
  return current.slice(0, at) + snippet + current.slice(end);
}

const ONE_TEMPLATE = /^\{\{[^{}]*\}\}$/;

/** Whether a text is plain text: it does not start like an object, a list or a quoted string. A template's braces do not count as an object. */
const isPlainText = (text: string): boolean => !/^\s*(?:\[|"|\{(?!\{))/.test(text);

/** What a text typed into a JSON field stands for; undefined while it is unfinished JSON. */
export function readJson(text: string): { value: Json | undefined } | undefined {
  const trimmed = text.trim();
  if (trimmed === '') return { value: undefined };
  if (ONE_TEMPLATE.test(trimmed)) return { value: trimmed };
  try {
    return { value: JSON.parse(text) as Json };
  } catch {
    return isPlainText(text) ? { value: text } : undefined;
  }
}

/** The text a JSON value is shown as. Text needs no quotes unless it would read back as something else. */
export function jsonText(v: Json | undefined): string {
  if (v === undefined) return '';
  return typeof v === 'string' && readJson(v)?.value === v ? v : JSON.stringify(v, null, 2);
}

/** Whether the caret stands inside a string of the JSON written so far. */
function inJsonString(before: string): boolean {
  return (before.replace(/\\./g, '').match(/"/g)?.length ?? 0) % 2 === 1;
}

/** Inserts a template at the caret, quoted where JSON needs it. An empty field or a lone template is replaced. */
export function insertJson(text: string, snippet: string, at: number, end: number): string {
  if (text.trim() === '' || ONE_TEMPLATE.test(text.trim())) return snippet;
  const before = text.slice(0, at);
  return before + (isPlainText(text) || inJsonString(before) ? snippet : JSON.stringify(snippet)) + text.slice(end);
}

/**
 * A free JSON value (an HTTP body, or what a decision is about). Unfinished JSON is kept as a draft until it
 * parses; plain text is stored as a string. A lone template is stored as that string, which the server
 * resolves to the value's own JSON type.
 */
function JsonField({ id, value, readOnly, onChange, insertRef }: { id: string; value: Json | undefined; readOnly: boolean; onChange: (next: Json | undefined) => void; insertRef: RefObject<((snippet: string) => void) | null> }) {
  const editor = useRef<HTMLTextAreaElement>(null);
  const [text, setText] = useState(() => jsonText(value));
  const [problem, setProblem] = useState<string>();
  const shown = jsonText(value);
  const [seen, setSeen] = useState(shown);
  // An outside change (undo, the YAML view) replaces the draft; the draft's own parsed value does not.
  if (shown !== seen) {
    setSeen(shown);
    setText(shown);
    setProblem(undefined);
  }
  const write = (next: string) => {
    setText(next);
    const read = readJson(next);
    setProblem(read ? undefined : 'This is not valid JSON yet. The last valid value is kept.');
    if (!read) return;
    setSeen(jsonText(read.value));
    onChange(read.value);
  };
  // Insert into the draft, which may be ahead of the stored value.
  useImperativeHandle(insertRef, () => (snippet: string) => {
    const at = editor.current?.selectionStart ?? text.length;
    write(insertJson(text, snippet, at, editor.current?.selectionEnd ?? at));
  });
  return (
    <div className="oas:space-y-1">
      <Textarea
        id={id}
        ref={editor}
        rows={6}
        className="oas:font-mono oas:text-sm"
        value={text}
        readOnly={readOnly}
        aria-invalid={problem ? true : undefined}
        onChange={(e) => write(e.target.value)}
      />
      {problem ? <p className="oas:text-xs oas:text-destructive">{problem}</p> : null}
    </div>
  );
}

export function InputControl({
  input,
  value,
  onChange,
  readOnly,
  error,
  data,
  idPrefix,
  onRenameField,
}: {
  input: CatalogInput;
  value: Json | undefined;
  onChange: (next: Json | undefined) => void;
  readOnly: boolean;
  error?: string;
  /** What a template here may read. */
  data: readonly DataGroup[];
  idPrefix: string;
  /** Renames a field of an agent's output, together with what reads it. */
  onRenameField?: (from: string, to: string) => void;
}) {
  const { samples } = useDesigner();
  const source = useLabelSource();
  const id = `${idPrefix}-${input.name}`;
  const ref = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  const insertRef = useRef<((snippet: string) => void) | null>(null);
  const picked = modeFor(input, value);
  // Without a repository to ask (a read-only view) a label is shown as plain text, a list of them as rows.
  const mode: Mode = readOnly && picked === 'label' ? 'text' : readOnly && picked === 'labels' ? 'list' : picked;
  const words = inputLabel(input);
  const label = input.required ? words : `${words} (optional)`;
  const description = inputDescription(input);
  const setting = settingOf(value);
  if (setting !== undefined) return <SettingBound id={id} label={label} name={setting} input={input} error={error} readOnly={readOnly} onChange={onChange} />;
  const text = typeof value === 'string' ? value : '';
  const inText = mode === 'text' && text.trim() !== '';
  const placement = inText ? 'text' : 'whole';
  // An input that must be written out can only take a setting; without one that fits, a picker would offer nothing.
  const pickable = !readOnly && (!(input.literal || input.verbatim) || offered(data, input, placement).fitting);
  const picker = !pickable ? undefined : (
    <ValuePicker
      data={data}
      samples={samples}
      target={input}
      placement={placement}
      label={words}
      onPick={(path) => {
        const snippet = templateOf(path);
        if (mode === 'json') insertRef.current?.(snippet);
        else if (inText) onChange(insertAt(ref.current, text, snippet));
        else onChange(snippet);
      }}
    />
  );
  const row = (control: React.ReactNode) => (
    <FieldRow label={label} htmlFor={id} description={description} error={error} action={picker}>
      {control}
    </FieldRow>
  );

  if (mode === 'json') return row(<JsonField id={id} value={value} readOnly={readOnly} onChange={onChange} insertRef={insertRef} />);
  if (mode === 'integration') return row(<IntegrationSelect id={id} input={input} value={typeof value === 'string' ? value : ''} readOnly={readOnly} onChange={onChange} />);
  if (mode === 'readonly') return <ReadOnlyValue label={words} value={value} error={error} />;
  if (mode === 'boolean') {
    return row(<Switch id={id} aria-label={words} checked={value === undefined ? input.default === true : value === true} disabled={readOnly} onCheckedChange={(on) => onChange(on)} />);
  }
  if (mode === 'enum') {
    return row(
      <OptionSelect
        id={id}
        aria-label={words}
        disabled={readOnly}
        value={(value as string | undefined) ?? ''}
        options={(input.enum ?? []).map((v) => ({ value: v, label: v }))}
        emptyOption={input.required ? undefined : { label: input.default !== undefined ? `Default (${JSON.stringify(input.default)})` : 'Not set' }}
        onValueChange={(v) => onChange(v === '' ? undefined : v)}
      />,
    );
  }
  if (mode === 'number') {
    return row(
      <Input
        id={id}
        ref={ref}
        type="number"
        inputMode="decimal"
        min={input.min}
        max={input.max}
        step={input.type === 'integer' ? 1 : 'any'}
        readOnly={readOnly}
        value={typeof value === 'number' ? String(value) : ''}
        onChange={(e) => {
          const n = e.target.value === '' ? undefined : Number(e.target.value);
          if (n === undefined || !Number.isNaN(n)) onChange(n);
        }}
      />,
    );
  }
  if (mode === 'label') return row(<LabelSelect id={id} value={typeof value === 'string' ? value : ''} onChange={(name) => onChange(name === '' ? undefined : name)} source={source} />);
  if (mode === 'labels') {
    return row(
      <div role="group" aria-label={words}>
        <LabelMultiSelect value={(value as string[] | undefined) ?? []} onChange={(names) => onChange(names.length === 0 ? undefined : names)} source={source} max={input.max_items} />
      </div>,
    );
  }
  if (mode === 'list') return row(<ListRows label={words} value={(value as string[] | undefined) ?? []} readOnly={readOnly} max={input.max_items} onChange={(next) => onChange(next.length === 0 ? undefined : next)} />);
  if (mode === 'schema') {
    return row(<MapRows label={words} value={(value as Record<string, Json> | undefined) ?? {}} readOnly={readOnly} types={SCHEMA_TYPES} max={20} nameRule={(n) => (ID_PATTERN.test(n) ? undefined : 'Use lowercase letters, digits and underscores, starting with a letter.')} onRename={onRenameField} onChange={(next) => onChange(Object.keys(next).length === 0 ? undefined : next)} />);
  }
  if (mode === 'map') return row(<MapRows label={words} value={(value as Record<string, Json> | undefined) ?? {}} readOnly={readOnly} max={input.max_items} onChange={(next) => onChange(Object.keys(next).length === 0 ? undefined : next)} />);

  const change = (next: string) => onChange(next === '' ? undefined : next);
  const long = input.verbatim || input.fenced || (input.max_length ?? 0) > LONG || text.includes('\n');
  const datalist = input.type === 'repository' ? 'oas-repository-options' : undefined;
  if (!isScalar(value) && value !== undefined) return <ReadOnlyValue label={words} value={value} error={error} />;
  return row(
    <>
      <TemplateText
        id={id}
        editorRef={ref}
        multiline={long}
        value={text}
        readOnly={readOnly}
        maxLength={input.max_length}
        list={datalist}
        className={long ? 'oas:text-sm' : undefined}
        data={data}
        target={input}
        onChange={change}
      />
      {datalist ? <RepositoryOptions /> : null}
    </>,
  );
}
