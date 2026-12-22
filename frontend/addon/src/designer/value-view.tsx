import { Collapsible, CollapsibleContent, CollapsibleTrigger, CopyButton } from '@oakestra/ui';
import { ChevronRightIcon } from 'lucide-react';

import type { RunStep } from '../api/types';

/** Deeper objects are shown as JSON, or the indentation would use up the narrow panel. */
const MAX_DEPTH = 3;
/** Longer strings go in a block below their name. */
const INLINE_CHARS = 48;

type Scalar = string | number | boolean | null;

const isScalar = (v: unknown): v is Scalar => v === null || typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean';
const isLong = (v: string) => v.length > INLINE_CHARS || v.includes('\n');
const isBlock = (v: unknown) => (typeof v === 'string' ? isLong(v) : !isScalar(v) && v !== undefined);

const muted = (text: string) => <span className="oas:text-xs oas:text-muted-foreground">{text}</span>;

function TextBlock({ text, label }: { text: string; label: string }) {
  return (
    <div className="oas:relative oas:rounded-md oas:border oas:bg-muted/40">
      <pre className="oas:max-h-72 oas:overflow-auto oas:p-2 oas:pr-8 oas:font-mono oas:text-xs oas:break-words oas:whitespace-pre-wrap">{text}</pre>
      <CopyButton value={text} label={`Copy ${label}`} size="icon-xs" className="oas:absolute oas:top-1 oas:right-1" />
    </div>
  );
}

/** Values can hold text from a model or a webhook, so never render them as HTML or markdown. */
export function ValueView({ value, label, depth = 0 }: { value: unknown; label: string; depth?: number }) {
  if (value === undefined) return muted('nothing');
  if (typeof value === 'string') {
    if (value === '') return muted('empty');
    return isLong(value) ? <TextBlock text={value} label={label} /> : <span className="oas:font-mono oas:text-xs oas:break-all">{value}</span>;
  }
  if (isScalar(value)) return <span className="oas:font-mono oas:text-xs">{value === null ? 'null' : String(value)}</span>;
  if (typeof value !== 'object') return muted(typeof value);
  if (depth >= MAX_DEPTH) return <TextBlock text={JSON.stringify(value, null, 2)} label={label} />;
  if (Array.isArray(value)) {
    const list: unknown[] = value;
    if (list.length === 0) return muted('empty list');
    const line = list.every((v) => isScalar(v) && v !== null) ? list.map((v) => String(v as Scalar)).join(', ') : undefined;
    if (line !== undefined && !isLong(line)) return <span className="oas:font-mono oas:text-xs oas:break-all">{line}</span>;
    return (
      <ol className="oas:flex oas:flex-col oas:gap-1 oas:border-l oas:pl-2">
        {list.map((v, i) => (
          <li key={i} className="oas:flex oas:min-w-0 oas:gap-1.5">
            <span className="oas:shrink-0 oas:font-mono oas:text-xs oas:text-muted-foreground">{i + 1}.</span>
            <div className="oas:min-w-0 oas:flex-1">
              <ValueView value={v} label={`${label} ${i + 1}`} depth={depth + 1} />
            </div>
          </li>
        ))}
      </ol>
    );
  }
  const entries = Object.entries(value);
  if (entries.length === 0) return muted('empty');
  return <Fields entries={entries} label={label} depth={depth + 1} nested />;
}

function Fields({ entries, label, depth, nested = false }: { entries: [string, unknown][]; label: string; depth: number; nested?: boolean }) {
  return (
    <dl className={`oas:flex oas:flex-col oas:gap-1.5 ${nested ? 'oas:border-l oas:pl-2' : ''}`}>
      {entries.map(([name, v]) => (
        <div key={name} className={isBlock(v) ? 'oas:flex oas:min-w-0 oas:flex-col oas:gap-1' : 'oas:flex oas:min-w-0 oas:items-baseline oas:gap-2'}>
          <dt className="oas:shrink-0 oas:font-mono oas:text-xs oas:text-muted-foreground">{name}</dt>
          <dd className="oas:min-w-0">
            <ValueView value={v} label={`${label}.${name}`} depth={depth} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

export function ValueFields({ values, label }: { values: Record<string, unknown>; label: string }) {
  return <Fields entries={Object.entries(values)} label={label} depth={0} />;
}

type SectionKey = 'inputs' | 'outputs' | 'event';

interface Section {
  key: SectionKey;
  title: string;
  values?: Record<string, unknown>;
  note?: string;
}

type DataRow = Pick<RunStep, 'inputs' | 'outputs' | 'event'>;

export function stepSections(row: DataRow): Section[] {
  const out: Section[] = [];
  const inputs = row.inputs ?? {};
  // The engine stores {"truncated": true} in place of inputs over its size limit.
  if (inputs.truncated === true && Object.keys(inputs).length === 1) out.push({ key: 'inputs', title: 'Inputs', note: 'Too large to store.' });
  else if (Object.keys(inputs).length > 0) out.push({ key: 'inputs', title: 'Inputs', values: inputs });
  if (Object.keys(row.outputs ?? {}).length > 0) out.push({ key: 'outputs', title: 'Outputs', values: row.outputs });
  if (row.event && Object.keys(row.event).length > 0) out.push({ key: 'event', title: 'Event', values: row.event });
  return out;
}

/** A step's inputs, outputs and event in foldable sections. `open` lists the ones that start unfolded. */
export function StepData({ row, name, open = [] }: { row: DataRow; name: string; open?: readonly SectionKey[] }) {
  const sections = stepSections(row);
  if (sections.length === 0) return null;
  return (
    <div className="oas:flex oas:flex-col oas:gap-1" role="group" aria-label={`Data of ${name}`}>
      {sections.map((s) => (
        <Collapsible key={s.key} defaultOpen={open.includes(s.key)} className="oas:rounded-md oas:border">
          <CollapsibleTrigger className="oas:group oas:flex oas:w-full oas:items-center oas:gap-1 oas:px-2 oas:py-1.5 oas:text-sm">
            <ChevronRightIcon className="oas:size-4 oas:transition-transform oas:group-data-[state=open]:rotate-90" aria-hidden />
            <span>{s.title}</span>
            {s.values ? <span className="oas:text-xs oas:text-muted-foreground">({Object.keys(s.values).length})</span> : null}
            <span className="oas:sr-only"> of {name}</span>
          </CollapsibleTrigger>
          <CollapsibleContent className="oas:border-t oas:p-2">
            {s.values ? <ValueFields values={s.values} label={s.key} /> : <p className="oas:text-xs oas:text-muted-foreground">{s.note}</p>}
          </CollapsibleContent>
        </Collapsible>
      ))}
    </div>
  );
}
