import { Input, Kbd } from '@oakestra/ui';
import { type LucideIcon, SearchIcon } from 'lucide-react';
import { type ComponentProps, type KeyboardEvent, type ReactNode, type Ref, type RefObject } from 'react';

// The pieces the step picker and the new workflow dialog share, so the two read as one family: same
// search field, rail, icon tile and key hints. Each dialog keeps its own rows and keyboard model.

export function PickerSearch({ ref, className, ...props }: ComponentProps<typeof Input> & { ref?: Ref<HTMLInputElement> }) {
  return (
    <div className="oas:relative">
      <SearchIcon aria-hidden className="oas:pointer-events-none oas:absolute oas:top-1/2 oas:left-2.5 oas:size-4 oas:-translate-y-1/2 oas:text-muted-foreground" />
      <Input ref={ref} autoComplete="off" {...props} className={`oas:pl-8 ${className ?? ''}`} />
    </div>
  );
}

export interface RailGroup {
  id: string;
  title: string;
  icon: LucideIcon;
  count: number;
}

/**
 * A vertical tablist of groups with counts. Focus sits on the selected tab (roving tabindex); the
 * arrows, Home and End move through the groups, Right or Enter hand focus back with `onLeave`.
 */
export function PickerRail({
  groups,
  selected,
  controls,
  railRef,
  onSelect,
  onLeave,
}: {
  groups: readonly RailGroup[];
  selected: string;
  /** The id of the list the tabs drive. */
  controls: string;
  railRef?: Ref<HTMLDivElement>;
  onSelect: (id: string) => void;
  onLeave: () => void;
}) {
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const list = e.currentTarget;
    const at = groups.findIndex((g) => g.id === selected);
    const go = (i: number) => {
      const g = groups[(i + groups.length) % groups.length];
      if (!g) return;
      onSelect(g.id);
      list.querySelector<HTMLElement>(`[data-group="${g.id}"]`)?.focus();
    };
    if (e.key === 'ArrowDown') go(at + 1);
    else if (e.key === 'ArrowUp') go(at - 1);
    else if (e.key === 'Home') go(0);
    else if (e.key === 'End') go(groups.length - 1);
    else if (e.key === 'ArrowRight' || e.key === 'Enter') onLeave();
    else return;
    e.preventDefault();
  };
  return (
    // Focus goes to the selected tab (roving tabindex), so the tablist itself needs no Tab stop.
    // eslint-disable-next-line jsx-a11y/interactive-supports-focus
    <div
      ref={railRef}
      role="tablist"
      aria-orientation="vertical"
      aria-label="Groups"
      onKeyDown={onKey}
      className="oas:flex oas:w-56 oas:shrink-0 oas:flex-col oas:gap-0.5 oas:overflow-y-auto oas:border-r oas:p-2"
    >
      {groups.map((g) => {
        const Icon = g.icon;
        const on = g.id === selected;
        return (
          <button
            key={g.id}
            type="button"
            role="tab"
            data-group={g.id}
            aria-selected={on}
            aria-controls={controls}
            aria-label={g.title}
            tabIndex={on ? 0 : -1}
            onClick={() => onSelect(g.id)}
            className={`oas:flex oas:items-center oas:gap-2 oas:rounded-md oas:px-2 oas:py-1.5 oas:text-left oas:text-sm oas:outline-none oas:focus-visible:ring-2 oas:focus-visible:ring-ring ${on ? 'oas:bg-accent oas:font-medium oas:text-foreground' : 'oas:text-muted-foreground oas:hover:bg-accent/60 oas:hover:text-foreground'}`}
          >
            <Icon aria-hidden className="oas:size-4 oas:shrink-0" />
            <span className="oas:min-w-0 oas:flex-1 oas:truncate">{g.title}</span>
            <span aria-hidden className={`oas:text-xs oas:tabular-nums ${g.count === 0 ? 'oas:text-muted-foreground/60' : 'oas:text-muted-foreground'}`}>
              {g.count}
            </span>
          </button>
        );
      })}
    </div>
  );
}

/** The square behind a row's icon. */
export function IconTile({ children, dim = false }: { children: ReactNode; dim?: boolean }) {
  return <span className={`oas:flex oas:size-8 oas:shrink-0 oas:items-center oas:justify-center oas:rounded-md oas:bg-muted oas:text-muted-foreground ${dim ? 'oas:opacity-50' : ''}`}>{children}</span>;
}

/** One key hint of a footer: the keys, then what they do. */
export function KeyHint({ keys, children, className = '' }: { keys: readonly string[]; children: ReactNode; className?: string }) {
  return (
    <span className={`oas:flex oas:items-center oas:gap-1.5 ${className}`}>
      {keys.map((k) => (
        <Kbd key={k}>{k}</Kbd>
      ))}
      {children}
    </span>
  );
}

/** The id of a row in the list its search field drives (`aria-activedescendant`). */
export const rowId = (base: string, id: string) => `${base}-${id.replace(/[^\w-]/g, '_')}`;

/**
 * How well a found row answers the query, lowest first: the search decides what is found, this only orders
 * it, so a title that starts with the words beats one that merely mentions them.
 */
export function rankMatch(title: string, query: string, keywords: readonly string[] = []): number {
  const q = query.trim().toLowerCase();
  const t = title.toLowerCase();
  if (t.startsWith(q)) return 0;
  if (t.split(/\W+/).some((w) => w.startsWith(q))) return 1;
  if (t.includes(q) || keywords.some((k) => k.toLowerCase().includes(q))) return 2;
  return 3;
}

/** The keys of a picker's search field: arrows and pages move the highlight, Enter opens it, Left (when given) goes to the rail. */
export function onSearchKeys(e: KeyboardEvent<HTMLInputElement>, { move, open, toRail }: { move: (by: number) => void; open: () => void; toRail?: () => void }) {
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
    e.preventDefault();
    move(e.key === 'ArrowDown' ? 1 : -1);
  } else if (e.key === 'PageDown' || e.key === 'PageUp') {
    e.preventDefault();
    move(e.key === 'PageDown' ? 8 : -8);
  } else if (e.key === 'Enter') {
    e.preventDefault();
    open();
  } else if (e.key === 'ArrowLeft' && toRail) {
    e.preventDefault();
    toRail();
  }
}

/** Typing anywhere in a picker searches: the field takes focus before the key lands, so the character goes into it. */
export function focusSearchOnType(e: KeyboardEvent<HTMLElement>, search: RefObject<HTMLInputElement | null>) {
  if (e.key.length !== 1 || e.ctrlKey || e.metaKey || e.altKey || e.target === search.current) return;
  if (e.key === ' ' && e.target instanceof HTMLButtonElement) return;
  search.current?.focus();
}
