import { Button, DisabledReason, FormSection, SettingRow, Textarea, ToggleGroup, ToggleGroupItem, plural } from '@oakestra/ui';
import {
  NumberField,
  SegmentedField,
  SelectField,
  SwitchField,
  TextareaField,
  TextField,
} from '@oakestra/ui/form';
import { PlusIcon, RotateCcwIcon, Trash2Icon } from 'lucide-react';
import { useRef, useState } from 'react';
import { get, useController, useFieldArray, useFormContext, useFormState, useWatch } from 'react-hook-form';
import { z } from 'zod';

import type { Feature, FeatureOptions, Mode } from '../api';
import { MODE_HELP, MODE_LABELS } from '../lib';
import { DepthField, SeverityLine } from './depth-picker';
import { LabelMultiSelect, LabelNames, LabelSelect, LabelsRepository, useLabelSource } from './label-picker';

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
const sortKeys = (o: FeatureOptions): FeatureOptions => Object.fromEntries(Object.entries(o).sort(([a], [b]) => a.localeCompare(b)));

/** Every key at its default, then the stored ones on top: what the backend actually uses. */
export const effectiveOptions = (defaults: FeatureOptions | undefined, stored: FeatureOptions | undefined): FeatureOptions => ({
  ...defaults,
  ...stored,
});

/**
 * What to send for a feature's options: nothing when they still equal what is stored, `null`
 * when they are back at the defaults, else only the keys that differ from the defaults. Leaving
 * defaults out lets them follow the backend if it ever changes them.
 */
export function optionsPatch(defaults: FeatureOptions | undefined, stored: FeatureOptions | undefined, draft: FeatureOptions): FeatureOptions | null | undefined {
  const base = effectiveOptions(defaults, undefined);
  if (same(sortKeys(draft), sortKeys(effectiveOptions(defaults, stored)))) return undefined;
  const diff = Object.fromEntries(Object.entries(draft).filter(([k, v]) => !same(v, base[k])));
  return Object.keys(diff).length === 0 ? null : diff;
}

type Kind = 'boolean' | 'number' | 'label' | 'labels' | 'list' | 'labelScope' | 'map' | 'text' | 'textarea' | 'select';

interface Spec {
  key: string;
  /** labelScope: the key of the deny list; `key` is the allow list. Both are edited by one control. */
  pair?: string;
  label: string;
  help: string;
  kind: Kind;
  /** Only has an effect while the feature is in Apply mode. */
  applyOnly?: boolean;
  min?: number;
  max?: number;
  /** text and textarea: the backend's length limit; map: per instruction; list: per entry. */
  maxLength?: number;
  /** map: the most rows the backend takes; labelScope and labels: the most labels; list: the most lines. */
  maxEntries?: number;
  placeholder?: string;
  options?: { value: string; label: string }[];
}

/** A collapsed group of options under a feature, named for what the options are about. */
interface Group {
  id: string;
  title: string;
  specs: Spec[];
}

const SEVERITIES = [
  { value: 'critical', label: 'Critical' },
  { value: 'major', label: 'Major' },
  { value: 'minor', label: 'Minor' },
  { value: 'nit', label: 'Nit' },
];

// `depth` of issue triage is not here: it is a choice next to the mode, not a rarely used option.
const GROUPS: Record<string, Group[]> = {
  pr_review: [
    {
      id: 'review',
      title: 'Review',
      specs: [
        { key: 'auto_review', kind: 'boolean', label: 'Review every pull request automatically', help: 'Reviews a pull request when it is opened, reopened, marked ready or gets new commits. Switched off, a review only starts when someone asks: by requesting the assistant account as reviewer, with a "/oak review" comment, or with Run now.' },
        { key: 'review_drafts', kind: 'boolean', label: 'Review draft pull requests automatically', help: 'With automatic reviews on, also review pull requests that are still marked as draft. A review someone asks for runs on a draft either way.' },
        { key: 'request_changes', kind: 'boolean', applyOnly: true, label: 'Allow "Request changes"', help: 'Lets the assistant mark a review as "Request changes" when it finds problems. Switched off, it only comments.' },
        { key: 'inline_min_severity', kind: 'select', label: 'Inline comments from severity', help: 'Findings below this severity are listed in a collapsed section of the review summary instead of on the line.', options: SEVERITIES },
        { key: 'max_inline_comments', kind: 'number', min: 0, max: 25, label: 'Maximum inline comments', help: 'Further findings, least severe first, move to the collapsed section.' },
        { key: 'instructions', kind: 'textarea', maxLength: 4000, label: 'Review instructions', help: 'Given to the model for every review of this repository: what to focus on or skip, tone, or the language to write in.' },
      ],
    },
    {
      id: 'templates',
      title: 'Templates',
      specs: [
        { key: 'comment_template', kind: 'textarea', maxLength: 2000, placeholder: '**{{severity}}: {{title}}**\n\n{{body}}\n\n{{suggestion}}', label: 'Finding template', help: 'Layout of each finding. Placeholders: {{severity}}, {{title}}, {{body}}, {{suggestion}}, {{path}}, {{lines}}. {{suggestion}} must be on a line of its own. Empty uses the built-in layout.' },
        { key: 'summary_template', kind: 'textarea', maxLength: 4000, placeholder: '**OakAssistant review** of {{sha}} · {{stats}}\n\n{{summary}}\n\n{{verdict_note}}\n\n{{findings}}', label: 'Review summary template', help: 'Layout of the review summary. Placeholders: {{sha}}, {{summary}}, {{verdict_note}}, {{stats}}, {{findings}}. {{findings}} must be on a line of its own. Empty uses the built-in layout.' },
      ],
    },
  ],
  issue_triage: [
    {
      id: 'labels',
      title: 'Labels',
      specs: [
        { key: 'label_allowlist', pair: 'label_denylist', kind: 'labelScope', maxEntries: 100, label: 'Labels to choose from', help: 'Which of the repository\'s labels the assistant may put on an issue.' },
        { key: 'label_instructions', kind: 'map', maxEntries: 100, maxLength: 500, label: 'Label instructions', help: 'Say when a label applies, for labels whose description is missing or vague. The assistant reads it next to the description.' },
        { key: 'max_labels', kind: 'number', min: 0, max: 10, label: 'Most labels per issue', help: '0 means no labels at all.' },
      ],
    },
    {
      id: 'apply',
      title: 'Changes in Apply mode',
      specs: [
        { key: 'assign', kind: 'boolean', applyOnly: true, label: 'Assign someone', help: 'Lets the assistant assign the person it finds most likely to fit.' },
        { key: 'issue_type', kind: 'boolean', applyOnly: true, label: 'Set the issue type', help: 'Gives an issue without a type the issue type that fits, such as Bug or Feature.' },
        { key: 'needs_info_label', kind: 'label', applyOnly: true, label: 'Label for bugs that lack information', help: 'Added to bug reports that lack steps, versions or logs. No label turns it off.' },
        {
          key: 'comment', kind: 'select', applyOnly: true, label: 'Triage comment',
          help: 'Only when needed posts it for duplicates, missing information or labels it was unsure about, or when it changed nothing. Never only sets labels, the assignee and the type.',
          options: [
            { value: 'always', label: 'Always' },
            { value: 'when_needed', label: 'Only when needed' },
            { value: 'never', label: 'Never' },
          ],
        },
        { key: 'min_confidence', kind: 'number', applyOnly: true, min: 0, max: 1, label: 'Minimum confidence', help: 'How sure the assistant must be before it assigns someone, sets labels or sets the issue type. 0.7 means 70 percent.' },
      ],
    },
  ],
  bug_enrichment: [
    {
      id: 'labels',
      title: 'Labels',
      specs: [
        { key: 'bug_label', kind: 'label', label: 'Label that starts a bug check', help: 'An issue that gets this label is looked at as a bug report. No label turns this off.' },
        { key: 'reproduced_label', kind: 'label', applyOnly: true, label: 'Label when the bug was reproduced', help: 'Added after the assistant could reproduce the bug.' },
        { key: 'cannot_reproduce_label', kind: 'label', applyOnly: true, label: 'Label when the bug was not reproduced', help: 'Added after the assistant could not reproduce the bug.' },
      ],
    },
  ],
  fix_issue: [
    {
      id: 'approval',
      title: 'Approval',
      specs: [
        { key: 'require_approval', kind: 'boolean', applyOnly: true, label: 'Wait for approval before changing code', help: 'The pull request is only opened after a thumbs-up on the plan or "/oak approve". Switched off, it opens right after the plan.' },
        { key: 'approvers', kind: 'list', applyOnly: true, maxEntries: 50, maxLength: 100, placeholder: 'One login per line', label: 'Who can approve', help: 'Logins that may approve a plan and ask for changes on the pull request. Empty means everyone with write access.' },
        { key: 'plan_expiry_days', kind: 'number', min: 1, max: 90, label: 'Days a plan stays open', help: 'A plan nobody approved by then is dropped.' },
      ],
    },
    {
      id: 'pull_request',
      title: 'Pull request',
      specs: [
        { key: 'draft', kind: 'boolean', applyOnly: true, label: 'Open as draft', help: 'The pull request starts as a draft until someone marks it ready.' },
        { key: 'request_review', kind: 'boolean', applyOnly: true, label: 'Ask for a review', help: 'Requests a review from the person who approved the plan.' },
        { key: 'pr_labels', kind: 'labels', applyOnly: true, maxEntries: 20, label: 'Labels for the pull request', help: 'Repository labels put on every pull request it opens.' },
        { key: 'branch_prefix', kind: 'text', applyOnly: true, maxLength: 50, label: 'Branch prefix', help: 'Its branches start with this text, such as oakassistant/.' },
      ],
    },
    {
      id: 'limits',
      title: 'Limits',
      specs: [
        { key: 'max_changed_files', kind: 'number', applyOnly: true, min: 1, max: 100, label: 'Most changed files', help: 'A change touching more files is not opened as a pull request.' },
        { key: 'max_feedback_rounds', kind: 'number', applyOnly: true, min: 0, max: 20, label: 'Most feedback rounds', help: 'How often it answers review feedback on one pull request. 0 means never.' },
        { key: 'protected_paths', kind: 'list', applyOnly: true, maxEntries: 50, maxLength: 200, placeholder: '.github/', label: 'Paths it never writes', help: 'One path prefix per line. A change that touches one of them is refused.' },
      ],
    },
    {
      id: 'instructions',
      title: 'Instructions',
      specs: [
        { key: 'instructions', kind: 'textarea', maxLength: 4000, label: 'Fix instructions', help: 'Given to the model for every plan and change: coding rules, what to avoid, or the language to write in.' },
      ],
    },
  ],
};

/** A feature this UI does not know: the plain values its defaults list, nothing else. */
function groupsOf(feature: Feature): Group[] {
  const known = GROUPS[feature.id];
  if (known) return known.map((g) => ({ ...g, specs: g.specs.filter((s) => s.key in (feature.default_options ?? {})) })).filter((g) => g.specs.length > 0);
  const specs = Object.entries(feature.default_options ?? {}).flatMap(([key, value]): Spec[] => {
    const kind = typeof value === 'boolean' ? 'boolean' : typeof value === 'number' ? 'number' : typeof value === 'string' ? 'text' : undefined;
    return kind ? [{ key, kind, label: key, help: '' }] : [];
  });
  return specs.length > 0 ? [{ id: 'options', title: 'Options', specs }] : [];
}

/** Where a feature's modes mean more than the generic wording says. */
const MODE_HELP_BY_FEATURE: Record<string, Partial<Record<Mode, string>>> = {
  fix_issue: {
    suggest: 'Posts a plan on the issue and stops.',
    apply: 'Posts a plan and, once approved, opens a pull request and answers review feedback.',
  },
};

/** How a feature is started, shown on its tab. */
const USAGE: Record<string, string> = {
  fix_issue: 'Assign the assistant account to an issue or comment "/oak fix". Approve the plan with a thumbs-up or "/oak approve"; "/oak stop" ends it.',
};

const specsOf = (feature: Feature) => groupsOf(feature).flatMap((g) => g.specs);

/** Label instructions are edited as rows, since a row without a name yet has no place in the map. */
interface InstructionRow {
  name: string;
  text: string;
}

/** The form's shape of a feature's options: the effective values, label instructions as rows. */
export function optionsToForm(feature: Feature, stored: FeatureOptions | undefined): FeatureOptions {
  const values = effectiveOptions(feature.default_options, stored);
  for (const spec of specsOf(feature)) {
    if (spec.kind === 'map') {
      const map = values[spec.key];
      values[spec.key] = Object.entries(map && typeof map === 'object' && !Array.isArray(map) ? map : {}).map(([name, text]) => ({ name, text: String(text) }));
    } else if (spec.kind === 'list') {
      // One textarea line per entry: a list of plain strings needs no row editor.
      values[spec.key] = names(values[spec.key]).join('\n');
    }
  }
  return values;
}

const names = (value: unknown): string[] => (Array.isArray(value) ? value.map((s) => String(s).trim()).filter(Boolean) : []);

/** Back to the backend's shape: rows to a map, empty list entries dropped. */
export function optionsFromForm(feature: Feature, values: FeatureOptions): FeatureOptions {
  const out = { ...values };
  for (const spec of specsOf(feature)) {
    const value = out[spec.key];
    if (spec.kind === 'map' && Array.isArray(value)) {
      out[spec.key] = Object.fromEntries((value as InstructionRow[]).filter((r) => r.name.trim() !== '').map((r) => [r.name.trim(), r.text]));
    } else if (spec.kind === 'list') {
      out[spec.key] = typeof value === 'string' ? names(value.split('\n')) : [];
    } else if (spec.kind === 'labels') {
      out[spec.key] = names(value);
    } else if (spec.kind === 'labelScope') {
      for (const key of [spec.key, spec.pair]) if (key && Array.isArray(out[key])) out[key] = names(out[key]);
    } else if (spec.kind === 'label' && typeof value === 'string') {
      out[spec.key] = value.trim();
    }
  }
  return out;
}

/** The checks of one feature's options; keys this UI does not know pass as they are. */
export function optionsSchema(feature: Feature) {
  const shape: Record<string, z.ZodType> = {};
  for (const spec of specsOf(feature)) {
    const max = spec.maxLength;
    if (spec.kind === 'number') {
      let n = z.number({ error: 'Enter a number.' });
      if (spec.min !== undefined) n = n.min(spec.min, `At least ${spec.min}.`);
      if (spec.max !== undefined) n = n.max(spec.max, `At most ${spec.max}.`);
      shape[spec.key] = spec.max !== undefined && spec.max > 1 ? n.int('Enter a whole number.') : n;
    } else if (spec.kind === 'boolean') shape[spec.key] = z.boolean();
    else if (spec.kind === 'labelScope') {
      const most = spec.maxEntries ?? 100;
      for (const key of [spec.key, spec.pair]) if (key) shape[key] = z.array(z.string()).max(most, `At most ${most} labels.`);
    } else if (spec.kind === 'labels') {
      const most = spec.maxEntries ?? 100;
      shape[spec.key] = z.array(z.string()).max(most, `At most ${most} labels.`);
    } else if (spec.kind === 'list') {
      const most = spec.maxEntries ?? 100;
      const each = spec.maxLength ?? 200;
      shape[spec.key] = z.string().refine((v) => names(v.split('\n')).length <= most, `At most ${most} lines.`).refine((v) => v.split('\n').every((l) => l.trim().length <= each), `Each line at most ${each} characters.`);
    } else if (spec.kind === 'map') {
      shape[spec.key] = z.array(z.object({ name: z.string().max(100, 'At most 100 characters.'), text: z.string().max(max ?? 500, `At most ${max ?? 500} characters.`) })).max(spec.maxEntries ?? 100, `At most ${spec.maxEntries ?? 100} labels.`);
    } else shape[spec.key] = max ? z.string().max(max, `At most ${max} characters.`) : z.string();
  }
  return z.looseObject(shape).superRefine((values, ctx) => {
    const allow = values.label_allowlist;
    const deny = values.label_denylist;
    if (Array.isArray(allow) && Array.isArray(deny) && allow.some((s) => String(s).trim()) && deny.some((s) => String(s).trim())) {
      ctx.addIssue({ code: 'custom', path: ['label_allowlist'], message: 'Use either the allow list or the deny list, not both.' });
    }
  });
}

function OptionField({ spec, name, readOnly }: { spec: Spec; name: string; readOnly: boolean }) {
  const props = { name, label: spec.label, description: `${spec.help}${spec.applyOnly ? ' Only used in Apply mode.' : ''}` };
  switch (spec.kind) {
    case 'boolean':
      return <SwitchField {...props} />;
    case 'number':
      return <NumberField {...props} min={spec.min} max={spec.max} step={spec.max === 1 ? 0.05 : 1} />;
    case 'label':
      return <LabelField {...props} readOnly={readOnly} />;
    case 'labels':
      return <LabelsField {...props} max={spec.maxEntries} readOnly={readOnly} />;
    case 'list':
      return <TextareaField {...props} rows={3} placeholder={spec.placeholder} mono />;
    case 'labelScope':
      return <LabelScopeField {...props} pairName={`${name.slice(0, name.lastIndexOf('.'))}.${spec.pair ?? ''}`} max={spec.maxEntries} readOnly={readOnly} />;
    case 'map':
      return <InstructionsField {...props} spec={spec} readOnly={readOnly} />;
    case 'textarea':
      return <TextareaField {...props} rows={4} maxLength={spec.maxLength} placeholder={spec.placeholder} mono={spec.key.endsWith('_template')} />;
    case 'select':
      return <SelectField {...props} options={spec.options ?? []} />;
    default:
      return <TextField {...props} maxLength={spec.maxLength} mono />;
  }
}

interface FieldProps {
  name: string;
  label: string;
  description: string;
  readOnly: boolean;
}

/** One label of the repository, or none. */
function LabelField({ name, label, description, readOnly }: FieldProps) {
  const { control } = useFormContext();
  const { field, fieldState } = useController({ name, control });
  const source = useLabelSource();
  const value = typeof field.value === 'string' ? field.value : '';
  return (
    <SettingRow
      label={label}
      description={description}
      error={fieldState.error?.message}
      dirty={fieldState.isDirty}
      controlWidth="md"
      readOnlyValue={readOnly ? <LabelNames names={value ? [value] : []} /> : undefined}
    >
      {(controlProps) => <LabelSelect {...controlProps} aria-labelledby={`${controlProps.id}-label`} value={value} onChange={field.onChange} onBlur={field.onBlur} source={source} />}
    </SettingRow>
  );
}

/** Several labels of the repository, for an option that is a plain list of them. */
function LabelsField({ name, label, description, max, readOnly }: FieldProps & { max?: number }) {
  const { control } = useFormContext();
  const { field, fieldState } = useController({ name, control });
  const source = useLabelSource();
  const value = names(field.value);
  return (
    <SettingRow
      label={label}
      description={description}
      error={fieldState.error?.message}
      dirty={fieldState.isDirty}
      control="below"
      readOnlyValue={readOnly ? <LabelNames names={value} /> : undefined}
    >
      {() => (
        <div role="group" aria-label={label}>
          <LabelMultiSelect value={value} onChange={field.onChange} source={source} max={max} />
        </div>
      )}
    </SettingRow>
  );
}

type Scope = 'all' | 'allow' | 'deny';

const SCOPES: { value: Scope; label: string; help: string; readOnly: string }[] = [
  { value: 'all', label: 'Every label', help: 'The assistant may choose any label of the repository.', readOnly: 'Every label' },
  { value: 'allow', label: 'Only selected', help: 'The assistant may only choose the labels below.', readOnly: 'Only' },
  { value: 'deny', label: 'All but selected', help: 'The assistant may choose any label except the ones below.', readOnly: 'Every label except' },
];

/**
 * The allow list and the deny list as one choice, since the backend takes only one of them:
 * every label, only the selected ones, or all but the selected ones.
 */
function LabelScopeField({ name, pairName, label, description, max, readOnly }: FieldProps & { pairName: string; max?: number }) {
  const { control, setValue } = useFormContext();
  const [allowValue, denyValue] = useWatch({ control, name: [name, pairName] }) as [unknown, unknown];
  const { errors, defaultValues } = useFormState({ control, name: [name, pairName] });
  const source = useLabelSource();
  const allow = names(allowValue);
  const deny = names(denyValue);
  // The lists cannot tell "only selected, nothing selected yet" from "every label", so the choice
  // is kept here while both are empty.
  const [pending, setPending] = useState<Scope>(() => (allow.length > 0 ? 'allow' : deny.length > 0 ? 'deny' : 'all'));
  const scope: Scope = allow.length > 0 ? 'allow' : deny.length > 0 ? 'deny' : pending;
  const selected = scope === 'allow' ? allow : scope === 'deny' ? deny : [];
  // Going to "Every label" and back gives the selection back.
  const kept = useRef<string[]>([]);

  const write = (next: Scope, list: string[]) => {
    const options = { shouldDirty: true, shouldValidate: true };
    setValue(name, next === 'allow' ? list : [], options);
    setValue(pairName, next === 'deny' ? list : [], options);
  };
  const changeScope = (next: Scope) => {
    if (scope !== 'all') kept.current = selected;
    setPending(next);
    write(next, kept.current);
  };
  const changeSelected = (list: string[]) => {
    kept.current = list;
    write(scope, list);
  };

  const current = SCOPES.find((s) => s.value === scope);
  const messageOf = (path: string) => {
    const found: unknown = get(errors, path);
    return typeof found === 'object' && found !== null && 'message' in found && typeof found.message === 'string' ? found.message : undefined;
  };
  const error = messageOf(name) ?? messageOf(pairName);
  const dirty = !same(allow, names(get(defaultValues, name))) || !same(deny, names(get(defaultValues, pairName)));
  return (
    <SettingRow
      label={label}
      description={description}
      error={error}
      dirty={dirty}
      control="below"
      readOnlyValue={
        readOnly ? (
          <span className="oas:inline-flex oas:flex-wrap oas:items-center oas:gap-1.5">
            {current?.readOnly}
            {selected.length > 0 ? <LabelNames names={selected} /> : null}
          </span>
        ) : undefined
      }
    >
      {(controlProps) => (
        <div className="oas:space-y-3">
          <div>
            <ToggleGroup
              type="single"
              variant="outline"
              id={controlProps.id}
              aria-labelledby={`${controlProps.id}-label`}
              aria-describedby={controlProps['aria-describedby']}
              aria-invalid={controlProps['aria-invalid']}
              value={scope}
              onValueChange={(next) => {
                if (next) changeScope(next as Scope);
              }}
            >
              {SCOPES.map((s) => (
                <ToggleGroupItem key={s.value} value={s.value} className="oas:flex-none oas:px-3">
                  {s.label}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </div>
          <p className="oas:text-sm oas:text-muted-foreground">
            {scope !== 'all' && selected.length === 0 ? 'Nothing is selected yet, so every label can still be chosen.' : current?.help}
          </p>
          {scope === 'all' ? null : (
            <div role="group" aria-label={scope === 'allow' ? 'Labels the assistant may choose' : 'Labels the assistant never chooses'}>
              <LabelMultiSelect value={selected} onChange={changeSelected} source={source} max={max} />
            </div>
          )}
        </div>
      )}
    </SettingRow>
  );
}

function InstructionLabel({ name, index, taken, defaultOpen }: { name: string; index: number; taken: readonly string[]; defaultOpen: boolean }) {
  const { control } = useFormContext();
  const { field } = useController({ name, control });
  const source = useLabelSource();
  const value = typeof field.value === 'string' ? field.value : '';
  return (
    <LabelSelect
      value={value}
      onChange={field.onChange}
      onBlur={field.onBlur}
      source={source}
      exclude={taken}
      placeholder="Choose a label"
      defaultOpen={defaultOpen}
      prefix={`Label ${index + 1}: `}
    />
  );
}

/** Rows of label and instruction. A rare enough shape that the shared fields have no map field. */
function InstructionsField({ name, label, description, spec, readOnly }: { name: string; label: string; description: string; spec: Spec; readOnly: boolean }) {
  const { register, control } = useFormContext();
  const { fields, append, remove } = useFieldArray({ name, control });
  const rows = (useWatch({ control, name }) ?? []) as InstructionRow[];
  // The row that was just added opens its list, so adding a label takes one click.
  const [added, setAdded] = useState<string>();
  const full = fields.length >= (spec.maxEntries ?? Infinity);
  return (
    <SettingRow label={label} description={description} control="below" readOnlyValue={readOnly ? (fields.length > 0 ? plural(fields.length, 'label') : '-') : undefined}>
      {(controlProps) => (
        <div role="group" aria-label={label} id={controlProps.id} className="oas:flex oas:flex-col oas:gap-2">
          {fields.map((field, i) => (
            <div key={field.id} className="oas:flex oas:items-start oas:gap-2">
              <div className="oas:grid oas:min-w-0 oas:flex-1 oas:gap-2 oas:sm:grid-cols-[14rem_1fr]">
                <InstructionLabel
                  name={`${name}.${i}.name`}
                  index={i}
                  taken={rows.filter((_, at) => at !== i).map((r) => r?.name ?? '').filter(Boolean)}
                  defaultOpen={added !== undefined && i === fields.length - 1 && !rows[i]?.name}
                />
                <Textarea aria-label={`Instruction for label ${i + 1}`} rows={2} maxLength={spec.maxLength} placeholder="When this label applies" {...register(`${name}.${i}.text`)} />
              </div>
              <Button type="button" variant="ghost" size="icon-sm" aria-label={`Remove label ${i + 1}`} onClick={() => remove(i)}>
                <Trash2Icon aria-hidden />
              </Button>
            </div>
          ))}
          <div>
            <DisabledReason reason={full ? `At most ${spec.maxEntries ?? 0} labels.` : undefined}>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={full}
                onClick={() => {
                  append({ name: '', text: '' }, { shouldFocus: false });
                  setAdded(String(fields.length));
                }}
              >
                <PlusIcon aria-hidden /> Add label
              </Button>
            </DisabledReason>
          </div>
        </div>
      )}
    </SettingRow>
  );
}

/** "Defaults" or "2 changed", for the header of a closed group. */
function GroupSummary({ feature, group }: { feature: Feature; group: Group }) {
  const base = optionsToForm(feature, undefined);
  const values = (useWatch({ name: `features.${feature.id}.options` }) ?? {}) as FeatureOptions;
  const changed = group.specs.filter((s) => [s.key, s.pair].some((key) => key !== undefined && !same(values[key], base[key]))).length;
  return changed === 0 ? 'Defaults' : `${plural(changed, 'change')} from the defaults`;
}

function ModeHelp({ name, feature }: { name: string; feature: string }) {
  const mode = useWatch({ name }) as Mode | undefined;
  return mode ? (MODE_HELP_BY_FEATURE[feature]?.[mode] ?? MODE_HELP[mode]) : null;
}

/**
 * A 422 the backend gave for a feature's options as a whole ("label_allowlist and
 * label_denylist cannot both be set"), shown under the mode where it cannot be missed even
 * while the options are collapsed.
 */
function OptionsError({ id }: { id: string }) {
  const { errors } = useFormState({ name: `features.${id}.options` });
  const message = (errors.features as Record<string, { options?: { message?: string } }> | undefined)?.[id]?.options?.message;
  return message ? (
    <p role="alert" className="oas:text-sm oas:text-destructive">
      {message}
    </p>
  ) : null;
}

function ResetOptions({ feature, onReset }: { feature: Feature; onReset: () => void }) {
  const { setValue } = useFormContext();
  const name = `features.${feature.id}.options`;
  const base = optionsToForm(feature, undefined);
  const values = (useWatch({ name }) ?? {}) as FeatureOptions;
  const atDefaults = same(sortKeys(values), sortKeys(base));
  return (
    <DisabledReason reason={atDefaults ? 'Every option is at its default.' : undefined}>
      <Button
        type="button"
        variant="ghost"
        size="sm"
        disabled={atDefaults}
        onClick={() => {
          setValue(name, base, { shouldDirty: true, shouldValidate: true });
          onReset();
        }}
      >
        <RotateCcwIcon aria-hidden /> Reset to defaults
      </Button>
    </DisabledReason>
  );
}

/**
 * One feature of a repository: its mode, the depth for triage, and its options in collapsed
 * groups that say in their header whether anything differs from the defaults.
 */
export function FeatureSection({ feature, repositoryId, decisionModel, readOnly }: { feature: Feature; repositoryId: string; decisionModel?: string; readOnly: boolean }) {
  const prefix = `features.${feature.id}`;
  const groups = groupsOf(feature);
  // A reset remounts the option fields, so what they keep next to the form starts over with it.
  const [resets, setResets] = useState(0);
  return (
    <FormSection id={`feature-${feature.id}`} title={feature.label} description={feature.description} actions={groups.length > 0 && !readOnly ? <ResetOptions feature={feature} onReset={() => setResets((n) => n + 1)} /> : undefined}>
      <SegmentedField
        name={`${prefix}.mode`}
        label="Mode"
        description={<ModeHelp name={`${prefix}.mode`} feature={feature.id} />}
        options={feature.modes.map((m) => ({ value: m, label: MODE_LABELS[m] }))}
      />
      <OptionsError id={feature.id} />
      {USAGE[feature.id] ? <p className="oas:text-sm oas:text-muted-foreground">{USAGE[feature.id]}</p> : null}
      {feature.id === 'issue_triage' && feature.default_options && 'depth' in feature.default_options ? (
        <DepthField name={`${prefix}.options.depth`} decisionModel={decisionModel} readOnly={readOnly} />
      ) : null}
      {feature.id === 'bug_enrichment' ? <SeverityLine decisionModel={decisionModel} /> : null}
      {groups.map((group) => (
        <FormSection
          key={group.id}
          id={`feature-${feature.id}-${group.id}`}
          title={group.title}
          collapsible
          summary={<GroupSummary feature={feature} group={group} />}
        >
          {/* Read-only views show names only: the labels are read from the forge for admins. */}
          <LabelsRepository value={readOnly ? undefined : repositoryId}>
            {group.specs.map((spec) => (
              <OptionField key={`${spec.key}-${resets}`} spec={spec} name={`${prefix}.options.${spec.key}`} readOnly={readOnly} />
            ))}
          </LabelsRepository>
        </FormSection>
      ))}
    </FormSection>
  );
}
