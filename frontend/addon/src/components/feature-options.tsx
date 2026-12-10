import {
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Switch,
  Textarea,
} from '@oakestra/ui';
import { PlusIcon, RotateCcwIcon, Trash2Icon } from 'lucide-react';
import { useRef, useState } from 'react';

import type { Feature, FeatureOptions, Mode } from '../api';

type Values = FeatureOptions;
type Change = (key: string, value: unknown) => void;

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** Every key at its default, then the stored ones on top: what the backend actually uses. */
export const effectiveOptions = (defaults: FeatureOptions | undefined, stored: FeatureOptions | undefined): Values => ({
  ...defaults,
  ...stored,
});

/**
 * What to send for a feature the person edited: nothing when the options still equal what is
 * stored, `null` when they are back at the defaults, else only the keys that differ from the
 * defaults. Leaving defaults out lets them follow the backend if it ever changes them.
 */
export function optionsPatch(
  defaults: FeatureOptions | undefined,
  stored: FeatureOptions | undefined,
  draft: Values | undefined,
): FeatureOptions | null | undefined {
  if (!draft) return undefined;
  const base = effectiveOptions(defaults, undefined);
  if (same(sortKeys(draft), sortKeys(effectiveOptions(defaults, stored)))) return undefined;
  const diff = Object.fromEntries(Object.entries(draft).filter(([k, v]) => !same(v, base[k])));
  return Object.keys(diff).length === 0 ? null : diff;
}

function sortKeys(o: Values): Values {
  return Object.fromEntries(Object.entries(o).sort(([a], [b]) => a.localeCompare(b)));
}

interface FieldSpec {
  key: string;
  label: string;
  help: string;
  /** Only has an effect while the feature is in Apply mode. */
  applyOnly?: boolean;
  /** `depth` has its own toggle above the collapsed options, so it is not rendered here. */
  kind: 'boolean' | 'number' | 'list' | 'map' | 'text' | 'textarea' | 'select' | 'depth';
  step?: number;
  min?: number;
  max?: number;
  /** textarea: rows shown, the backend's length limit, and a hint of what empty means. */
  rows?: number;
  maxLength?: number;
  /** map: the most rows the backend takes. */
  maxEntries?: number;
  placeholder?: string;
  /** select only. */
  options?: { value: string; label: string }[];
}

const SPECS: Record<string, FieldSpec[]> = {
  pr_review: [
    { key: 'review_drafts', kind: 'boolean', label: 'Review draft pull requests', help: 'Also review pull requests that are still marked as draft.' },
    {
      key: 'request_changes',
      kind: 'boolean',
      applyOnly: true,
      label: 'Allow "Request changes"',
      help: 'Lets the assistant mark a review as "Request changes" when it finds problems. Switched off, it only comments.',
    },
    {
      key: 'inline_min_severity',
      kind: 'select',
      label: 'Inline comments from severity',
      help: 'Findings below this severity are listed in a collapsed section of the review summary instead of on the line.',
      options: [
        { value: 'critical', label: 'Critical' },
        { value: 'major', label: 'Major' },
        { value: 'minor', label: 'Minor' },
        { value: 'nit', label: 'Nit' },
      ],
    },
    {
      key: 'max_inline_comments',
      kind: 'number',
      min: 0,
      max: 25,
      step: 1,
      label: 'Maximum inline comments',
      help: 'Further findings, least severe first, move to the collapsed section.',
    },
    {
      key: 'instructions',
      kind: 'textarea',
      rows: 4,
      maxLength: 4000,
      label: 'Review instructions',
      help: 'Free text given to the model for every review of this repository, for example what to focus on or skip, tone, or the language to write in. At most 4000 characters.',
    },
    {
      key: 'comment_template',
      kind: 'textarea',
      rows: 5,
      maxLength: 2000,
      placeholder: '**{{severity}}: {{title}}**\n\n{{body}}\n\n{{suggestion}}',
      label: 'Finding template',
      help: 'Layout of each finding, as an inline comment and in the review summary. Placeholders: {{severity}}, {{title}}, {{body}}, {{suggestion}}, {{path}}, {{lines}}. {{suggestion}} must be on a line of its own. Empty uses the built-in layout. At most 2000 characters.',
    },
    {
      key: 'summary_template',
      kind: 'textarea',
      rows: 5,
      maxLength: 4000,
      placeholder: '**OakAssistant review** of {{sha}} · {{stats}}\n\n{{summary}}\n\n{{verdict_note}}\n\n{{findings}}',
      label: 'Review summary template',
      help: 'Layout of the review summary. Placeholders: {{sha}}, {{summary}}, {{verdict_note}}, {{stats}}, {{findings}}. {{findings}} must be on a line of its own. Empty uses the built-in layout. At most 4000 characters.',
    },
  ],
  issue_triage: [
    { key: 'depth', kind: 'depth', label: 'Depth', help: '' },
    {
      key: 'label_allowlist',
      kind: 'list',
      label: 'Only these labels',
      help: 'Labels the assistant may choose, separated by commas. Leave empty to allow every label of the repository. Use this or the list below, not both.',
    },
    {
      key: 'label_denylist',
      kind: 'list',
      label: 'Never these labels',
      help: 'Labels the assistant must never choose, separated by commas. Leave empty to forbid none.',
    },
    {
      key: 'label_instructions',
      kind: 'map',
      maxEntries: 100,
      maxLength: 500,
      label: 'Label instructions',
      help: 'Say when a label applies, for labels whose description is missing or vague. The assistant reads it next to the description. Up to 100 labels, 500 characters each.',
    },
    { key: 'max_labels', kind: 'number', min: 0, max: 10, step: 1, label: 'Most labels per issue', help: 'A whole number from 0 to 10. 0 means no labels at all.' },
    { key: 'assign', kind: 'boolean', applyOnly: true, label: 'Assign someone', help: 'Lets the assistant assign the person it finds most likely to fit.' },
    {
      key: 'issue_type',
      kind: 'boolean',
      applyOnly: true,
      label: 'Set the issue type',
      help: 'Gives an issue without a type the GitHub issue type that fits, such as Bug or Feature. Repositories whose owner has no issue types are left alone.',
    },
    {
      key: 'needs_info_label',
      kind: 'text',
      applyOnly: true,
      maxLength: 100,
      label: 'Label for bugs that lack information',
      help: 'Added to bug reports that lack steps, versions or logs. The label must already exist. It does not count toward the label limit. Leave empty to turn it off.',
    },
    {
      key: 'comment',
      kind: 'select',
      applyOnly: true,
      label: 'Triage comment',
      help: 'Whether the assistant posts its triage comment. Only when needed posts it for duplicates, missing information or labels it was unsure about, or when it changed nothing. Never only sets labels, the assignee and the type.',
      options: [
        { value: 'always', label: 'Always' },
        { value: 'when_needed', label: 'Only when needed' },
        { value: 'never', label: 'Never' },
      ],
    },
    {
      key: 'min_confidence',
      kind: 'number',
      applyOnly: true,
      min: 0,
      max: 1,
      step: 0.05,
      label: 'Minimum confidence',
      help: 'How sure the assistant must be before it assigns someone, sets labels or sets the issue type. A label the decision model chose is set when it is this sure of that label. 0.7 means 70 percent.',
    },
  ],
  bug_enrichment: [
    {
      key: 'bug_label',
      kind: 'text',
      label: 'Label that starts a bug check',
      help: 'An issue that gets this label is looked at as a bug report. Empty turns this off.',
    },
    {
      key: 'reproduced_label',
      kind: 'text',
      applyOnly: true,
      label: 'Label when the bug was reproduced',
      help: 'Added after the assistant could reproduce the bug, if the repository has this label. Empty adds none.',
    },
    {
      key: 'cannot_reproduce_label',
      kind: 'text',
      applyOnly: true,
      label: 'Label when the bug was not reproduced',
      help: 'Added after the assistant could not reproduce the bug, if the repository has this label. Empty adds none.',
    },
  ],
};

/** A feature this UI does not know: edit the plain values its defaults list, nothing else. */
function genericSpecs(values: Values): FieldSpec[] {
  return Object.entries(values).flatMap(([key, value]): FieldSpec[] => {
    const kind = typeof value === 'boolean' ? 'boolean' : typeof value === 'number' ? 'number' : typeof value === 'string' ? 'text' : undefined;
    return kind ? [{ key, kind, label: key, help: '' }] : [];
  });
}

const toList = (text: string) =>
  text
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);

/**
 * A number box that keeps what is being typed ("0." on the way to "0.5") and reports only values
 * that are numbers.
 */
function NumberInput({ id, value, spec, disabled, onValue }: { id: string; value: number; spec: FieldSpec; disabled?: boolean; onValue: (n: number) => void }) {
  const [text, setText] = useState(String(value));
  return (
    <Input
      id={id}
      type="number"
      inputMode="decimal"
      className="oas:max-w-32"
      min={spec.min}
      max={spec.max}
      step={spec.step}
      value={text}
      disabled={disabled}
      onChange={(e) => {
        setText(e.target.value);
        if (e.target.value.trim() !== '' && Number.isFinite(Number(e.target.value))) onValue(Number(e.target.value));
      }}
      onBlur={() => setText(String(value))}
    />
  );
}

function ListInput({ id, value, disabled, onValue }: { id: string; value: string[]; disabled?: boolean; onValue: (list: string[]) => void }) {
  const [text, setText] = useState(value.join(', '));
  return (
    <Input
      id={id}
      value={text}
      disabled={disabled}
      autoComplete="off"
      spellCheck={false}
      placeholder="for example: bug, docs"
      onChange={(e) => {
        setText(e.target.value);
        onValue(toList(e.target.value));
      }}
    />
  );
}

interface Row {
  id: number;
  name: string;
  text: string;
}

const toMap = (rows: Row[]) => Object.fromEntries(rows.filter((r) => r.name.trim() !== '').map((r) => [r.name.trim(), r.text]));

/**
 * Rows of label name and instruction. The rows live here because a half-filled row (no name yet)
 * has no place in the saved object; only rows with a name are reported.
 */
function MapInput({ id, label, value, spec, disabled, onValue }: { id: string; label: string; value: Record<string, string>; spec: FieldSpec; disabled?: boolean; onValue: (m: Record<string, string>) => void }) {
  const next = useRef(0);
  const [rows, setRows] = useState<Row[]>(() => Object.entries(value).map(([name, text]) => ({ id: next.current++, name, text })));
  const update = (list: Row[]) => {
    setRows(list);
    onValue(toMap(list));
  };
  const edit = (rowId: number, patch: Partial<Row>) => update(rows.map((r) => (r.id === rowId ? { ...r, ...patch } : r)));
  const full = rows.length >= (spec.maxEntries ?? Infinity);
  return (
    <div id={id} role="group" aria-label={label} className="oas:space-y-3">
      {rows.map((row, i) => (
        <div key={row.id} className="oas:flex oas:items-start oas:gap-2">
          <div className="oas:grid oas:flex-1 oas:gap-2 sm:oas:grid-cols-[12rem_1fr]">
            <Input
              aria-label={`Label name ${i + 1}`}
              value={row.name}
              maxLength={100}
              disabled={disabled}
              autoComplete="off"
              spellCheck={false}
              placeholder="label"
              onChange={(e) => edit(row.id, { name: e.target.value })}
            />
            <Textarea
              aria-label={`Instruction for label ${i + 1}`}
              rows={2}
              maxLength={spec.maxLength}
              value={row.text}
              disabled={disabled}
              placeholder="when this label applies"
              onChange={(e) => edit(row.id, { text: e.target.value })}
            />
          </div>
          <Button type="button" variant="ghost" size="icon" aria-label={`Remove label ${i + 1}`} disabled={disabled} onClick={() => update(rows.filter((r) => r.id !== row.id))}>
            <Trash2Icon aria-hidden />
          </Button>
        </div>
      ))}
      {disabled ? null : (
        <Button type="button" variant="outline" size="sm" disabled={full} onClick={() => setRows([...rows, { id: next.current++, name: '', text: '' }])}>
          <PlusIcon aria-hidden /> Add a label
        </Button>
      )}
    </div>
  );
}

function OptionField({
  spec,
  idPrefix,
  value,
  disabled,
  problem,
  onChange,
}: {
  spec: FieldSpec;
  idPrefix: string;
  value: unknown;
  disabled?: boolean;
  problem?: string;
  onChange: Change;
}) {
  const id = `${idPrefix}-${spec.key}`;
  const help = (
    <FieldDescription>
      {spec.help}
      {spec.applyOnly ? ' Only used in Apply mode.' : ''}
    </FieldDescription>
  );
  if (spec.kind === 'boolean') {
    return (
      <Field orientation="horizontal" className="oas:items-start">
        <Switch id={id} checked={value === true} disabled={disabled} onCheckedChange={(v) => onChange(spec.key, v)} />
        <div className="oas:space-y-1">
          <FieldLabel htmlFor={id}>{spec.label}</FieldLabel>
          {help}
        </div>
      </Field>
    );
  }
  return (
    <Field data-invalid={!!problem}>
      <FieldLabel htmlFor={id}>{spec.label}</FieldLabel>
      {spec.kind === 'number' ? (
        <NumberInput id={id} value={Number(value ?? 0)} spec={spec} disabled={disabled} onValue={(n) => onChange(spec.key, n)} />
      ) : spec.kind === 'list' ? (
        <ListInput id={id} value={Array.isArray(value) ? (value as string[]) : []} disabled={disabled} onValue={(l) => onChange(spec.key, l)} />
      ) : spec.kind === 'map' ? (
        <MapInput
          id={id}
          label={spec.label}
          value={value && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, string>) : {}}
          spec={spec}
          disabled={disabled}
          onValue={(m) => onChange(spec.key, m)}
        />
      ) : spec.kind === 'textarea' ? (
        <Textarea
          id={id}
          rows={spec.rows ?? 4}
          maxLength={spec.maxLength}
          value={typeof value === 'string' ? value : ''}
          disabled={disabled}
          placeholder={spec.placeholder}
          spellCheck={false}
          onChange={(e) => onChange(spec.key, e.target.value)}
        />
      ) : spec.kind === 'select' ? (
        <Select value={typeof value === 'string' ? value : ''} onValueChange={(v) => onChange(spec.key, v)} disabled={disabled}>
          <SelectTrigger id={id} className="oas:w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {(spec.options ?? []).map((o) => (
              <SelectItem key={o.value} value={o.value}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      ) : (
        <Input
          id={id}
          value={typeof value === 'string' ? value : ''}
          maxLength={spec.maxLength}
          disabled={disabled}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => onChange(spec.key, e.target.value)}
        />
      )}
      {help}
      <FieldError>{problem}</FieldError>
    </Field>
  );
}

/**
 * The options of one feature in a collapsed "Options" section under its mode. The form shows the
 * effective value of every key (stored, else the default from the backend); the backend's own
 * validation message is shown at the form so nobody has to read JSON.
 */
export function FeatureOptionsForm({
  feature,
  mode,
  values,
  error,
  disabled,
  idPrefix,
  onChange,
}: {
  feature: Feature;
  mode: Mode;
  /** The effective options as edited so far. */
  values: Values;
  error?: string;
  disabled?: boolean;
  idPrefix: string;
  onChange: (next: Values) => void;
}) {
  const defaults = feature.default_options ?? {};
  // Remounts the inputs that keep their own text, so a reset shows the defaults.
  const [epoch, setEpoch] = useState(0);
  const known = SPECS[feature.id];
  const specs = known ?? genericSpecs(values);
  if (specs.length === 0) return null;
  const atDefaults = same(sortKeys(values), sortKeys(defaults));
  const set: Change = (key, value) => onChange({ ...values, [key]: value });
  const bothLists =
    feature.id === 'issue_triage' &&
    ((values.label_allowlist as string[] | undefined)?.length ?? 0) > 0 &&
    ((values.label_denylist as string[] | undefined)?.length ?? 0) > 0;

  return (
    <details className="oas:rounded-md oas:border oas:bg-muted/30 oas:px-3 oas:py-2" open={error ? true : undefined}>
      <summary className="oas:cursor-pointer oas:text-sm oas:font-medium">
        Options
        {atDefaults ? null : <span className="oas:font-normal oas:text-muted-foreground"> (changed from the defaults)</span>}
      </summary>
      <div className="oas:mt-3 oas:space-y-4" key={epoch}>
        {mode === 'off' ? (
          <p className="oas:text-sm oas:text-muted-foreground">This feature is off, so these options have no effect until you switch it on.</p>
        ) : null}
        {error ? (
          <p role="alert" className="oas:text-sm oas:text-destructive">
            {error}
          </p>
        ) : null}
        {specs.filter((spec) => spec.kind !== 'depth').map((spec) => (
          <OptionField
            key={spec.key}
            spec={spec}
            idPrefix={idPrefix}
            value={values[spec.key]}
            disabled={disabled}
            problem={bothLists && spec.key === 'label_denylist' ? 'Use either the allow list or the deny list, not both.' : undefined}
            onChange={set}
          />
        ))}
        {disabled ? null : (
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={atDefaults}
            onClick={() => {
              onChange(effectiveOptions(defaults, undefined));
              setEpoch((n) => n + 1);
            }}
          >
            <RotateCcwIcon aria-hidden /> Reset to defaults
          </Button>
        )}
      </div>
    </details>
  );
}
