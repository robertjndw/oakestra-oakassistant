import { Button, Input, OptionSelect, Textarea } from '@oakestra/ui';
import { PlusIcon, Trash2Icon, TriangleAlertIcon } from 'lucide-react';

import type { Condition } from '../../api/types';
import { type DataGroup, findData } from '../data';
import { type Check as CheckValue, choiceOf, choicesFor, emptyValue, familyOf, fits, type Kind, kindOf, readCheck, sentence, withField, writeCheck } from './condition-model';
import { ConditionValue } from './condition-value';
import { ReadOnlyValue } from './controls';
import { FieldPicker } from './field-picker';


/** A field check: the field from the tree, an operator that fits its type, then a value that fits too. */
function Check({ check, onChange, readOnly, data }: { check: CheckValue; onChange: (c: Condition) => void; readOnly: boolean; data: readonly DataGroup[] }) {
  const node = check.field === '' ? undefined : findData(data, check.field);
  const family = familyOf(node);
  const current = choiceOf(check);
  const choices = choicesFor(family);
  // What is written stays offered even where it does not fit, so opening a condition never changes it.
  const options = choices.some((c) => c.key === current.key) ? choices : [current, ...choices];
  const misfit = check.field !== '' && node !== undefined && !fits(check, family, node);
  const write = (next: CheckValue) => onChange(writeCheck(next));
  return (
    <div className="oas:flex oas:flex-col oas:gap-1.5">
      <FieldPicker field={check.field} groups={data} readOnly={readOnly} onPick={(path, n) => write(withField(check, path, n))} />
      <OptionSelect
        aria-label="Operator"
        disabled={readOnly}
        value={current.key}
        options={options.map((c) => ({ value: c.key, label: c.words }))}
        onValueChange={(key) => {
          const c = options.find((o) => o.key === key);
          if (!c || c.key === current.key) return;
          // Moving between is and is not keeps what was written; anything else starts from an empty value.
          const keep = c.op === check.op && c.op !== 'exists';
          write({ field: check.field, op: c.op, negated: c.negated, value: keep ? check.value : emptyValue(c.op, family, node) });
        }}
      />
      <ConditionValue check={check} family={family} node={node} readOnly={readOnly} onChange={(v) => write({ ...check, value: v })} />
      {misfit ? (
        <p className="oas:flex oas:items-center oas:gap-1 oas:text-xs oas:text-warning">
          <TriangleAlertIcon aria-hidden className="oas:size-3.5 oas:shrink-0" />
          This comparison does not fit a field of this type; the server will refuse it.
        </p>
      ) : null}
    </div>
  );
}

function convert(value: Condition, kind: Kind): Condition {
  const keep = readCheck(value) || kindOf(value) === 'ask' ? [value] : [];
  const list = value.all ?? value.any ?? keep;
  switch (kind) {
    case 'all':
      return { all: list };
    case 'any':
      return { any: list };
    case 'not':
      return { not: kindOf(value) === 'not' ? (value.not) : (keep[0] ?? { field: '', is: '' }) };
    case 'ask':
      return { ask: '' };
    default:
      return { field: '', is: '' };
  }
}

function Node({
  value,
  onChange,
  onRemove,
  readOnly,
  allowAsk,
  data,
  depth,
}: {
  value: Condition;
  onChange: (c: Condition) => void;
  onRemove?: () => void;
  readOnly: boolean;
  allowAsk: boolean;
  data: readonly DataGroup[];
  depth: number;
}) {
  const check = readCheck(value);
  // A not around one check is shown as the check's negated wording ("is not", "does not exist").
  const kind: Kind | 'check' = check ? 'check' : kindOf(value);
  if (kind === 'unsupported') return <ReadOnlyValue label="Condition" value={value} />;
  const kinds: { value: string; label: string }[] = [
    { value: 'check', label: 'A check' },
    { value: 'all', label: 'All of' },
    { value: 'any', label: 'Any of' },
    { value: 'not', label: 'Not' },
    ...(allowAsk ? [{ value: 'ask', label: 'Ask the model' }] : []),
  ];
  const children = (value.all ?? value.any);
  const key = value.all ? 'all' : 'any';
  const nested = { readOnly, allowAsk, data, depth: depth + 1 };
  return (
    <div role="group" aria-label={`Condition level ${depth + 1}`} className="oas:flex oas:flex-col oas:gap-2 oas:rounded-lg oas:border oas:p-2">
      <div className="oas:flex oas:gap-1">
        <OptionSelect aria-label="Kind" disabled={readOnly} value={kind} options={kinds} onValueChange={(k) => onChange(convert(value, k as Kind))} />
        {onRemove && !readOnly ? (
          <Button type="button" variant="ghost" size="icon" aria-label="Remove this condition" onClick={onRemove}>
            <Trash2Icon aria-hidden />
          </Button>
        ) : null}
      </div>
      {check ? <Check check={check} onChange={onChange} readOnly={readOnly} data={data} /> : null}
      {kind === 'ask' ? (
        <div className="oas:flex oas:flex-col oas:gap-1.5">
          <Textarea aria-label="Question" rows={3} value={value.ask} readOnly={readOnly} onChange={(e) => onChange({ ...value, ask: e.target.value })} />
          <Input
            aria-label="Probability of yes needed (0 to 1)"
            type="number"
            min={0}
            max={1}
            step={0.05}
            placeholder="0.7"
            value={typeof value.threshold === 'number' ? String(value.threshold) : ''}
            readOnly={readOnly}
            onChange={(e) => {
              const { threshold: _drop, ...rest } = value;
              onChange(e.target.value === '' ? rest : { ...rest, threshold: Number(e.target.value) });
            }}
          />
        </div>
      ) : null}
      {kind === 'not' && !check ? <Node {...nested} value={value.not as Condition} onChange={(c) => onChange({ not: c })} /> : null}
      {children ? (
        <>
          {children.map((c, i) => (
            <Node
              key={i}
              {...nested}
              value={c}
              onChange={(next) => onChange({ [key]: children.map((x, j) => (j === i ? next : x)) })}
              onRemove={() => onChange({ [key]: children.filter((_x, j) => j !== i) })}
            />
          ))}
          {readOnly ? null : (
            <div className="oas:flex oas:gap-1.5">
              <Button type="button" variant="outline" size="sm" onClick={() => onChange({ [key]: [...children, { field: '', is: '' }] })}>
                <PlusIcon aria-hidden /> Add a check
              </Button>
              <Button type="button" variant="outline" size="sm" onClick={() => onChange({ [key]: [...children, { all: [] }] })}>
                <PlusIcon aria-hidden /> Add a group
              </Button>
            </div>
          )}
        </>
      ) : null}
    </div>
  );
}

/**
 * Edits a condition: all, any, not, field checks and, where allowed, a question for the model, under
 * a summary that reads it as a sentence. A condition with a shape this does not cover is shown as it is
 * and left alone; one that is shown is written back unchanged until someone edits it.
 */
export function ConditionEditor({
  value,
  onChange,
  readOnly,
  allowAsk = false,
  removable = true,
  data,
  label,
}: {
  value: Condition | undefined;
  onChange: (next: Condition | undefined) => void;
  readOnly: boolean;
  allowAsk?: boolean;
  /** False where the condition is the point of the step (a filter): it can be changed, not taken away. */
  removable?: boolean;
  data: readonly DataGroup[];
  label: string;
}) {
  if (value === undefined) {
    return readOnly ? (
      <p className="oas:text-sm oas:text-muted-foreground">{label}: none.</p>
    ) : (
      <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => onChange({ field: '', is: '' })}>
        <PlusIcon aria-hidden /> Add {label.toLowerCase()}
      </Button>
    );
  }
  return (
    <div role="group" aria-label={label} className="oas:flex oas:flex-col oas:gap-2">
      <p className="oas:text-sm">
        <span className="oas:font-medium">{label}:</span> {sentence(value)}
      </p>
      <Node value={value} onChange={onChange} onRemove={removable ? () => onChange(undefined) : undefined} readOnly={readOnly} allowAsk={allowAsk} data={data} depth={0} />
    </div>
  );
}
