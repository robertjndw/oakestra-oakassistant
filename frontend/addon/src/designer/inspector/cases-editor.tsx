import { Button, Input, OptionSelect, Switch } from '@oakestra/ui';
import { PlusIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';

import type { Cases, Catalog, Match, WorkflowDefinition } from '../../api/types';
import { eventOf, ITEMLESS_SOURCES } from '../catalog';
import { settingsGroup } from '../data';
import { listSteps, stepsBefore } from '../model';
import { ConditionEditor } from './condition-editor';
import { FieldRow, ListRows, UnknownKeys } from './controls';

/** A matcher's if may only look at settings: it decides whether the matcher exists at all. */
export const settingsData = (def: WorkflowDefinition) => {
  const g = settingsGroup(def);
  return g ? [g] : [];
};

const CASE_NAME = /^[a-z][a-z0-9_]*$/;
const KNOWN = ['event', 'command', 'of', 'from', 'early', 'if'];

function withKey<T extends object>(obj: T, key: string, value: unknown): T {
  if (value === undefined) return Object.fromEntries(Object.entries(obj).filter(([k]) => k !== key)) as T;
  return (key in obj ? Object.fromEntries(Object.entries(obj).map(([k, v]) => [k, k === key ? value : v])) : { ...obj, [key]: value }) as T;
}

/** Renames a case where it stands, so the order the author wrote is kept. */
const rename = (cases: Cases, from: string, to: string): Cases => Object.fromEntries(Object.entries(cases).map(([k, v]) => [k === from ? to : k, v]));

interface Context {
  def: WorkflowDefinition;
  catalog: Catalog;
  /** The step the cases belong to: what `of` may name is decided from there. */
  path: string | undefined;
  kind: 'wait' | 'cancel';
  readOnly: boolean;
}

const targetWord = (target: string | undefined) => (target === 'pull' ? 'pull request' : target === 'comment' ? 'comment' : (target ?? 'item'));

function MatcherEditor({ ctx, match, onChange, onRemove, id }: { ctx: Context; match: Match; onChange: (m: Match) => void; onRemove: () => void; id: string }) {
  const { catalog, def, path, kind, readOnly } = ctx;
  const isCommand = match.command !== undefined;
  const event = eventOf(catalog, match.event);
  // Events with no item cannot happen on a run's item; the one the matcher has stays listed so it is never hidden.
  const events = catalog.events.filter((e) => !ITEMLESS_SOURCES.has(e.source ?? '') || e.name === match.event);
  const earlier = path ? stepsBefore(def, path).map((r) => r.id) : listSteps(def).flatMap((v) => (v.step.id ? [v.step.id] : []));
  const ofOptions = match.of && !earlier.includes(match.of) ? [match.of, ...earlier] : earlier;
  const needsOf = event?.watched === true;
  const unknown = Object.keys(match).filter((k) => !KNOWN.includes(k));
  const sender = isCommand || event?.sender === true;
  return (
    <div className="oas:flex oas:flex-col oas:gap-3 oas:rounded-md oas:border oas:p-2" role="group" aria-label={`Matcher ${id}`}>
      <div className="oas:flex oas:items-center oas:gap-1.5">
        <OptionSelect
          aria-label={`${id} kind`}
          disabled={readOnly}
          value={isCommand ? 'command' : 'event'}
          options={[
            { value: 'event', label: 'An event' },
            { value: 'command', label: 'A command' },
          ]}
          onValueChange={(v) => {
            if (v === 'command' && !isCommand) onChange(withKey(withKey(match, 'event', undefined), 'command', 'run'));
            if (v === 'event' && isCommand) onChange(withKey(withKey(match, 'command', undefined), 'early', undefined));
          }}
        />
        {readOnly ? null : (
          <Button type="button" variant="ghost" size="icon" aria-label={`Remove matcher ${id}`} onClick={onRemove}>
            <Trash2Icon aria-hidden />
          </Button>
        )}
      </div>
      {isCommand ? (
        <FieldRow label="Command" htmlFor={`${id}-command`} description="Written as /oak <command> or @handle <command>.">
          <Input id={`${id}-command`} value={match.command ?? ''} readOnly={readOnly} onChange={(e) => onChange({ ...match, command: e.target.value })} />
        </FieldRow>
      ) : (
        <FieldRow label="Event" htmlFor={`${id}-event`} description={event?.description}>
          <OptionSelect
            id={`${id}-event`}
            disabled={readOnly}
            value={match.event ?? ''}
            emptyOption={{ label: 'Choose an event' }}
            options={events.map((e) => ({ value: e.name, label: e.title ?? e.name }))}
            onValueChange={(v) => onChange(withKey(match, 'event', v === '' ? undefined : v))}
          />
        </FieldRow>
      )}
      <FieldRow
        label={needsOf ? `Step to watch` : 'On a step (optional)'}
        htmlFor={`${id}-of`}
        description={needsOf ? `The step whose ${targetWord(event?.target)} to watch. Required for this event.` : 'Leave empty to match on the run\'s own issue or pull request.'}
        error={needsOf && !match.of ? 'Choose the step to watch.' : undefined}
      >
        <OptionSelect
          id={`${id}-of`}
          disabled={readOnly}
          value={match.of ?? ''}
          emptyOption={{ label: needsOf ? 'Choose a step' : 'The run\'s own item' }}
          options={ofOptions.map((v) => ({ value: v, label: v }))}
          onValueChange={(v) => onChange(withKey(match, 'of', v === '' ? undefined : v))}
        />
      </FieldRow>
      {sender ? (
        <FieldRow label="Only from these people" description="Logins. Empty means anyone allowed to cause it.">
          <ListRows label={`${id} login`} value={match.from ?? []} readOnly={readOnly} onChange={(next) => onChange(withKey(match, 'from', next.length === 0 ? undefined : next))} />
        </FieldRow>
      ) : null}
      {isCommand && kind === 'wait' ? (
        <div className="oas:flex oas:items-start oas:gap-2">
          <Switch id={`${id}-early`} checked={match.early === true} disabled={readOnly} onCheckedChange={(on) => onChange(withKey(match, 'early', on ? true : undefined))} />
          <label htmlFor={`${id}-early`} className="oas:text-sm">
            Count a command that came while the run was busy
            <span className="oas:block oas:text-xs oas:text-muted-foreground">Never use this for an approval: it would approve something nobody has seen.</span>
          </label>
        </div>
      ) : null}
      <ConditionEditor label="Only when (settings)" value={match.if} readOnly={readOnly} data={settingsData(def)} onChange={(c) => onChange(withKey(match, 'if', c))} />
      <UnknownKeys keys={unknown} />
    </div>
  );
}

function CaseEditor({ ctx, name, matchers, cases, onCases }: { ctx: Context; name: string; matchers: Match[]; cases: Cases; onCases: (next: Cases) => void }) {
  const [text, setText] = useState(name);
  const [error, setError] = useState<string>();
  const commit = () => {
    if (text === name) return setError(undefined);
    if (!CASE_NAME.test(text)) return setError('Use lowercase letters, digits and underscores, starting with a letter.');
    if (text in cases) return setError('Another case has this name.');
    if (text === 'timeout' && ctx.kind === 'wait') return setError('timeout is the outcome of the wait running out; use another name.');
    setError(undefined);
    onCases(rename(cases, name, text));
  };
  const setMatchers = (next: Match[]) => onCases({ ...cases, [name]: next });
  return (
    <div className="oas:flex oas:flex-col oas:gap-3 oas:rounded-md oas:border oas:bg-muted/30 oas:p-3" role="group" aria-label={`Case ${name}`}>
      <FieldRow label="Outcome name" htmlFor={`case-${name}`} description="The wait's outcome when any matcher below matches." error={error}>
        <div className="oas:flex oas:gap-1.5">
          <Input
            id={`case-${name}`}
            value={text}
            readOnly={ctx.readOnly}
            aria-invalid={error ? true : undefined}
            onChange={(e) => setText(e.target.value)}
            onBlur={commit}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                commit();
              } else if (e.key === 'Escape') {
                e.stopPropagation();
                setText(name);
                setError(undefined);
              }
            }}
          />
          {ctx.readOnly ? null : (
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove case ${name}`} onClick={() => onCases(Object.fromEntries(Object.entries(cases).filter(([k]) => k !== name)))}>
              <Trash2Icon aria-hidden />
            </Button>
          )}
        </div>
      </FieldRow>
      {matchers.length === 0 ? <p className="oas:text-sm oas:text-destructive">List at least one matcher.</p> : null}
      {matchers.map((m, i) => (
        <MatcherEditor key={i} ctx={ctx} id={`${name} ${i + 1}`} match={m} onChange={(next) => setMatchers(matchers.map((x, j) => (j === i ? next : x)))} onRemove={() => setMatchers(matchers.filter((_x, j) => j !== i))} />
      ))}
      {ctx.readOnly ? null : (
        <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => setMatchers([...matchers, { command: 'approve' }])}>
          <PlusIcon aria-hidden /> Add a matcher to {name}
        </Button>
      )}
    </div>
  );
}

/** True when every case holds only matchers the editor can show whole. */
export function casesEditable(cases: unknown): cases is Cases {
  if (typeof cases !== 'object' || cases === null || Array.isArray(cases)) return false;
  return Object.values(cases).every((list) => Array.isArray(list) && list.every((m) => typeof m === 'object' && m !== null && !Array.isArray(m) && !((m as Match).event !== undefined && (m as Match).command !== undefined)));
}

/** Named outcomes, each a list of matchers: the shape of a wait's `for` and of `cancel_on`. */
export function CasesEditor({ label, value, onChange, ...ctx }: Context & { label: string; value: Cases | undefined; onChange: (next: Cases | undefined) => void }) {
  const cases = value ?? {};
  const names = Object.keys(cases);
  const set = (next: Cases) => onChange(Object.keys(next).length === 0 && ctx.kind === 'cancel' ? undefined : next);
  return (
    <div className="oas:flex oas:flex-col oas:gap-2" role="group" aria-label={label}>
      <span className="oas:text-sm oas:font-medium">{label}</span>
      {names.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">{ctx.kind === 'wait' ? 'No case yet. Without one the wait only ends when it times out.' : 'None.'}</p> : null}
      {names.map((name) => (
        <CaseEditor key={name} ctx={ctx} name={name} matchers={cases[name] ?? []} cases={cases} onCases={set} />
      ))}
      {ctx.readOnly ? null : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="oas:self-start"
          onClick={() => {
            let n = names.length + 1;
            while (`case_${n}` in cases) n++;
            set({ ...cases, [ctx.kind === 'wait' && names.length === 0 ? 'approved' : `case_${n}`]: [{ command: 'approve' }] });
          }}
        >
          <PlusIcon aria-hidden /> Add a case
        </Button>
      )}
    </div>
  );
}
