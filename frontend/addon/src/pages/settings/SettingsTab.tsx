import { EmptyState, FormSection, QueryState } from '@oakestra/ui';
import { PresetField, SettingsForm, SliderField, TextField, TextareaField, useSchemaForm } from '@oakestra/ui/form';
import { useMemo } from 'react';
import { useWatch } from 'react-hook-form';

import { type Feature, type Settings, useFeatures, useIsAdmin, useSaveSettings, useSettings } from '../../api';
import { DefaultNumberField } from '../../components/default-field';
import {
  changes,
  megabytes,
  otherKeys,
  parseTokens,
  schemaFor,
  type Scope,
  type Spec,
  SPECS,
  STEPS_HELP,
  STEPS_KEY,
  storedKnown,
  toValues,
  type Values,
} from './specs';
import { SettingsFrame } from './SettingsFrame';

/** A card of fields. `STEPS_KEY` stands for one steps counter per feature. */
export interface SectionDef {
  id: string;
  title: string;
  description: string;
  keys: readonly string[];
}

const ERROR_TITLE = 'Could not load the settings';

/**
 * One settings page: its sections, plus Other for stored keys no page describes. Only Limits needs
 * the feature list, so the other pages do not wait on it or fail with it.
 */
export function SettingsTab({ sections, other = false }: { sections: readonly SectionDef[]; other?: boolean }) {
  const settings = useSettings();
  const admin = useIsAdmin();
  const withSteps = sections.some((s) => s.keys.includes(STEPS_KEY));
  return (
    <SettingsFrame>
      {withSteps ? (
        <StepsTab sections={sections} other={other} admin={admin} settings={settings} />
      ) : (
        <QueryState query={settings} skeleton="form" errorTitle={ERROR_TITLE}>
          {(saved) => <SettingsEditor saved={saved} features={[]} sections={sections} other={other} admin={admin} />}
        </QueryState>
      )}
    </SettingsFrame>
  );
}

function StepsTab({ settings, ...props }: { sections: readonly SectionDef[]; other: boolean; admin: boolean; settings: ReturnType<typeof useSettings> }) {
  const features = useFeatures();
  return (
    <QueryState queries={[settings, features]} skeleton="form" errorTitle={ERROR_TITLE}>
      {(saved, list) => <SettingsEditor saved={saved} features={list} {...props} />}
    </QueryState>
  );
}

function MemoryNote() {
  const [jobs, mb] = useWatch({ name: ['known.max_concurrent_jobs', 'known.job_memory_mb'] }) as [unknown, unknown];
  if (typeof jobs !== 'number' || typeof mb !== 'number' || jobs < 2) return null;
  return <> When all of them run, they ask Oakestra for {megabytes(jobs * mb)} of memory together.</>;
}

function KnownField({ name, spec }: { name: string; spec: Spec }) {
  const path = `known.${name}`;
  if (spec.kind === 'text') return <TextField name={path} label={spec.label} description={spec.help} mono controlWidth="lg" />;
  if (spec.kind === 'json') return <TextareaField name={path} label={spec.label} description={spec.help} mono rows={4} />;
  if (spec.scale) {
    // The stops do not mark the default, so the help names it.
    const { steps, format, tick } = spec.scale;
    const description = spec.def === undefined ? spec.help : `${spec.help} The default is ${format(spec.def)}.`;
    return <SliderField name={path} label={spec.label} description={description} steps={steps} format={format} tick={tick} />;
  }
  if (spec.presets) {
    // Only the token ceiling has presets, and its default, Automatic, is the first of them.
    return (
      <PresetField
        name={path}
        label={spec.label}
        description={spec.help}
        unit={spec.unit}
        presets={spec.presets}
        parse={spec.kind === 'budget' ? parseTokens : undefined}
        format={(n) => n.toLocaleString('en')}
        placeholder={spec.kind === 'budget' ? '2M' : undefined}
      />
    );
  }
  // The memory note watches both fields, which only works while they share a form.
  const description = name === 'max_concurrent_jobs' ? <>{spec.help}<MemoryNote /></> : spec.help;
  return <DefaultNumberField name={path} label={spec.label} description={description} unit={spec.unit} def={spec.def} />;
}

const humanize = (key: string) => {
  const text = key.replaceAll('_', ' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
};

interface EditorProps {
  saved: Settings;
  features: readonly Feature[];
  sections: readonly SectionDef[];
  other: boolean;
  admin: boolean;
}

function SettingsEditor({ saved, features, sections, other, admin }: EditorProps) {
  const save = useSaveSettings();
  const scope = useMemo<Scope>(() => {
    const keys = sections.flatMap((s) => s.keys);
    return { known: keys.filter((key) => key !== STEPS_KEY), steps: keys.includes(STEPS_KEY), other };
  }, [sections, other]);
  const values = useMemo(() => toValues(saved, features, scope), [saved, features, scope]);
  const schema = useMemo(() => schemaFor(saved, features, scope), [saved, features, scope]);
  const form = useSchemaForm({
    schema,
    values,
    onSubmit: async (next: Values) => {
      const body = changes(next, saved, features, scope);
      if (Object.keys(body).length > 0) await save.mutateAsync(body);
    },
    // The backend names its keys; the form nests them. A tab only sends its own keys, so an error
    // names one of them; anything else goes above the form.
    mapServerField: (path) => {
      if (path === STEPS_KEY) return scope.steps && features[0] ? `steps.${features[0].id}` : undefined;
      if (scope.known.includes(path)) return `known.${path}`;
      return path in values.other ? `other.${path}` : undefined;
    },
  });
  const known = new Set(storedKnown(scope, saved));
  const visible = sections
    .map((section) => ({ ...section, keys: section.keys.filter((key) => (key === STEPS_KEY ? features.length > 0 : known.has(key))) }))
    .filter((section) => section.keys.length > 0);
  const extra = other ? otherKeys(saved) : [];

  if (visible.length === 0 && extra.length === 0) {
    return <EmptyState framed title="Nothing to set here" description="This backend has none of the settings on this page." />;
  }

  return (
    <SettingsForm form={form} errorTitle="Could not save the settings" readOnly={!admin} readOnlyNotice="Only an administrator can change the settings.">
      {visible.map((section) => (
        <FormSection key={section.id} id={section.id} title={section.title} description={section.description}>
          {section.keys.map((key) =>
            key === STEPS_KEY ? (
              features.map((f) => (
                <DefaultNumberField key={f.id} name={`steps.${f.id}`} label={`Steps for ${f.label.toLowerCase()}`} description={STEPS_HELP} unit="steps" def={f.default_max_steps} />
              ))
            ) : (
              <KnownField key={key} name={key} spec={SPECS[key] as Spec} />
            ),
          )}
        </FormSection>
      ))}
      {extra.length > 0 ? (
        <FormSection id="other" title="Other" description="Settings of this backend that no page describes yet. They are saved as entered.">
          {extra.map((key) => <TextField key={key} name={`other.${key}`} label={humanize(key)} mono />)}
        </FormSection>
      ) : null}
    </SettingsForm>
  );
}
