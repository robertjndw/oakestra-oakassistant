import { FieldDescription, FieldError, Switch } from '@oakestra/ui';

import { useConnections, useRepositories } from '../../api';
import type { Json, WorkflowDefinition } from '../../api/types';
import { useLabelSource, LabelMultiSelect, LabelSelect } from '../../components/label-picker';
import { fieldSchema, type Setting, setSetting, toForm } from '../../workflows/settings';
import { useDesigner } from '../context';
import { repositoryOf } from '../model';
import { fieldProblem } from '../problems';
import { FieldRow } from './controls';
import { ValueControl } from './settings-editor';

/** The first repository the triggers name, whose labels the label controls offer; undefined while unknown. */
export function useFirstRepository(def: WorkflowDefinition): string | undefined {
  const repositories = useRepositories();
  const connections = useConnections();
  const ref = (def.triggers ?? []).flatMap((t) => repositoryOf(t)?.repositories ?? [])[0];
  return ref === undefined ? undefined : (repositories.data ?? []).find((r) => connections.data?.some((c) => c.id === r.connection_id && `${c.name}:${r.full_name}` === ref))?.id;
}

/** The control for a setting's value, with its help text and any error. */
export function SettingField({ setting, id, label = setting.label, description = setting.help, error }: { setting: Setting; id: string; label?: string; description?: string; error?: string }) {
  const { def, actions, readOnly, problems } = useDesigner();
  const source = useLabelSource();
  const write = (value: Json) => {
    const next = structuredClone(def);
    setSetting(next, setting.name, value);
    actions.change(next, `setting:${setting.name}`);
  };
  // The server checks these bounds on save; checking here shows the error while typing.
  const checked = setting.editable ? fieldSchema(setting).safeParse(toForm(setting)) : undefined;
  const wrong = error ?? (checked && !checked.success ? checked.error.issues[0]?.message : undefined) ?? fieldProblem(problems.general, `settings.${setting.name}`);
  const value = setting.value;
  const text = setting.editable ? description : 'This value cannot be edited here. Change it in the YAML view.';
  if (setting.editable && setting.type === 'boolean') {
    // A switch sits beside its label; under it, the field would stretch it to the panel's width.
    return (
      <div className="oas:flex oas:flex-col oas:gap-1">
        <div className="oas:flex oas:items-center oas:justify-between oas:gap-3">
          <label htmlFor={id} className="oas:text-sm oas:font-medium">
            {label}
          </label>
          <Switch id={id} checked={value === true} disabled={readOnly} onCheckedChange={write} />
        </div>
        {text ? <FieldDescription>{text}</FieldDescription> : null}
        {wrong ? <FieldError>{wrong}</FieldError> : null}
      </div>
    );
  }
  return (
    <FieldRow label={label} htmlFor={id} description={text} error={wrong}>
      {!setting.editable ? (
        <code className="oas:truncate oas:text-xs">{JSON.stringify(value)}</code>
      ) : setting.type === 'label' && !readOnly ? (
        <LabelSelect id={id} value={value as string} onChange={write} source={source} />
      ) : setting.type === 'labels' && !readOnly ? (
        <div role="group" aria-label={label}>
          <LabelMultiSelect value={value as string[]} onChange={write} source={source} max={setting.maxItems} />
        </div>
      ) : (
        <ValueControl label={label} setting={setting} id={id} readOnly={readOnly} onChange={(v) => write(setting.type === 'logins' && Array.isArray(v) ? v.map((x) => (typeof x === 'string' ? x.replace(/^@/, '') : x)) : v)} />
      )}
    </FieldRow>
  );
}
