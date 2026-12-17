import { Button, Input, OptionSelect, Switch, Textarea } from '@oakestra/ui';
import { PlusIcon, Trash2Icon } from 'lucide-react';

import type { Condition, Json } from '../../api/types';
import type { Reference } from '../catalog';
import { ReadOnlyValue } from './controls';
import { ValuePicker } from './value-picker';

type Kind = 'check' | 'all' | 'any' | 'not' | 'ask' | 'unsupported';

const OPERATORS = ['is', 'in', 'contains', 'exists', 'gt', 'gte', 'lt', 'lte'] as const;
type Operator = (typeof OPERATORS)[number];
const OPERATOR_WORDS: Record<Operator, string> = { is: 'is', in: 'is one of', contains: 'contains', exists: 'exists', gt: 'is more than', gte: 'is at least', lt: 'is less than', lte: 'is at most' };

const isRecord = (v: unknown): v is Condition => typeof v === 'object' && v !== null && !Array.isArray(v);

/** Which shape a condition has, or `unsupported` when it has keys or a mix the editor would lose. */
export function kindOf(c: unknown): Kind {
  if (!isRecord(c)) return 'unsupported';
  const keys = Object.keys(c);
  const only = (...allowed: string[]) => keys.every((k) => allowed.includes(k));
  if (keys.length === 1 && (keys[0] === 'all' || keys[0] === 'any')) return Array.isArray(c[keys[0]]) ? (keys[0]) : 'unsupported';
  if (keys.length === 1 && keys[0] === 'not') return isRecord(c.not) ? 'not' : 'unsupported';
  if (keys.includes('ask')) return typeof c.ask === 'string' && only('ask', 'threshold') ? 'ask' : 'unsupported';
  const ops = keys.filter((k) => (OPERATORS as readonly string[]).includes(k));
  if (typeof c.field === 'string' && ops.length === 1 && keys.length === 2) return 'check';
  return 'unsupported';
}

/** True when the editor can show every part of the condition. */
export function representable(c: unknown): boolean {
  switch (kindOf(c)) {
    case 'check':
    case 'ask':
      return true;
    case 'not':
      return representable((c as Condition).not);
    case 'all':
    case 'any': {
      const list = ((c as Condition).all ?? (c as Condition).any) as unknown[];
      return list.every(representable);
    }
    default:
      return false;
  }
}

export function parseValue(text: string): Json {
  const t = text.trim();
  if (t === 'true') return true;
  if (t === 'false') return false;
  if (t !== '' && !Number.isNaN(Number(t)) && /^-?\d+(\.\d+)?$/.test(t)) return Number(t);
  return text;
}

const showValue = (v: unknown): string => (typeof v === 'string' ? v : JSON.stringify(v ?? ''));

function operatorOf(c: Condition): Operator {
  return OPERATORS.find((o) => o in c) ?? 'is';
}

function Check({ value, onChange, readOnly, references }: { value: Condition; onChange: (c: Condition) => void; readOnly: boolean; references: readonly Reference[] }) {
  const op = operatorOf(value);
  const operand = value[op as keyof Condition];
  const setOperand = (next: Json) => onChange({ field: value.field, [op]: next });
  return (
    <div className="oas:flex oas:flex-col oas:gap-1.5">
      <div className="oas:flex oas:gap-1">
        <Input aria-label="Field" value={value.field ?? ''} readOnly={readOnly} placeholder="item.state" onChange={(e) => onChange({ ...value, field: e.target.value })} />
        {readOnly ? null : <ValuePicker label="the field" references={references} onPick={(path) => onChange({ ...value, field: path })} />}
      </div>
      <OptionSelect
        aria-label="Operator"
        disabled={readOnly}
        value={op}
        options={OPERATORS.map((o) => ({ value: o, label: OPERATOR_WORDS[o] }))}
        onValueChange={(next) => onChange({ field: value.field, [next]: next === 'in' ? [] : next === 'exists' ? true : next === 'is' || next === 'contains' ? '' : 0 })}
      />
      {op === 'exists' ? (
        <Switch aria-label="Exists" checked={operand === true} disabled={readOnly} onCheckedChange={setOperand} />
      ) : op === 'in' ? (
        <Input
          aria-label="Values, separated by commas"
          value={(Array.isArray(operand) ? operand : []).map(showValue).join(', ')}
          readOnly={readOnly}
          onChange={(e) => setOperand(e.target.value.trim() === '' ? [] : e.target.value.split(',').map((x) => parseValue(x.trim())))}
        />
      ) : op === 'is' || op === 'contains' ? (
        <Input aria-label="Value" value={showValue(operand)} readOnly={readOnly} onChange={(e) => setOperand(parseValue(e.target.value))} />
      ) : (
        <Input aria-label="Value" type="number" value={typeof operand === 'number' ? String(operand) : ''} readOnly={readOnly} onChange={(e) => e.target.value !== '' && setOperand(Number(e.target.value))} />
      )}
    </div>
  );
}

function convert(value: Condition, kind: Kind): Condition {
  const keep = kindOf(value) === 'check' || kindOf(value) === 'ask' ? [value] : [];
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
  references,
  depth,
}: {
  value: Condition;
  onChange: (c: Condition) => void;
  onRemove?: () => void;
  readOnly: boolean;
  allowAsk: boolean;
  references: readonly Reference[];
  depth: number;
}) {
  const kind = kindOf(value);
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
  const nested = { readOnly, allowAsk, references, depth: depth + 1 };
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
      {kind === 'check' ? <Check value={value} onChange={onChange} readOnly={readOnly} references={references} /> : null}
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
      {kind === 'not' ? <Node {...nested} value={value.not as Condition} onChange={(c) => onChange({ not: c })} /> : null}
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
 * Edits a condition: all, any, not, field checks and, where allowed, a question for the model. A
 * condition with a shape this does not cover is shown as it is and left alone.
 */
export function ConditionEditor({
  value,
  onChange,
  readOnly,
  allowAsk = false,
  references,
  label,
}: {
  value: Condition | undefined;
  onChange: (next: Condition | undefined) => void;
  readOnly: boolean;
  allowAsk?: boolean;
  references: readonly Reference[];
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
      <Node value={value} onChange={onChange} onRemove={() => onChange(undefined)} readOnly={readOnly} allowAsk={allowAsk} references={references} depth={0} />
    </div>
  );
}
