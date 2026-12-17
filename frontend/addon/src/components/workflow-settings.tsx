import { Alert, AlertDescription, AlertTitle, Button, DisabledReason, FormSection, InlineCode, Input, SettingRow, Textarea, plural } from '@oakestra/ui';
import { NumberField, SelectField, SettingsForm, SwitchField, TextareaField, TextField, useSchemaForm } from '@oakestra/ui/form';
import { PlusIcon, Trash2Icon } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useController, useFieldArray, useFormContext, useFormState, useWatch } from 'react-hook-form';

import { type Workflow, useSaveWorkflow } from '../api';
import {
  applySettings,
  formSchema,
  formValues,
  type MapRow,
  problemFields,
  readSettings,
  sectionsOf,
  type Setting,
  withFieldErrors,
} from '../workflows/settings';
import { LabelMultiSelect, LabelNames, LabelSelect, LabelsRepository, useLabelSource } from './label-picker';
import { problemsOf } from './problem-list';

/** The form field of a setting. */
export const fieldName = (setting: Setting) => `settings.${setting.name}`;

interface Props {
  setting: Setting;
  name: string;
  readOnly: boolean;
}

/** One label of the repository, or none. */
function LabelField({ setting, name, readOnly }: Props) {
  const { control } = useFormContext();
  const { field, fieldState } = useController({ name, control });
  const source = useLabelSource();
  const value = typeof field.value === 'string' ? field.value : '';
  return (
    <SettingRow
      label={setting.label}
      description={setting.help}
      error={fieldState.error?.message}
      dirty={fieldState.isDirty}
      controlWidth="md"
      readOnlyValue={readOnly ? <LabelNames names={value ? [value] : []} /> : undefined}
    >
      {(controlProps) => <LabelSelect {...controlProps} aria-labelledby={`${controlProps.id}-label`} value={value} onChange={field.onChange} onBlur={field.onBlur} source={source} />}
    </SettingRow>
  );
}

/** Several labels of the repository. */
function LabelsField({ setting, name, readOnly }: Props) {
  const { control } = useFormContext();
  const { field, fieldState } = useController({ name, control });
  const source = useLabelSource();
  const value = Array.isArray(field.value) ? (field.value as string[]) : [];
  return (
    <SettingRow
      label={setting.label}
      description={setting.help}
      error={fieldState.error?.message}
      dirty={fieldState.isDirty}
      control="below"
      readOnlyValue={readOnly ? <LabelNames names={value} /> : undefined}
    >
      {() => (
        <div role="group" aria-label={setting.label}>
          <LabelMultiSelect value={value} onChange={field.onChange} source={source} max={setting.maxItems} />
        </div>
      )}
    </SettingRow>
  );
}

/** The name of a row that is one of the repository's labels. */
function LabelName({ name, index, taken, defaultOpen }: { name: string; index: number; taken: readonly string[]; defaultOpen: boolean }) {
  const { control } = useFormContext();
  const { field } = useController({ name, control });
  const source = useLabelSource();
  return (
    <LabelSelect
      value={typeof field.value === 'string' ? field.value : ''}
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

/** Of the built-in settings only this map is keyed by label; another map gets a plain name field. */
const KEYED_BY_LABEL = 'label_instructions';

/** Rows of a name and a text. */
function MapField({ setting, name, readOnly }: Props) {
  const { register, control } = useFormContext();
  const { fields, append, remove } = useFieldArray({ name, control });
  const { errors } = useFormState({ control, name });
  const rows = (useWatch({ control, name }) ?? []) as MapRow[];
  const byLabel = setting.name === KEYED_BY_LABEL;
  const noun = byLabel ? 'label' : 'row';
  // The row that was just added opens its list, so adding a label takes one click.
  const [added, setAdded] = useState(false);
  const most = setting.maxItems ?? 100;
  const full = fields.length >= most;
  const error = (errors as { root?: { message?: string }; message?: string } | undefined)?.root?.message ?? (errors as { message?: string } | undefined)?.message;
  const rowError = (i: number) => (errors as unknown as Record<number, { name?: { message?: string }; text?: { message?: string } }> | undefined)?.[i];
  return (
    <SettingRow
      label={setting.label}
      description={setting.help}
      error={error}
      control="below"
      readOnlyValue={readOnly ? (fields.length > 0 ? plural(fields.length, noun) : '-') : undefined}
    >
      {(controlProps) => (
        <div role="group" aria-label={setting.label} id={controlProps.id} className="oas:flex oas:flex-col oas:gap-2">
          {fields.map((field, i) => (
            <div key={field.id} className="oas:flex oas:items-start oas:gap-2">
              <div className="oas:grid oas:min-w-0 oas:flex-1 oas:gap-2 oas:sm:grid-cols-[14rem_1fr]">
                <div className="oas:space-y-1">
                  {byLabel ? (
                    <LabelName
                      name={`${name}.${i}.name`}
                      index={i}
                      taken={rows.filter((_, at) => at !== i).map((r) => r?.name ?? '').filter(Boolean)}
                      defaultOpen={added && i === fields.length - 1 && !rows[i]?.name}
                    />
                  ) : (
                    <Input aria-label={`Name of ${noun} ${i + 1}`} placeholder="Name" maxLength={100} {...register(`${name}.${i}.name`)} />
                  )}
                  {rowError(i)?.name?.message ? <p className="oas:text-sm oas:text-destructive">{rowError(i)?.name?.message}</p> : null}
                </div>
                <div className="oas:space-y-1">
                  <Textarea
                    aria-label={byLabel ? `Instruction for label ${i + 1}` : `Text of ${noun} ${i + 1}`}
                    rows={2}
                    maxLength={setting.maxLength}
                    placeholder={byLabel ? 'When this label applies' : 'Text'}
                    {...register(`${name}.${i}.text`)}
                  />
                  {rowError(i)?.text?.message ? <p className="oas:text-sm oas:text-destructive">{rowError(i)?.text?.message}</p> : null}
                </div>
              </div>
              <Button type="button" variant="ghost" size="icon-sm" aria-label={`Remove ${noun} ${i + 1}`} onClick={() => remove(i)}>
                <Trash2Icon aria-hidden />
              </Button>
            </div>
          ))}
          <div>
            <DisabledReason reason={full ? `At most ${plural(most, noun)}.` : undefined}>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={full}
                onClick={() => {
                  append({ name: '', text: '' }, { shouldFocus: false });
                  setAdded(true);
                }}
              >
                <PlusIcon aria-hidden /> Add {noun}
              </Button>
            </DisabledReason>
          </div>
        </div>
      )}
    </SettingRow>
  );
}

/** A setting this page cannot edit: of a type it does not know, or with a value its type does not fit. */
function NotEditable({ setting }: { setting: Setting }) {
  const shown = JSON.stringify(setting.value) ?? '';
  return (
    <SettingRow label={setting.label} description={`${setting.help}${setting.help ? ' ' : ''}It cannot be edited here. Change it in the Definition tab.`} controlWidth="md">
      {() => <InlineCode className="oas:max-w-full oas:truncate">{shown.length > 60 ? `${shown.slice(0, 60)}...` : shown}</InlineCode>}
    </SettingRow>
  );
}

function SettingField({ setting, readOnly }: { setting: Setting; readOnly: boolean }) {
  const name = fieldName(setting);
  const props = { name, label: setting.label, description: setting.help };
  if (!setting.editable) return <NotEditable setting={setting} />;
  switch (setting.type) {
    case 'boolean':
      return <SwitchField {...props} />;
    case 'number':
      return <NumberField {...props} min={setting.min} max={setting.max} step="any" />;
    case 'integer':
      return <NumberField {...props} min={setting.min} max={setting.max} step={1} />;
    case 'text':
      return <TextField {...props} maxLength={setting.maxLength} controlWidth="lg" />;
    case 'longtext':
      return <TextareaField {...props} rows={4} maxLength={setting.maxLength} />;
    case 'choice': {
      const current = typeof setting.value === 'string' ? setting.value : '';
      const options = setting.options.some((o) => o.value === current) || !current ? setting.options : [...setting.options, { value: current, label: current }];
      return <SelectField {...props} options={options} />;
    }
    case 'label':
      return <LabelField setting={setting} name={name} readOnly={readOnly} />;
    case 'labels':
      return <LabelsField setting={setting} name={name} readOnly={readOnly} />;
    case 'list':
      return <TextareaField {...props} rows={3} mono placeholder="One per line" />;
    case 'logins':
      return <TextareaField {...props} rows={3} mono placeholder="One login per line" />;
    case 'map':
      return <MapField setting={setting} name={name} readOnly={readOnly} />;
    default:
      return <NotEditable setting={setting} />;
  }
}

const slug = (title: string) => title.toLowerCase().replaceAll(/[^a-z0-9]+/g, '-').replaceAll(/^-|-$/g, '');

/**
 * The form of a workflow's settings: in the order of the block, in sections by group. It needs a
 * form whose `settings` values come from `formValues`. Label pickers offer the labels of
 * `repositoryId`.
 */
export function SettingFields({ settings, repositoryId, readOnly = false }: { settings: readonly Setting[]; repositoryId?: string; readOnly?: boolean }) {
  return (
    // Read-only views show names only: the labels are read from the forge for admins.
    <LabelsRepository value={readOnly ? undefined : repositoryId}>
      {sectionsOf(settings).map((section) => (
        <FormSection key={section.title} id={`workflow-settings-${slug(section.title) || 'settings'}`} title={section.title}>
          {section.settings.map((setting) => (
            <SettingField key={setting.name} setting={setting} readOnly={readOnly} />
          ))}
        </FormSection>
      ))}
    </LabelsRepository>
  );
}

function DirtyWatcher({ onDirty }: { onDirty: (dirty: boolean) => void }) {
  const { isDirty } = useFormState();
  useEffect(() => onDirty(isDirty), [isDirty, onDirty]);
  return null;
}

/**
 * The settings of a workflow as a form. Saving sends the whole definition with the changed values
 * only, as the next version of the version the form was read at.
 */
export function WorkflowSettings({ workflow, repositoryId, admin, onDirty, onSaved }: { workflow: Workflow; repositoryId?: string; admin: boolean; onDirty: (dirty: boolean) => void; onSaved?: (saved: Workflow) => void }) {
  const save = useSaveWorkflow();
  const settings = useMemo(() => readSettings(workflow.definition), [workflow.definition]);
  const values = useMemo(() => ({ settings: formValues(settings) }), [settings]);
  const schema = useMemo(() => formSchema(settings), [settings]);
  const fields = useMemo(() => new Set(settings.filter((s) => s.editable).map((s) => s.name)), [settings]);
  const form = useSchemaForm({
    schema,
    values,
    onSubmit: async (next) => {
      try {
        const saved = await save.mutateAsync({ id: workflow.id, base_version: workflow.version, definition: applySettings(workflow.definition, next.settings) });
        onSaved?.(saved);
      } catch (error) {
        const problems = problemsOf(error);
        throw problems.length > 0 ? withFieldErrors(error, problemFields(problems, fields)) : error;
      }
    },
  });

  if (settings.length === 0) {
    return (
      <Alert variant="info">
        <AlertTitle>This workflow has no settings</AlertTitle>
        <AlertDescription>
          Declare options in a <InlineCode>settings</InlineCode> block in the Definition tab, and use them in steps as <InlineCode>{'{{ settings.name }}'}</InlineCode>.
        </AlertDescription>
      </Alert>
    );
  }
  return (
    <SettingsForm form={form} errorTitle="Could not save the workflow" readOnly={!admin} readOnlyNotice="Only an administrator can change this workflow.">
      <DirtyWatcher onDirty={onDirty} />
      <SettingFields settings={settings} repositoryId={repositoryId} readOnly={!admin} />
    </SettingsForm>
  );
}
