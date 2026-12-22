import { Alert, AlertDescription, Button, Field, FieldDescription, FieldError, FieldLabel, InlineCode, Input, OptionSelect } from '@oakestra/ui';
import { PlusIcon, Trash2Icon } from 'lucide-react';
import { type ChangeEvent, type KeyboardEvent, type ReactNode, useState } from 'react';

import type { Json } from '../../api/types';
import type { Placed } from '../problems';

export function FieldRow({ label, htmlFor, labelId, description, error, children, action }: { label: string; htmlFor?: string; /** For a control that is named with aria-labelledby rather than a for attribute. */ labelId?: string; description?: string; error?: string; children: ReactNode; action?: ReactNode }) {
  return (
    <Field className="oas:gap-1.5">
      <div className="oas:flex oas:items-center oas:justify-between oas:gap-2">
        <FieldLabel id={labelId} htmlFor={htmlFor}>
          {label}
        </FieldLabel>
        {action}
      </div>
      {children}
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      {error ? <FieldError>{error}</FieldError> : null}
    </Field>
  );
}

/**
 * The text of a name that others refer to. Renaming rewrites those references, so it happens once the name is
 * finished (blur or Enter), not per keystroke; Escape puts the current name back. `rename` returns why it refused.
 */
export function useNameDraft(current: string, rename: (text: string) => string | undefined) {
  const [text, setText] = useState(current);
  const [error, setError] = useState<string>();
  // Undo or the YAML can change the name under the field; then it shows the new one.
  const [seen, setSeen] = useState(current);
  if (current !== seen) {
    setSeen(current);
    setText(current);
    setError(undefined);
  }
  const commit = () => setError(text === current ? undefined : rename(text));
  return {
    error,
    field: {
      value: text,
      'aria-invalid': error ? true : undefined,
      onChange: (e: ChangeEvent<HTMLInputElement>) => setText(e.target.value),
      onBlur: commit,
      onKeyDown: (e: KeyboardEvent) => {
        if (e.key === 'Enter') {
          e.preventDefault();
          commit();
        } else if (e.key === 'Escape') {
          setText(current);
          setError(undefined);
        }
      },
    },
  };
}

/** The problems about a node as a whole; those of one field show at the field. */
export function NodeProblems({ placed }: { placed: readonly Placed[] | undefined }) {
  return (placed ?? [])
    .filter((p) => p.field === '')
    .map((p, i) => (
      <Alert key={i} variant="destructive">
        <AlertDescription>{p.message}</AlertDescription>
      </Alert>
    ));
}

/** What a form cannot show: the value as it is, with the way out. Nothing here changes it. */
export function ReadOnlyValue({ label, value, why = 'This cannot be edited here. Change it in the YAML view.' }: { label: string; value: unknown; why?: string }) {
  return (
    <div className="oas:flex oas:flex-col oas:gap-1" role="group" aria-label={label}>
      <span className="oas:text-sm oas:font-medium">{label}</span>
      <pre className="oas:max-h-40 oas:overflow-auto oas:rounded-md oas:bg-muted oas:p-2 oas:text-xs">{JSON.stringify(value, null, 2)}</pre>
      <span className="oas:text-xs oas:text-muted-foreground">{why}</span>
    </div>
  );
}

export function isScalar(v: unknown): v is string | number | boolean {
  return typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean';
}

/** Rows of one text each, for a list of strings. */
export function ListRows({ label, value, onChange, max, readOnly }: { label: string; value: string[]; onChange: (next: string[]) => void; max?: number; readOnly: boolean }) {
  return (
    <div role="group" aria-label={label} className="oas:flex oas:flex-col oas:gap-1.5">
      {value.map((v, i) => (
        <div key={i} className="oas:flex oas:gap-1.5">
          <Input aria-label={`${label} ${i + 1}`} value={v} readOnly={readOnly} onChange={(e) => onChange(value.map((x, j) => (j === i ? e.target.value : x)))} />
          {readOnly ? null : (
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove ${label} ${i + 1}`} onClick={() => onChange(value.filter((_x, j) => j !== i))}>
              <Trash2Icon aria-hidden />
            </Button>
          )}
        </div>
      ))}
      {readOnly || (max !== undefined && value.length >= max) ? null : (
        <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => onChange([...value, ''])}>
          <PlusIcon aria-hidden /> Add
        </Button>
      )}
    </div>
  );
}

/** Rows of a name and a value, in the order they were written. `types` makes the value a choice. */
export function MapRows({
  label,
  value,
  onChange,
  readOnly,
  types,
  max,
}: {
  label: string;
  value: Record<string, Json>;
  onChange: (next: Record<string, Json>) => void;
  readOnly: boolean;
  /** When given, each value is one of these. */
  types?: readonly string[];
  max?: number;
}) {
  const rows = Object.entries(value);
  const rebuild = (index: number, name: string, v: Json) => Object.fromEntries(rows.map(([k, x], i) => (i === index ? [name, v] : [k, x])));
  return (
    <div role="group" aria-label={label} className="oas:flex oas:flex-col oas:gap-1.5">
      {rows.map(([k, v], i) => (
        <div key={i} className="oas:flex oas:gap-1.5">
          <Input aria-label={`${label} name ${i + 1}`} value={k} readOnly={readOnly} className="oas:flex-1" onChange={(e) => onChange(rebuild(i, e.target.value, v))} />
          {types ? (
            <OptionSelect
              aria-label={`${label} type ${i + 1}`}
              disabled={readOnly}
              value={typeof v === 'string' ? v : ''}
              options={(typeof v === 'string' && !types.includes(v) ? [v, ...types] : types).map((t) => ({ value: t, label: t }))}
              onValueChange={(t) => onChange(rebuild(i, k, t))}
              className="oas:w-36"
            />
          ) : (
            <Input aria-label={`${label} value ${i + 1}`} value={typeof v === 'string' ? v : JSON.stringify(v)} readOnly={readOnly || typeof v !== 'string'} className="oas:flex-1" onChange={(e) => onChange(rebuild(i, k, e.target.value))} />
          )}
          {readOnly ? null : (
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove ${label} ${i + 1}`} onClick={() => onChange(Object.fromEntries(rows.filter((_r, j) => j !== i)))}>
              <Trash2Icon aria-hidden />
            </Button>
          )}
        </div>
      ))}
      {readOnly || (max !== undefined && rows.length >= max) ? null : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="oas:self-start"
          onClick={() => {
            let n = rows.length + 1;
            while (`field_${n}` in value) n++;
            onChange({ ...value, [`field_${n}`]: types ? (types[0] ?? '') : '' });
          }}
        >
          <PlusIcon aria-hidden /> Add
        </Button>
      )}
    </div>
  );
}

/** Where on the YAML view to look for what a form leaves out. */
export function UnknownKeys({ keys }: { keys: string[] }) {
  if (keys.length === 0) return null;
  return (
    <p className="oas:text-xs oas:text-muted-foreground">
      Also has <InlineCode>{keys.join(', ')}</InlineCode>, which this form does not edit. It is kept as it is; change it in the YAML view.
    </p>
  );
}
