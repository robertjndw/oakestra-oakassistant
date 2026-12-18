import { CheckboxGroup, Input, OptionSelect } from '@oakestra/ui';
import { useId } from 'react';

import { useRepositoryLabels } from '../../api';
import type { Json } from '../../api/types';
import { useFirstRepository } from '../../components/label-picker';
import { useDesigner } from '../context';
import type { DataNode } from '../data';
import type { Check, Family } from './condition-model';
import { ListRows } from './controls';

/** The labels of the first repository the triggers name, as suggestions; empty while unknown. */
function useTriggerLabels(enabled: boolean): string[] {
  const { def } = useDesigner();
  const repository = useFirstRepository(def);
  const labels = useRepositoryLabels(repository, enabled && repository !== undefined);
  return (labels.data ?? []).map((l) => l.name);
}

const BOOLEAN = ['true', 'false'].map((v) => ({ value: v, label: v }));

/**
 * The value a check compares with, as a control that fits the field's type: true or false, a choice of
 * the field's values, a number or text. What is written keeps the field's JSON type, so text that
 * reads "7" stays text. A template stays text whatever the type.
 */
export function ConditionValue({ check, family, node, readOnly, onChange }: { check: Check; family: Family; node: DataNode | undefined; readOnly: boolean; onChange: (v: Json) => void }) {
  const listId = useId();
  const labels = useTriggerLabels(check.field === 'item.labels' && !readOnly);
  const { op, value } = check;
  // Where the field is yes or no the comparison already says which.
  if (op === 'exists' || (family === 'boolean' && op === 'is' && typeof value === 'boolean')) return null;
  const templated = typeof value === 'string' && value.includes('{{');
  const enumValues = node?.enum ?? [];
  // A field of type any takes what it was given; anything else takes its own type.
  const kind: Family = family === 'any' ? (typeof value === 'number' ? 'number' : typeof value === 'boolean' ? 'boolean' : 'text') : family;

  if (op === 'in') {
    const list = Array.isArray(value) ? value : [];
    if (kind === 'enum' && list.every((v) => typeof v === 'string')) {
      const options = [...enumValues, ...list.filter((v) => !enumValues.includes(v))].map((v) => ({ value: v, label: v }));
      return <CheckboxGroup legend="Values" options={options} value={list} disabled={readOnly} onChange={(next) => onChange(next)} />;
    }
    const numeric = kind === 'number';
    return (
      <ListRows
        label="Value"
        value={list.map((v) => (typeof v === 'string' ? v : JSON.stringify(v)))}
        readOnly={readOnly}
        onChange={(next) => onChange(next.map((x) => (numeric && x.trim() !== '' && !Number.isNaN(Number(x)) ? Number(x) : x)))}
      />
    );
  }
  if (!templated && kind === 'boolean') {
    return <OptionSelect aria-label="Value" disabled={readOnly} value={typeof value === 'boolean' ? String(value) : ''} options={BOOLEAN} placeholder="Choose" onValueChange={(v) => onChange(v === 'true')} />;
  }
  if (!templated && kind === 'enum') {
    const options = [...enumValues, ...(typeof value === 'string' && value !== '' && !enumValues.includes(value) ? [value] : [])].map((v) => ({ value: v, label: v }));
    return <OptionSelect aria-label="Value" disabled={readOnly} value={typeof value === 'string' ? value : ''} options={options} placeholder="Choose" onValueChange={(v) => onChange(v)} />;
  }
  if (!templated && (kind === 'number' || op === 'gt' || op === 'gte' || op === 'lt' || op === 'lte')) {
    return (
      <Input
        aria-label="Value"
        type="number"
        value={typeof value === 'number' ? String(value) : ''}
        readOnly={readOnly}
        onChange={(e) => {
          if (e.target.value !== '' && !Number.isNaN(Number(e.target.value))) onChange(Number(e.target.value));
        }}
      />
    );
  }
  return (
    <>
      <Input aria-label="Value" value={typeof value === 'string' ? value : JSON.stringify(value ?? '')} readOnly={readOnly} list={labels.length > 0 ? listId : undefined} onChange={(e) => onChange(e.target.value)} />
      {labels.length > 0 ? (
        <datalist id={listId}>
          {labels.map((l) => (
            <option key={l} value={l} />
          ))}
        </datalist>
      ) : null}
    </>
  );
}
