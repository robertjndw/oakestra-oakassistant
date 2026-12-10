import { Button, Field, FieldDescription, FieldError, FieldLabel, Input, Switch } from '@oakestra/ui';
import { RotateCcwIcon } from 'lucide-react';
import { useState } from 'react';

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
  kind: 'boolean' | 'number' | 'list' | 'text' | 'depth';
  step?: number;
  min?: number;
  max?: number;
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
    { key: 'max_labels', kind: 'number', min: 0, max: 10, step: 1, label: 'Most labels per issue', help: 'A whole number from 0 to 10. 0 means no labels at all.' },
    { key: 'assign', kind: 'boolean', applyOnly: true, label: 'Assign someone', help: 'Lets the assistant assign the person it finds most likely to fit.' },
    {
      key: 'min_confidence',
      kind: 'number',
      applyOnly: true,
      min: 0,
      max: 1,
      step: 0.05,
      label: 'Minimum confidence',
      help: 'How sure the assistant must be before it assigns someone or sets labels. 0.7 means 70 percent.',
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
      ) : (
        <Input
          id={id}
          value={typeof value === 'string' ? value : ''}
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
