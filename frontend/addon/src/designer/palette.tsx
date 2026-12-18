import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Badge, Button, Dialog, DialogContent, DialogDescription, DialogTitle } from '@oakestra/ui';
import { BotIcon, ContainerIcon, FolderGit2Icon, LayoutGridIcon, type LucideIcon, PenLineIcon, SendIcon, ShapesIcon, SparklesIcon, WorkflowIcon } from 'lucide-react';
import { type KeyboardEvent, useEffect, useId, useRef, useState } from 'react';
import { Link } from 'react-router';

import { IconTile, KeyHint, PickerRail, PickerSearch } from '../components/picker-parts';
import { groupByCategory, matches, type PaletteTab } from './catalog';
import { NamedIcon } from './icons';

export interface PickerEntry {
  id: string;
  title: string;
  description: string;
  category: string;
  icon?: string;
  disabled?: string;
  /** The page that removes the reason it is disabled. */
  fix?: 'integrations';
  badge?: string;
  keywords?: string[];
  /** The groups that list it besides "All". Entries without any (the triggers) are shown as one list. */
  tabs?: PaletteTab[];
  /** Starts a job container on Oakestra when it runs. */
  container?: boolean;
  /** Changes the repository beyond a comment. */
  changes?: boolean;
  /** What it needs from the run, in words ("an issue or pull request"). */
  needs?: string;
  /** The names of what it gives out to later steps. */
  outputs?: string[];
  /** Its place in the Suggested group, lowest first. */
  suggested?: number;
  /** The title of the step type a preset starts from. */
  variantOf?: string;
}

const ALL = 'all';
const SUGGESTED = 'suggested';
/** Everything listed under this heading is an agent, so the tag would only repeat it. */
const AI_CATEGORY = 'AI';
const CONTAINER = 'Runs in a container';
const CHANGES = 'Changes the repository';

const GROUP_ICONS: Record<string, LucideIcon> = { [SUGGESTED]: SparklesIcon, [ALL]: LayoutGridIcon, ai: BotIcon, flow: WorkflowIcon, code: FolderGit2Icon, messages: SendIcon };

interface Group {
  id: string;
  title: string;
}

/** The groups the entries name, in their rank, each only once. */
function groupsOf(entries: readonly PickerEntry[]): PaletteTab[] {
  const byId = new Map<string, PaletteTab>();
  for (const e of entries) for (const t of e.tabs ?? []) byId.set(t.id, t);
  return [...byId.values()].sort((a, b) => a.rank - b.rank);
}

function inGroup(e: PickerEntry, group: string): boolean {
  if (group === ALL) return true;
  if (group === SUGGESTED) return e.suggested !== undefined;
  return e.tabs?.some((t) => t.id === group) ?? false;
}

/** "step" from "Add a step", so the search and the empty result can name what is listed. */
function nounOf(title: string): string | undefined {
  return /^Add an? (.+)$/.exec(title)?.[1];
}

/**
 * How well a found entry answers the query, lowest first: `matches` decides what is found, this only
 * orders it, so a title that starts with the words beats one that merely mentions them in its description.
 */
function rank(e: PickerEntry, query: string): number {
  const q = query.trim().toLowerCase();
  const title = e.title.toLowerCase();
  if (title.startsWith(q)) return 0;
  if (title.split(/\W+/).some((w) => w.startsWith(q))) return 1;
  if (title.includes(q) || e.keywords?.some((k) => k.toLowerCase().includes(q))) return 2;
  return 3;
}

const rowId = (base: string, id: string) => `${base}-${id.replace(/[^\w-]/g, '_')}`;

function Tags({ entry, category }: { entry: PickerEntry; category?: string }) {
  return (
    <span className={`oas:flex oas:shrink-0 oas:items-center oas:gap-1.5 oas:text-muted-foreground ${entry.disabled ? 'oas:opacity-50' : ''}`}>
      {entry.badge && category !== AI_CATEGORY ? (
        <Badge variant="outline" className="oas:h-5 oas:px-1.5 oas:text-xs oas:font-normal">
          {entry.badge}
        </Badge>
      ) : null}
      {entry.container ? <ContainerIcon role="img" aria-label={CONTAINER} className="oas:size-3.5" /> : null}
      {entry.changes ? <PenLineIcon role="img" aria-label={CHANGES} className="oas:size-3.5" /> : null}
    </span>
  );
}

function Row({
  entry,
  base,
  category,
  highlighted,
  wrap,
  onPick,
  onHover,
}: {
  entry: PickerEntry;
  base: string;
  category?: string;
  highlighted: boolean;
  /** Without a details strip the description has to be readable in the row itself. */
  wrap: boolean;
  onPick: (id: string) => void;
  onHover: (id: string) => void;
}) {
  const path = useAddonPath();
  const id = rowId(base, entry.id);
  return (
    <li className={wrap ? 'oas:flex oas:flex-col' : 'oas:flex oas:items-center oas:gap-2 oas:pr-2'} onMouseMove={() => onHover(entry.id)}>
      <button
        id={id}
        type="button"
        // Arrows from the search field move through the rows; a Tab stop on each of thirty rows would only be in the way.
        tabIndex={-1}
        aria-label={entry.title}
        disabled={!!entry.disabled}
        aria-describedby={entry.disabled ? `${id}-reason` : undefined}
        data-highlighted={highlighted || undefined}
        onClick={() => onPick(entry.id)}
        className={`oas:flex oas:min-w-0 oas:flex-1 oas:items-center oas:gap-3 oas:rounded-md oas:px-2 oas:py-1.5 oas:text-left oas:outline-none oas:disabled:cursor-not-allowed ${highlighted ? 'oas:bg-accent' : ''}`}
      >
        <IconTile dim={!!entry.disabled}>
          <NamedIcon name={entry.icon} className="oas:size-4 oas:text-muted-foreground" />
        </IconTile>
        <span className="oas:flex oas:min-w-0 oas:flex-1 oas:flex-col">
          <span className={`oas:truncate oas:text-sm oas:font-medium ${entry.disabled ? 'oas:text-muted-foreground' : ''}`}>{entry.title}</span>
          {entry.disabled ? (
            <span id={`${id}-reason`} className={`oas:text-xs oas:text-destructive ${wrap ? '' : 'oas:truncate'}`}>
              {entry.disabled}
            </span>
          ) : (
            <span className={`oas:text-xs oas:text-muted-foreground ${wrap ? '' : 'oas:truncate'}`}>{entry.description}</span>
          )}
        </span>
        <Tags entry={entry} category={category} />
      </button>
      {/* Outside the button: a disabled button takes no clicks, and a link inside a button is not allowed. */}
      {entry.disabled && entry.fix === 'integrations' ? (
        <Link to={path('integrations')} className={`oas:shrink-0 oas:rounded-sm oas:text-xs oas:underline oas:underline-offset-2 oas:focus-visible:ring-2 oas:focus-visible:ring-ring oas:focus-visible:outline-none ${wrap ? 'oas:mb-1 oas:ml-13 oas:self-start' : ''}`}>
          Set up an account under Integrations
        </Link>
      ) : null}
    </li>
  );
}

/** The highlighted entry in full, so the rows can stay one line each. */
function Details({ entry }: { entry: PickerEntry | undefined }) {
  if (!entry) return <div className="oas:h-24 oas:shrink-0 oas:border-t" />;
  return (
    <div aria-live="polite" className="oas:flex oas:h-24 oas:shrink-0 oas:gap-3 oas:border-t oas:px-4 oas:py-3">
      <IconTile>
        <NamedIcon name={entry.icon} className="oas:size-4 oas:text-muted-foreground" />
      </IconTile>
      <div className="oas:flex oas:min-w-0 oas:flex-1 oas:flex-col oas:gap-1">
        <div className="oas:flex oas:min-w-0 oas:items-baseline oas:gap-2">
          <span className="oas:truncate oas:text-sm oas:font-medium">{entry.title}</span>
          {entry.variantOf ? <span className="oas:shrink-0 oas:text-xs oas:text-muted-foreground">{entry.variantOf} with a ready-made prompt</span> : null}
          <span className="oas:ml-auto oas:flex oas:shrink-0 oas:items-center oas:gap-3 oas:text-xs oas:text-muted-foreground">
            {entry.container ? (
              <span className="oas:flex oas:items-center oas:gap-1">
                <ContainerIcon aria-hidden className="oas:size-3.5" />
                {CONTAINER}
              </span>
            ) : null}
            {entry.changes ? (
              <span className="oas:flex oas:items-center oas:gap-1">
                <PenLineIcon aria-hidden className="oas:size-3.5" />
                {CHANGES}
              </span>
            ) : null}
          </span>
        </div>
        <p className="oas:line-clamp-2 oas:text-xs oas:text-muted-foreground">{entry.description}</p>
        {entry.disabled ? (
          <p className="oas:truncate oas:text-xs oas:text-destructive">{entry.disabled}</p>
        ) : entry.needs || (entry.outputs?.length ?? 0) > 0 ? (
          <p className="oas:truncate oas:text-xs oas:text-muted-foreground">
            {entry.needs ? `Needs ${entry.needs}.` : null}
            {entry.needs && entry.outputs?.length ? ' ' : null}
            {entry.outputs?.length ? (
              <>
                Gives out{' '}
                {entry.outputs.map((o, i) => (
                  <span key={o}>
                    {i > 0 ? ', ' : null}
                    <code className="oas:font-mono oas:text-foreground">{o}</code>
                  </span>
                ))}
                .
              </>
            ) : null}
          </p>
        ) : null}
      </div>
    </div>
  );
}

/**
 * The list of what can be added, with a search that is focused on open and drives the list from the
 * keyboard. Steps get a rail of groups (Suggested, All, then the catalog's groups) and a details strip
 * for the highlighted entry; entries without groups (the triggers) are one plain list. What cannot be
 * added here stays in its place, dimmed, with the reason.
 */
export function Palette({
  open,
  onOpenChange,
  title,
  entries,
  onPick,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  entries: readonly PickerEntry[];
  onPick: (id: string) => void;
}) {
  const base = useId();
  const search = useRef<HTMLInputElement>(null);
  const rail = useRef<HTMLDivElement>(null);
  const [query, setQuery] = useState('');
  const [chosen, setChosen] = useState<string | undefined>(undefined);
  const [highlight, setHighlight] = useState<string | undefined>(undefined);
  const [peek, setPeek] = useState<string | undefined>(undefined);

  const noun = nounOf(title);
  const searching = query.trim() !== '';
  const hasSuggested = entries.some((e) => e.suggested !== undefined && !e.disabled);
  const tabbed = groupsOf(entries).length > 0;
  const groups: Group[] = tabbed ? [...(hasSuggested ? [{ id: SUGGESTED, title: 'Suggested' }] : []), { id: ALL, title: 'All' }, ...groupsOf(entries)] : [];
  const fallback = hasSuggested && !searching ? SUGGESTED : ALL;
  const group = chosen !== undefined && groups.some((g) => g.id === chosen) ? chosen : fallback;

  const found = entries.filter((e) => matches(e, query));
  const listed = tabbed ? found.filter((e) => inGroup(e, group)) : found;
  const sections: [string, PickerEntry[]][] = searching
    ? [['Results', groupByCategory(listed).flatMap(([, list]) => list).sort((a, b) => Number(!!a.disabled) - Number(!!b.disabled) || rank(a, query) - rank(b, query))]]
    : group === SUGGESTED
      ? [['Suggested', [...listed].sort((a, b) => (a.suggested ?? 0) - (b.suggested ?? 0))]]
      : groupByCategory(listed);
  const order = sections.flatMap(([, list]) => list.filter((e) => !e.disabled));
  const active = order.find((e) => e.id === highlight) ?? order[0];
  const shown = entries.find((e) => e.id === peek) ?? active;
  const count = (id: string) => found.filter((e) => !e.disabled && inGroup(e, id)).length;

  useEffect(() => {
    if (active) document.getElementById(rowId(base, active.id))?.scrollIntoView?.({ block: 'nearest' });
  }, [active, base]);

  const reset = () => {
    setQuery('');
    setChosen(undefined);
    setHighlight(undefined);
    setPeek(undefined);
  };
  const pick = (id: string) => {
    onPick(id);
    reset();
  };
  const move = (by: number) => {
    if (order.length === 0) return;
    const at = active ? order.indexOf(active) : -1;
    const next = order[Math.min(order.length - 1, Math.max(0, at + by))];
    setPeek(undefined);
    setHighlight(next?.id);
  };
  const choose = (id: string) => {
    setChosen(id);
    setHighlight(undefined);
    setPeek(undefined);
  };

  const onSearchKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      move(e.key === 'ArrowDown' ? 1 : -1);
    } else if (e.key === 'PageDown' || e.key === 'PageUp') {
      e.preventDefault();
      move(e.key === 'PageDown' ? 8 : -8);
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (active) pick(active.id);
    } else if (e.key === 'ArrowLeft' && tabbed && query === '') {
      e.preventDefault();
      rail.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus();
    }
  };
  // Typing anywhere in the dialog searches: the field takes focus before the key lands, so the character goes into it.
  const onDialogKey = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key.length !== 1 || e.ctrlKey || e.metaKey || e.altKey || e.target === search.current) return;
    if (e.key === ' ' && e.target instanceof HTMLButtonElement) return;
    search.current?.focus();
  };

  const listId = `${base}-list`;
  const empty = (
    <div className="oas:flex oas:flex-col oas:items-center oas:gap-3 oas:px-4 oas:py-12 oas:text-center">
      <p className="oas:text-sm oas:text-muted-foreground">
        {searching ? `No ${noun ?? 'entry'} matches "${query.trim()}".` : `Nothing to add here.`}
      </p>
      {searching ? (
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => {
            setQuery('');
            search.current?.focus();
          }}
        >
          Clear search
        </Button>
      ) : null}
    </div>
  );
  const list =
    order.length === 0 && listed.length === 0 ? (
      empty
    ) : (
      <div id={listId} role="group" aria-label={tabbed ? groups.find((g) => g.id === group)?.title : title} className="oas:flex oas:flex-col oas:pb-2">
        {sections.map(([category, rows]) => (
          <section key={category} aria-label={category}>
            {tabbed ? (
              <h3 className="oas:sticky oas:top-0 oas:z-10 oas:bg-popover oas:px-4 oas:pt-3 oas:pb-1 oas:text-xs oas:font-medium oas:text-muted-foreground">{category}</h3>
            ) : null}
            <ul className="oas:flex oas:flex-col oas:px-2">
              {rows.map((e) => (
                <Row
                  key={e.id}
                  entry={e}
                  base={base}
                  category={category}
                  highlighted={e.id === active?.id}
                  wrap={!tabbed}
                  onPick={pick}
                  onHover={(id) => {
                    setPeek(id);
                    if (!entries.find((x) => x.id === id)?.disabled) setHighlight(id);
                  }}
                />
              ))}
            </ul>
          </section>
        ))}
      </div>
    );

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) reset();
        onOpenChange(next);
      }}
    >
      <DialogContent
        size={tabbed ? 'xl' : 'md'}
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          search.current?.focus();
        }}
        onKeyDown={onDialogKey}
        // The list scrolls inside; a fixed height keeps the dialog from jumping between groups and while searching.
        // The kit's widest size is 56rem, which leaves a large screen mostly empty, so the step picker grows with the
        // window up to its own cap. Inline, because the kit's width class has the same weight as one of ours.
        style={tabbed ? { maxWidth: 'min(76rem, calc(100vw - 4rem))' } : undefined}
        className={`oas:gap-0 oas:overflow-hidden oas:p-0 ${tabbed ? 'oas:h-[min(48rem,calc(100dvh-4rem))]' : 'oas:max-h-[min(32rem,calc(100dvh-2rem))]'} oas:flex oas:flex-col`}
      >
        <div className="oas:flex oas:shrink-0 oas:flex-col oas:gap-3 oas:px-4 oas:pt-4 oas:pb-3">
          <DialogTitle className="oas:pr-8">{title}</DialogTitle>
          <DialogDescription className="oas:sr-only">Search, then pick one to add it. The arrow keys move through the list and Enter adds the highlighted one.</DialogDescription>
          <PickerSearch
            ref={search}
            aria-label="Search"
            placeholder={noun ? `Search ${noun}s` : 'Search'}
            value={query}
            onChange={(e) => {
              if (!searching && e.target.value.trim() !== '') setChosen(undefined);
              setQuery(e.target.value);
              setHighlight(undefined);
              setPeek(undefined);
            }}
            onKeyDown={onSearchKey}
            aria-controls={listId}
            aria-activedescendant={active ? rowId(base, active.id) : undefined}
          />
        </div>
        {tabbed ? (
          <>
            <div className="oas:flex oas:min-h-0 oas:flex-1 oas:border-t">
              <PickerRail groups={groups.map((g) => ({ ...g, icon: GROUP_ICONS[g.id] ?? ShapesIcon, count: count(g.id) }))} selected={group} controls={listId} railRef={rail} onSelect={choose} onLeave={() => search.current?.focus()} />
              <div className="oas:min-w-0 oas:flex-1 oas:overflow-y-auto">{list}</div>
            </div>
            <Details entry={shown} />
            <div aria-hidden className="oas:flex oas:h-9 oas:shrink-0 oas:items-center oas:gap-4 oas:border-t oas:bg-muted/40 oas:px-4 oas:text-xs oas:text-muted-foreground">
              <KeyHint keys={['↑', '↓']}>to move</KeyHint>
              <KeyHint keys={['Enter']}>to add</KeyHint>
              <KeyHint keys={['←']}>groups</KeyHint>
              <KeyHint keys={['Esc']} className="oas:ml-auto">
                to close
              </KeyHint>
            </div>
          </>
        ) : (
          <div className="oas:min-h-0 oas:flex-1 oas:overflow-y-auto oas:border-t oas:py-2">{list}</div>
        )}
      </DialogContent>
    </Dialog>
  );
}
