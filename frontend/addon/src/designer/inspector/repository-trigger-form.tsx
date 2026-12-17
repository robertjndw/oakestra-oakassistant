import { Alert, AlertDescription, Button, Checkbox, Collapsible, CollapsibleContent, CollapsibleTrigger, Input, OptionSelect } from '@oakestra/ui';
import { ChevronRightIcon, PlusIcon, Trash2Icon } from 'lucide-react';
import { type ReactNode, useId, useState } from 'react';

import type { CatalogEvent, Condition, Match, RepositoryTrigger, Trigger } from '../../api/types';
import { eventOf, matchWords, repositoryEventGroups } from '../catalog';
import { useDesigner } from '../context';
import { triggerData } from '../data';
import { DataPanel, InspectorTabs } from './data-tabs';
import { removeTrigger, repositoryOf, updateRepository, updateTrigger } from '../model';
import { fieldProblem, type Placed } from '../problems';
import { settingsData } from './cases-editor';
import { ConditionEditor } from './condition-editor';
import { FieldRow, ListRows, UnknownKeys } from './controls';
import { RepositoryPicker } from './repository-picker';
import { withKey } from './trigger-form';

const TRIGGER_KEYS = ['id', 'if', 'repository'];
const REPOSITORY_KEYS = ['repositories', 'events'];
const MATCH_KEYS = ['event', 'command', 'on', 'from', 'once_per', 'if'];

const ON_WORDS: Record<string, string> = { issue: 'issues only', pull: 'pull requests only' };
const ONCE_WORDS: Record<string, string> = { item: 'one run per issue or pull request', head: 'one run per new commit', event: 'a run for every event' };

/** What a matcher's options say, in a few words, so they can stay folded. Empty when none is set. */
export function optionsSummary(m: Match): string {
  const parts: string[] = [];
  if (m.on) parts.push(ON_WORDS[m.on] ?? `on ${m.on}`);
  if (m.from?.length) parts.push(`only from ${m.from.join(', ')}`);
  if (m.once_per) parts.push(ONCE_WORDS[m.once_per] ?? `one run per ${m.once_per}`);
  if (m.if) parts.push('only when a condition holds');
  return parts.join('; ');
}

const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

/** A fold with a button that says what is inside it while it is closed. */
function Fold({ label, summary, open, onOpenChange, children }: { label: string; summary: string; open: boolean; onOpenChange: (open: boolean) => void; children: ReactNode }) {
  return (
    <Collapsible open={open} onOpenChange={onOpenChange}>
      <CollapsibleTrigger asChild>
        <Button type="button" variant="ghost" size="xs" className="oas:h-auto oas:max-w-full oas:justify-start oas:gap-1 oas:px-1 oas:py-0.5 oas:text-left oas:font-normal oas:text-muted-foreground">
          <ChevronRightIcon aria-hidden className={`oas:shrink-0 oas:transition-transform ${open ? 'oas:rotate-90' : ''}`} />
          <span className="oas:sr-only">{label}</span>
          <span aria-hidden className="oas:shrink-0">
            Options
          </span>
          {summary ? <span className="oas:min-w-0 oas:truncate">: {summary}</span> : null}
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent className="oas:mt-2 oas:flex oas:flex-col oas:gap-3 oas:border-l oas:pl-3">{children}</CollapsibleContent>
    </Collapsible>
  );
}

interface MatchProps {
  match: Match;
  /** Its index in `repository.events`, which is where its problems point. */
  index: number;
  event: CatalogEvent | undefined;
  idPrefix: string;
  placed: readonly Placed[] | undefined;
  readOnly: boolean;
  onChange: (next: Match, edit?: string) => void;
}

/** On, from, once per and only when of one event or command, folded until opened or until a problem is inside. */
function MatchOptions({ match, index, event, idPrefix, placed, readOnly, onChange }: MatchProps) {
  const { def, catalog } = useDesigner();
  const at = `repository.events[${index}]`;
  const error = (field: string) => fieldProblem(placed, `${at}.${field}`);
  const inside = ['on', 'from', 'once_per', 'if'].some((f) => error(f) !== undefined);
  const [opened, setOpened] = useState<boolean>();
  const isCommand = match.command !== undefined;
  const set = (key: string, value: unknown, edit?: string) => onChange(withKey(match, key, value), edit);
  const unknown = Object.keys(match).filter((k) => !MATCH_KEYS.includes(k));
  return (
    <Fold label={`Options for ${matchWords(catalog, match)}`} summary={optionsSummary(match)} open={opened ?? inside} onOpenChange={setOpened}>
        {isCommand || event?.item === 'any' ? (
          <FieldRow label="On" htmlFor={`${idPrefix}-on`} error={error('on')}>
            <OptionSelect
              id={`${idPrefix}-on`}
              disabled={readOnly}
              value={match.on ?? ''}
              emptyOption={{ label: 'Issues and pull requests' }}
              options={[
                { value: 'issue', label: 'Issues only' },
                { value: 'pull', label: 'Pull requests only' },
              ]}
              onValueChange={(v) => set('on', v === '' ? undefined : v)}
            />
          </FieldRow>
        ) : null}
        {isCommand || event?.sender ? (
          <FieldRow label="Only from these people" description="Logins. Empty means anyone allowed to start it." error={error('from')}>
            <ListRows label={`${idPrefix} login`} value={match.from ?? []} readOnly={readOnly} onChange={(next) => set('from', next.length === 0 ? undefined : next, `${idPrefix}:from`)} />
          </FieldRow>
        ) : null}
        <FieldRow label="Runs" htmlFor={`${idPrefix}-once-per`} error={error('once_per')}>
          <OptionSelect
            id={`${idPrefix}-once-per`}
            disabled={readOnly}
            value={match.once_per ?? ''}
            emptyOption={{ label: `As the workflow says (${ONCE_WORDS[def.once_per ?? 'item'] ?? def.once_per})` }}
            options={Object.entries(ONCE_WORDS).map(([value, label]) => ({ value, label: capital(label) }))}
            onValueChange={(v) => set('once_per', v === '' ? undefined : v)}
          />
        </FieldRow>
        <ConditionEditor label="Only when (settings)" value={match.if} readOnly={readOnly} data={settingsData(def)} onChange={(c: Condition | undefined) => set('if', c)} />
        {error('if') ? <p className="oas:text-sm oas:text-destructive">{error('if')}</p> : null}
        <UnknownKeys keys={unknown} />
    </Fold>
  );
}

/** The problems about one event or command as a whole, or about something of it the form does not show. */
function MatchProblems({ placed, index }: { placed: readonly Placed[] | undefined; index: number }) {
  const at = `repository.events[${index}]`;
  const shown = (placed ?? []).filter((p) => (p.field === at || p.field.startsWith(`${at}.`)) && !['on', 'from', 'once_per', 'if'].some((f) => p.field === `${at}.${f}` || p.field.startsWith(`${at}.${f}.`) || p.field.startsWith(`${at}.${f}[`)));
  return shown.map((p, i) => (
    <p key={i} className="oas:text-sm oas:text-destructive">
      {p.message}
    </p>
  ));
}

/**
 * A Repository trigger: which repositories, then what in them starts a run. Choosing one repository
 * and ticking an event or two is all the common case needs; the options of each stay folded.
 */
function RepositoryTriggerConfigure({ index }: { index: number }) {
  const { def, catalog, readOnly, actions, problems } = useDesigner();
  const uid = useId();
  const trigger = def.triggers?.[index];
  const repository = repositoryOf(trigger);
  const [moreOpen, setMoreOpen] = useState<boolean>();
  if (!trigger || !repository) return null;
  const key = `triggers[${index}]`;
  const placed = problems.byNode.get(key);
  const idPrefix = `rt-${index}`;
  const setRepository = (fn: (r: RepositoryTrigger) => RepositoryTrigger, edit?: string) => {
    const next = updateRepository(def, index, fn);
    if (next) actions.change(next, edit);
  };
  const setTrigger = (fn: (t: Trigger) => Trigger, edit?: string) => {
    const next = updateTrigger(def, index, fn);
    if (next) actions.change(next, edit);
  };
  const setMatch = (i: number, m: Match, edit?: string) => setRepository((r) => ({ ...r, events: r.events.map((x, j) => (j === i ? m : x)) }), edit);
  const removeMatch = (i: number) => setRepository((r) => ({ ...r, events: r.events.filter((_x, j) => j !== i) }));
  const events = repository.events.map((match, i) => ({ match, i }));
  const groups = repositoryEventGroups(catalog);
  const offered = new Set(groups.flatMap((g) => g.events.map((e) => e.name)));
  const commands = events.filter((e) => e.match.command !== undefined);
  // Kept visible, never dropped: an event this server does not offer here (unknown, or one only a wait watches).
  const others = events.filter((e) => e.match.command === undefined && !offered.has(e.match.event ?? ''));
  const takenCommands = new Set(commands.map((c) => c.match.command));
  const freshCommand = () => {
    if (!takenCommands.has('run')) return 'run';
    for (let n = 2; ; n++) if (!takenCommands.has(`run_${n}`)) return `run_${n}`;
  };
  const eventsError = (placed ?? []).find((p) => p.field === 'repository.events')?.message;
  const unknownTrigger = Object.keys(trigger).filter((k) => !TRIGGER_KEYS.includes(k));
  const unknownRepository = Object.keys(trigger.repository as object).filter((k) => !REPOSITORY_KEYS.includes(k)).map((k) => `repository.${k}`);
  const moreSummary = [trigger.id ? `id ${trigger.id}` : '', trigger.if ? 'only when a condition holds' : ''].filter(Boolean).join('; ');
  const moreProblem = fieldProblem(placed, 'id') ?? fieldProblem(placed, 'if');

  return (
    <div className="oas:flex oas:flex-col oas:gap-5" key={key}>
      <p className="oas:text-sm oas:text-muted-foreground">Starts a run when something happens in the chosen repositories.</p>
      {(placed ?? [])
        .filter((p) => p.field === '')
        .map((p, i) => (
          <Alert key={i} variant="destructive">
            <AlertDescription>{p.message}</AlertDescription>
          </Alert>
        ))}
      <FieldRow label="Repositories" error={fieldProblem(placed, 'repository.repositories')}>
        <span id={`${uid}-repositories`} className="oas:sr-only">
          Repositories
        </span>
        <RepositoryPicker value={repository.repositories} readOnly={readOnly} labelledBy={`${uid}-repositories`} onChange={(next) => setRepository((r) => ({ ...r, repositories: next }))} />
      </FieldRow>

      <fieldset className="oas:flex oas:flex-col oas:gap-4">
        <legend className="oas:mb-2 oas:text-sm oas:font-medium">What starts a run</legend>
        {eventsError ? <p className="oas:text-sm oas:text-destructive">{eventsError}</p> : null}
        {groups.map((g, gi) => (
          <div key={g.title} role="group" aria-labelledby={`${uid}-g${gi}`} className="oas:flex oas:flex-col oas:gap-1.5">
            <h4 id={`${uid}-g${gi}`} className="oas:text-xs oas:font-medium oas:text-muted-foreground">
              {g.title}
            </h4>
            {g.events.map((e) => {
              const mine = events.filter((x) => x.match.command === undefined && x.match.event === e.name);
              const id = `${uid}-${e.name}`;
              return (
                <div key={e.name} className="oas:flex oas:flex-col oas:gap-1">
                  <div className="oas:flex oas:items-start oas:gap-2">
                    <Checkbox
                      id={id}
                      className="oas:mt-0.5"
                      checked={mine.length > 0}
                      disabled={readOnly}
                      aria-describedby={mine.length > 0 ? `${id}-about` : undefined}
                      onCheckedChange={(on) =>
                        setRepository((r) => (on === true ? { ...r, events: [...r.events, { event: e.name }] } : { ...r, events: r.events.filter((m) => m.command !== undefined || m.event !== e.name) }))
                      }
                    />
                    <div className="oas:text-sm">
                      <label htmlFor={id}>{e.title ?? e.name}</label>
                      {mine.length > 0 ? (
                        <p id={`${id}-about`} className="oas:text-xs oas:text-muted-foreground">
                          {e.description}
                        </p>
                      ) : null}
                    </div>
                  </div>
                  {mine.map(({ match, i }) => (
                    <div key={i} className="oas:ml-6">
                      <MatchOptions match={match} index={i} event={e} idPrefix={`${idPrefix}-e${i}`} placed={placed} readOnly={readOnly} onChange={(m, edit) => setMatch(i, m, edit)} />
                      <MatchProblems placed={placed} index={i} />
                    </div>
                  ))}
                </div>
              );
            })}
          </div>
        ))}

        <div role="group" aria-labelledby={`${uid}-commands`} className="oas:flex oas:flex-col oas:gap-2">
          <h4 id={`${uid}-commands`} className="oas:text-xs oas:font-medium oas:text-muted-foreground">
            Comment commands
          </h4>
          <p className="oas:text-xs oas:text-muted-foreground">A person with write access writes /oak &lt;command&gt; in a comment.</p>
          {commands.map(({ match, i }) => (
            <div key={i} className="oas:flex oas:flex-col oas:gap-1">
              <div className="oas:flex oas:items-center oas:gap-1.5">
                <span aria-hidden className="oas:text-sm oas:text-muted-foreground">
                  /oak
                </span>
                <Input
                  aria-label={`Command ${i + 1}`}
                  value={match.command ?? ''}
                  readOnly={readOnly}
                  aria-invalid={fieldProblem(placed, `repository.events[${i}].command`) ? true : undefined}
                  onChange={(ev) => setMatch(i, { ...match, command: ev.target.value }, `${idPrefix}-c${i}:command`)}
                />
                {readOnly ? null : (
                  <Button type="button" variant="ghost" size="icon" aria-label={`Remove the command /oak ${match.command ?? ''}`} onClick={() => removeMatch(i)}>
                    <Trash2Icon aria-hidden />
                  </Button>
                )}
              </div>
              <MatchOptions match={match} index={i} event={undefined} idPrefix={`${idPrefix}-c${i}`} placed={placed} readOnly={readOnly} onChange={(m, edit) => setMatch(i, m, edit)} />
              <MatchProblems placed={placed} index={i} />
            </div>
          ))}
          {readOnly ? null : (
            <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => setRepository((r) => ({ ...r, events: [...r.events, { command: freshCommand(), on: 'issue' }] }))}>
              <PlusIcon aria-hidden /> Add a command
            </Button>
          )}
        </div>

        {others.length > 0 ? (
          <div role="group" aria-labelledby={`${uid}-others`} className="oas:flex oas:flex-col oas:gap-1.5">
            <h4 id={`${uid}-others`} className="oas:text-xs oas:font-medium oas:text-muted-foreground">
              Other events
            </h4>
            {others.map(({ match, i }) => (
              <div key={i} className="oas:flex oas:flex-col oas:gap-1">
                <div className="oas:flex oas:items-center oas:justify-between oas:gap-2 oas:text-sm">
                  <span>
                    {matchWords(catalog, match)}
                    <span className="oas:block oas:text-xs oas:text-muted-foreground">{eventOf(catalog, match.event) ? 'Cannot start a run here.' : 'This server does not know this event.'}</span>
                  </span>
                  {readOnly ? null : (
                    <Button type="button" variant="ghost" size="icon" aria-label={`Remove ${matchWords(catalog, match)}`} onClick={() => removeMatch(i)}>
                      <Trash2Icon aria-hidden />
                    </Button>
                  )}
                </div>
                <MatchProblems placed={placed} index={i} />
              </div>
            ))}
          </div>
        ) : null}
      </fieldset>

      <Collapsible open={moreOpen ?? moreProblem !== undefined} onOpenChange={setMoreOpen}>
        <CollapsibleTrigger asChild>
          <Button type="button" variant="ghost" size="sm" className="oas:max-w-full oas:justify-start oas:gap-1 oas:px-1 oas:font-normal">
            <ChevronRightIcon aria-hidden className={`oas:shrink-0 oas:transition-transform ${(moreOpen ?? moreProblem !== undefined) ? 'oas:rotate-90' : ''}`} />
            More options
            {moreSummary ? <span className="oas:min-w-0 oas:truncate oas:text-muted-foreground">: {moreSummary}</span> : null}
          </Button>
        </CollapsibleTrigger>
        <CollapsibleContent className="oas:mt-2 oas:flex oas:flex-col oas:gap-3">
          <FieldRow label="Id (optional)" htmlFor={`${idPrefix}-id`} description="Names this trigger, for example to tell runs apart." error={fieldProblem(placed, 'id')}>
            <Input id={`${idPrefix}-id`} value={trigger.id ?? ''} readOnly={readOnly} onChange={(ev) => setTrigger((t) => withKey(t, 'id', ev.target.value === '' ? undefined : ev.target.value), `${idPrefix}:id`)} />
          </FieldRow>
          <ConditionEditor label="Only when (settings)" value={trigger.if} readOnly={readOnly} data={settingsData(def)} onChange={(c) => setTrigger((t) => withKey(t, 'if', c))} />
        </CollapsibleContent>
      </Collapsible>
      <UnknownKeys keys={[...unknownTrigger, ...unknownRepository]} />
      {readOnly ? null : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="oas:self-start"
          onClick={() => {
            const next = removeTrigger(def, index);
            if (next) {
              actions.change(next);
              actions.select(undefined);
            }
          }}
        >
          <Trash2Icon aria-hidden /> Remove this trigger
        </Button>
      )}
    </div>
  );
}

/** The trigger's views: its configuration, and what starting the workflow hands to the steps. */
export function RepositoryTriggerInspector({ index }: { index: number }) {
  const { def, catalog, samples } = useDesigner();
  return (
    <InspectorTabs
      key={index}
      configure={<RepositoryTriggerConfigure index={index} />}
      output={
        <DataPanel
          groups={triggerData(def, catalog)}
          samples={samples}
          intro="Data every step gets from this trigger. Click a field to copy its template."
          empty="This trigger passes no data to the steps."
        />
      }
    />
  );
}
