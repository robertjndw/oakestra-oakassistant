import { Button, cn, FieldError, Input, OptionSelect, Textarea } from '@oakestra/ui';
import { CheckIcon, PlusIcon, SparklesIcon, Trash2Icon, TriangleAlertIcon } from 'lucide-react';
import { createContext, type ReactNode, useContext, useId, useState } from 'react';

import type { Condition } from '../../api/types';
import { useDesigner } from '../context';
import { type DataGroup, findData, sampleOf } from '../data';
import { sampleText } from '../data-tree';
import { type Check, checkWords, comparisons, familyOf, fits, type Group, groupWords, kindOf, readCheck, readsRun, readGroup, withField, writeCheck, writeGroup } from './condition-model';
import { ConditionValue } from './condition-value';
import { FieldRow, ReadOnlyValue } from './controls';
import { FieldName, FieldPicker, sourceOf } from './field-picker';

const blank = (): Condition => ({ field: '', is: '' });

/** What every row of one editor shares. One row is open at a time, so the rest stays readable as text. */
interface Shared {
  readOnly: boolean;
  allowAsk: boolean;
  data: readonly DataGroup[];
  /** The place of the open row, such as `0.2`: its index in each group on the way to it. */
  open: string | undefined;
  setOpen: (place: string | undefined) => void;
}
const SharedContext = createContext<Shared | undefined>(undefined);
const useShared = (): Shared => useContext(SharedContext)!;

function Warning({ children }: { children: ReactNode }) {
  return (
    <p className="oas:flex oas:items-start oas:gap-1 oas:text-xs oas:text-warning">
      <TriangleAlertIcon aria-hidden className="oas:mt-0.5 oas:size-3.5 oas:shrink-0" />
      <span className="oas:min-w-0 oas:wrap-break-word">{children}</span>
    </p>
  );
}

/** A check as text: "Issue state is open", the values set apart as chips. */
function CheckText({ check }: { check: Check }) {
  const { data } = useShared();
  if (check.field === '') return <span className="oas:text-muted-foreground">Choose a field</span>;
  const { words, values } = checkWords(check);
  return (
    <>
      <FieldName field={check.field} source={sourceOf(data, check.field)} known={findData(data, check.field) !== undefined} /> {words}
      {values.map((v, i) => (
        <span key={i}>
          {' '}
          <span className="oas:rounded-sm oas:bg-muted oas:px-1 oas:py-0.5 oas:font-mono oas:text-xs oas:wrap-break-word">{v}</span>
        </span>
      ))}
    </>
  );
}

function CheckForm({ check, onChange }: { check: Check; onChange: (c: Condition) => void }) {
  const { readOnly, data } = useShared();
  const { samples } = useDesigner();
  const node = check.field === '' ? undefined : findData(data, check.field);
  const family = familyOf(node);
  const { current, list } = comparisons(check, node);
  const sample = check.field === '' ? undefined : sampleText(sampleOf(samples, check.field));
  const write = (next: Check) => onChange(writeCheck(next));
  return (
    <>
      <FieldPicker field={check.field} groups={data} readOnly={readOnly} onPick={(path, n) => write(withField(check, path, n))} />
      {check.field === '' ? null : (
        <>
          <div className="oas:flex oas:flex-wrap oas:gap-1.5 oas:*:min-w-32 oas:*:flex-1">
            <OptionSelect
              aria-label="Comparison"
              disabled={readOnly}
              value={current}
              options={list.map((c) => ({ value: c.key, label: c.words }))}
              onValueChange={(key) => {
                const c = list.find((o) => o.key === key);
                if (c && c.key !== current) write(c.next);
              }}
            />
            <ConditionValue check={check} family={family} node={node} readOnly={readOnly} onChange={(v) => write({ ...check, value: v })} />
          </div>
          {sample === undefined ? null : (
            <p className="oas:truncate oas:text-xs oas:text-muted-foreground">
              Last run: <span className="oas:font-mono">{sample}</span>
            </p>
          )}
        </>
      )}
    </>
  );
}

function AskForm({ ask, negated, onChange }: { ask: Condition; negated: boolean; onChange: (c: Condition) => void }) {
  const { readOnly } = useShared();
  const id = useId();
  const write = (next: Condition, not = negated) => onChange(not ? { not: next } : next);
  return (
    <>
      <FieldRow label="Question" htmlFor={`${id}-q`} description="The model reads the issue or pull request and answers yes or no.">
        <Textarea id={`${id}-q`} rows={3} value={ask.ask} readOnly={readOnly} onChange={(e) => write({ ...ask, ask: e.target.value })} />
      </FieldRow>
      <FieldRow label="True when the answer" htmlFor={`${id}-a`}>
        <OptionSelect
          id={`${id}-a`}
          disabled={readOnly}
          value={negated ? 'no' : 'yes'}
          options={[
            { value: 'yes', label: 'is yes' },
            { value: 'no', label: 'is not yes' },
          ]}
          onValueChange={(v) => write(ask, v === 'no')}
        />
      </FieldRow>
      <FieldRow label="How sure a yes must be" htmlFor={`${id}-t`} description="From 0 to 1.">
        <Input
          id={`${id}-t`}
          type="number"
          min={0}
          max={1}
          step={0.05}
          placeholder="0.7"
          value={typeof ask.threshold === 'number' ? String(ask.threshold) : ''}
          readOnly={readOnly}
          onChange={(e) => {
            const { threshold: _drop, ...rest } = ask;
            write(e.target.value === '' ? rest : { ...rest, threshold: Number(e.target.value) });
          }}
        />
      </FieldRow>
    </>
  );
}

/** One condition as a line of text. A click opens its controls. */
function Row({ place, text, warning, form, onRemove }: { place: string; text: ReactNode; warning?: string; form: ReactNode; onRemove?: () => void }) {
  const { readOnly, open, setOpen } = useShared();
  const shown = open === place && !readOnly;
  const line = 'oas:min-w-0 oas:flex-1 oas:rounded-md oas:px-2.5 oas:py-2 oas:text-left oas:text-sm oas:leading-6 oas:wrap-break-word';
  return (
    <div role="group" aria-label="Condition" className={cn('oas:rounded-md oas:border oas:bg-background', shown && 'oas:border-ring')}>
      <div className="oas:group/row oas:flex oas:items-start">
        {readOnly ? (
          <p className={line}>{text}</p>
        ) : (
          <button type="button" aria-expanded={shown} title={shown ? undefined : 'Edit this condition'} onClick={() => setOpen(shown ? undefined : place)} className={cn(line, 'oas:hover:bg-accent oas:focus-visible:ring-2 oas:focus-visible:ring-ring')}>
            {text}
          </button>
        )}
        {onRemove && !readOnly ? (
          <Button type="button" variant="ghost" size="icon" aria-label="Remove this condition" className={cn('oas:m-0.5 oas:shrink-0 oas:text-muted-foreground', !shown && 'oas:opacity-0 oas:group-focus-within/row:opacity-100 oas:group-hover/row:opacity-100 oas:pointer-coarse:opacity-100')} onClick={onRemove}>
            <Trash2Icon aria-hidden />
          </Button>
        ) : null}
      </div>
      {shown ? (
        <div className="oas:flex oas:flex-col oas:gap-2 oas:border-t oas:p-2.5">
          {form}
          {warning ? <Warning>{warning}</Warning> : null}
          <Button type="button" variant="ghost" size="sm" className="oas:self-end" onClick={() => setOpen(undefined)}>
            <CheckIcon aria-hidden /> Done
          </Button>
        </div>
      ) : warning ? (
        <div className="oas:px-2.5 oas:pb-2">
          <Warning>{warning}</Warning>
        </div>
      ) : null}
    </div>
  );
}

function Item({ value, onChange, onRemove, place, depth }: { value: Condition; onChange: (c: Condition) => void; onRemove?: () => void; place: string; depth: number }) {
  const { data } = useShared();
  const check = readCheck(value);
  if (check) {
    const node = check.field === '' ? undefined : findData(data, check.field);
    const warning =
      check.field === '' ? undefined : !node ? `${check.field} is not available to this step. It is kept as written.` : readsRun(check.value) ? 'A condition cannot compare with a value of the run. Use a fixed value or a setting.' : !fits(check, familyOf(node), node) ? 'This comparison does not fit the field, so the server will refuse it.' : undefined;
    return <Row place={place} text={<CheckText check={check} />} warning={warning} form={<CheckForm check={check} onChange={onChange} />} onRemove={onRemove} />;
  }
  const group = readGroup(value);
  if (group) return <GroupView group={group} onChange={(g) => onChange(writeGroup(g))} onRemove={onRemove} place={place} depth={depth} />;
  const negated = kindOf(value) === 'not';
  const ask = negated ? value.not! : value;
  if (kindOf(ask) === 'ask') {
    const text = (
      <>
        <SparklesIcon aria-hidden className="oas:mr-1 oas:inline oas:size-3.5 oas:text-muted-foreground" />
        <span className="oas:text-muted-foreground">The model {negated ? 'does not answer' : 'answers'} yes to</span> {ask.ask?.trim() ? ask.ask : 'a question you write'}
      </>
    );
    return <Row place={place} text={text} form={<AskForm ask={ask} negated={negated} onChange={onChange} />} onRemove={onRemove} />;
  }
  return <ReadOnlyValue label="Condition" value={value} />;
}

/** Conditions under each other with "and" or "or" between them. A click on the word changes it for the whole group. */
function Items({
  items,
  join,
  onJoin,
  onItems,
  place,
  depth,
  keepLast = false,
}: {
  items: readonly Condition[];
  join: Group['join'];
  onJoin: () => void;
  onItems: (next: Condition[]) => void;
  place: string;
  depth: number;
  /** The last condition cannot be removed. */
  keepLast?: boolean;
}) {
  const { readOnly, allowAsk, setOpen } = useShared();
  const at = (i: number) => (place === '' ? String(i) : `${place}.${i}`);
  const add = (c: Condition, inner = '') => {
    onItems([...items, c]);
    setOpen(at(items.length) + inner);
  };
  const word = join === 'all' ? 'and' : 'or';
  const other = join === 'all' ? 'or' : 'and';
  const wordClass = 'oas:my-1 oas:ml-2.5 oas:rounded-sm oas:px-1.5 oas:text-xs oas:font-medium oas:text-muted-foreground';
  return (
    <div className="oas:flex oas:flex-col oas:items-stretch">
      {items.map((c, i) => (
        <div key={i}>
          {i === 0 ? null : readOnly ? (
            <p className={wordClass}>{word}</p>
          ) : (
            <button type="button" aria-label={`Joined by ${word}. Change to ${other}`} title={`Change to "${other}"`} onClick={onJoin} className={cn(wordClass, 'oas:block oas:border oas:bg-background oas:hover:bg-accent oas:hover:text-foreground oas:focus-visible:ring-2 oas:focus-visible:ring-ring')}>
              {word}
            </button>
          )}
          <Item
            value={c}
            place={at(i)}
            depth={depth}
            onChange={(next) => onItems(items.map((x, j) => (j === i ? next : x)))}
            onRemove={
              keepLast && items.length === 1
                ? undefined
                : () => {
                    // The rows after it move up, so the open place would point at another row.
                    setOpen(undefined);
                    onItems(items.filter((_x, j) => j !== i));
                  }
            }
          />
        </div>
      ))}
      {items.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">{join === 'all' ? 'No conditions, so this is always true.' : 'No conditions, so this is never true.'}</p> : null}
      {readOnly ? null : (
        <div className="oas:mt-1 oas:flex oas:flex-wrap oas:*:h-7 oas:*:gap-1 oas:*:px-2 oas:*:text-xs oas:*:text-muted-foreground">
          <Button type="button" variant="ghost" size="sm" onClick={() => add(blank())}>
            <PlusIcon aria-hidden /> Condition
          </Button>
          {/* A group joined like the one around it would change nothing, so it starts with the other word. */}
          <Button type="button" variant="ghost" size="sm" onClick={() => add({ [join === 'all' ? 'any' : 'all']: [blank()] }, '.0')}>
            <PlusIcon aria-hidden /> Group
          </Button>
          {allowAsk ? (
            <Button type="button" variant="ghost" size="sm" onClick={() => add({ ask: '' })}>
              <PlusIcon aria-hidden /> Question
            </Button>
          ) : null}
        </div>
      )}
    </div>
  );
}

/** A nested group, with a heading such as "At least one of" and a line down its side. */
function GroupView({ group, onChange, onRemove, place, depth, keepLast }: { group: Group; onChange: (g: Group) => void; onRemove?: () => void; place: string; depth: number; keepLast?: boolean }) {
  const { readOnly } = useShared();
  const items = (
    <Items
      items={group.items}
      join={group.join}
      place={place}
      depth={depth + 1}
      keepLast={keepLast}
      onJoin={() => onChange({ ...group, join: group.join === 'all' ? 'any' : 'all' })}
      onItems={(next) => (next.length === 0 && onRemove ? onRemove() : onChange({ ...group, items: next }))}
    />
  );
  // The outermost group needs no heading: the editor's own label is above it.
  if (depth === 0 && !group.negated) return items;
  return (
    <div role="group" aria-label={groupWords(group)} className="oas:border-l-2 oas:pl-3">
      <div className="oas:mb-1 oas:flex oas:min-h-8 oas:items-center oas:gap-1">
        <p className="oas:flex-1 oas:text-sm oas:font-medium">{groupWords(group)}</p>
        {readOnly ? null : (
          <>
            <Button type="button" variant="ghost" size="sm" className="oas:text-muted-foreground" aria-pressed={group.negated} onClick={() => onChange({ ...group, negated: !group.negated })}>
              Negate
            </Button>
            {onRemove ? (
              <Button type="button" variant="ghost" size="icon" aria-label="Remove this group" className="oas:text-muted-foreground" onClick={onRemove}>
                <Trash2Icon aria-hidden />
              </Button>
            ) : null}
          </>
        )}
      </div>
      {items}
    </div>
  );
}

/**
 * Edits a condition. Each check is a line of text that opens its controls on a click, so a long
 * condition stays readable. A shape the editor does not know is shown as it is and cannot be edited.
 * Nothing is rewritten until someone changes it.
 */
export function ConditionEditor({
  value,
  onChange,
  readOnly,
  allowAsk = false,
  removable = true,
  data,
  label,
  addLabel = 'Add a condition',
  headed = true,
  error,
}: {
  value: Condition | undefined;
  onChange: (next: Condition | undefined) => void;
  readOnly: boolean;
  allowAsk?: boolean;
  /** False where the condition is the point of the step (a filter): it can be changed, not taken away. */
  removable?: boolean;
  data: readonly DataGroup[];
  label: string;
  /** The add button's words while there is no condition; the label reads as a heading, not as an action. */
  addLabel?: string;
  /** False where the label is already the heading above. */
  headed?: boolean;
  /** What the server says about the condition. */
  error?: string;
}) {
  const [open, setOpen] = useState<string>();
  // A setting is a constant, not something a run reveals: it can be the value compared with, never the field looked at.
  const fields = data.filter((g) => g.id !== 'settings');
  // A definition written by hand can hold `if: null`, which is no condition either.
  if (value == null) {
    return (
      <>
        {readOnly ? (
          <p className="oas:text-sm oas:text-muted-foreground">{label}: none.</p>
        ) : (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="oas:self-start"
            onClick={() => {
              onChange(blank());
              setOpen('0');
            }}
          >
            <PlusIcon aria-hidden /> {addLabel}
          </Button>
        )}
        {error ? <FieldError>{error}</FieldError> : null}
      </>
    );
  }
  const group = readGroup(value);
  return (
    <SharedContext.Provider value={{ readOnly, allowAsk, data: fields, open, setOpen }}>
      <div role="group" aria-label={label} className="oas:flex oas:flex-col oas:gap-1.5">
        {headed ? <p className="oas:text-sm oas:font-medium">{label}</p> : null}
        {group ? (
          <GroupView group={group} place="" depth={0} keepLast={!removable} onChange={(g) => onChange(writeGroup(g))} onRemove={removable ? () => onChange(undefined) : undefined} />
        ) : (
          // A condition on its own is stored without a group around it until a second one joins it.
          <Items items={[value]} join="all" place="" depth={1} keepLast={!removable} onJoin={() => undefined} onItems={(next) => onChange(next.length === 0 ? undefined : next.length === 1 ? next[0] : { all: next })} />
        )}
        {error ? <FieldError>{error}</FieldError> : null}
      </div>
    </SharedContext.Provider>
  );
}
