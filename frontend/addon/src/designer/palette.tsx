import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Badge, Dialog, DialogBody, DialogContent, DialogDescription, DialogHeader, DialogTitle, Input, Switch, Tabs, TabsContent, TabsList, TabsTrigger } from '@oakestra/ui';
import { useState } from 'react';
import { Link } from 'react-router';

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
  /** The tabs that list it besides "All". Entries without any (the triggers) are shown as one list. */
  tabs?: PaletteTab[];
}

const ALL_TAB = 'all';
/** Everything listed here is an agent, so the badge would only repeat the heading. */
const AI_CATEGORY = 'AI';

/** The tabs the entries name, in their rank, each only once. */
function tabsOf(entries: readonly PickerEntry[]): PaletteTab[] {
  const byId = new Map<string, PaletteTab>();
  for (const e of entries) for (const t of e.tabs ?? []) byId.set(t.id, t);
  return [...byId.values()].sort((a, b) => a.rank - b.rank);
}

function Entries({ entries, onPick }: { entries: readonly PickerEntry[]; onPick: (id: string) => void }) {
  const path = useAddonPath();
  return (
    <div className="oas:flex oas:flex-col oas:gap-4">
      {groupByCategory(entries).map(([category, list]) => (
        <section key={category} aria-label={category} className="oas:flex oas:flex-col oas:gap-1.5">
          <h3 className="oas:text-xs oas:font-medium oas:tracking-wide oas:text-muted-foreground">{category}</h3>
          <ul className="oas:grid oas:grid-cols-1 oas:gap-1.5 oas:sm:grid-cols-2">
            {list.map((e) => (
              // The grid stretches each card to its row, so a row has one height whatever the descriptions say.
              <li key={e.id} className="oas:flex oas:min-w-0 oas:flex-col">
                <button
                  type="button"
                  disabled={!!e.disabled}
                  aria-describedby={e.disabled ? `${e.id}-reason` : undefined}
                  onClick={() => onPick(e.id)}
                  className="oas:flex oas:min-h-16 oas:w-full oas:flex-1 oas:items-start oas:gap-2 oas:rounded-lg oas:border oas:px-3 oas:py-2 oas:text-left oas:enabled:hover:bg-accent oas:disabled:opacity-60 oas:focus-visible:ring-2 oas:focus-visible:ring-ring"
                >
                  <NamedIcon name={e.icon} className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-muted-foreground" />
                  <span className="oas:min-w-0 oas:flex-1">
                    <span className="oas:flex oas:flex-wrap oas:items-center oas:gap-x-2 oas:gap-y-0.5">
                      <span className="oas:min-w-0 oas:text-sm oas:font-medium oas:wrap-break-word">{e.title}</span>
                      {e.badge && category !== AI_CATEGORY ? (
                        <Badge variant="secondary" className="oas:shrink-0">
                          {e.badge}
                        </Badge>
                      ) : null}
                    </span>
                    <span className="oas:line-clamp-2 oas:text-xs oas:wrap-break-word oas:text-muted-foreground" title={e.description}>
                      {e.description}
                    </span>
                    {e.disabled ? (
                      <span id={`${e.id}-reason`} className="oas:mt-1 oas:block oas:text-xs oas:wrap-break-word oas:text-destructive">
                        {e.disabled}
                      </span>
                    ) : null}
                  </span>
                </button>
                {/* Outside the button: a disabled button takes no clicks, and a link inside a button is not allowed. */}
                {e.disabled && e.fix === 'integrations' ? (
                  <Link to={path('integrations')} className="oas:mt-1 oas:inline-block oas:px-3 oas:text-xs oas:underline oas:underline-offset-2">
                    Set up an account under Integrations
                  </Link>
                ) : null}
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

/**
 * The list of what can be added, grouped by category, with a search. Entries that name tabs are
 * shown under "All" and one tab per group; a search looks through all of them. There, entries that
 * cannot be added here are left out until the switch is turned off, which lists them with the reason.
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
  const [query, setQuery] = useState('');
  const [tab, setTab] = useState(ALL_TAB);
  const [fitting, setFitting] = useState(true);
  const tabbed = tabsOf(entries).length > 0;
  // Steps that only need setup on another page stay listed, with the link to it.
  const misfits = tabbed ? entries.filter((e) => e.disabled && !e.fix) : [];
  const listed = fitting ? entries.filter((e) => !misfits.includes(e)) : entries;
  const tabs = tabsOf(listed);
  const searching = query.trim() !== '';
  const active = tabs.some((t) => t.id === tab) ? tab : ALL_TAB;
  const found = listed.filter((e) => matches(e, query));
  const inTab = active === ALL_TAB ? listed : listed.filter((e) => e.tabs?.some((t) => t.id === active));
  const pick = (id: string) => {
    onPick(id);
    setQuery('');
  };
  const left = fitting ? misfits.filter((e) => matches(e, query)).length : 0;
  const nothing = (
    <p className="oas:text-sm oas:text-muted-foreground">
      {left > 0 ? `No match among the steps that fit. ${left === 1 ? '1 hidden step matches.' : `${left} hidden steps match.`}` : 'Nothing matches.'}
    </p>
  );
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) {
          setQuery('');
          setTab(ALL_TAB);
        }
        onOpenChange(next);
      }}
    >
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>Pick one to add it. Type to search.</DialogDescription>
        </DialogHeader>
        {/* A fixed height keeps the dialog from jumping between tabs and while searching. */}
        <DialogBody className={tabbed ? 'oas:flex oas:h-[min(36rem,65vh)] oas:flex-col oas:gap-3 oas:overflow-hidden' : 'oas:flex oas:flex-col oas:gap-4'}>
          <Input aria-label="Search" placeholder="Search" value={query} onChange={(e) => setQuery(e.target.value)} autoComplete="off" />
          {misfits.length > 0 ? (
            <label className="oas:flex oas:items-center oas:gap-2 oas:text-sm">
              <Switch checked={fitting} onCheckedChange={setFitting} aria-label="Only steps that fit" />
              Only steps that fit
              {fitting ? <span className="oas:text-xs oas:text-muted-foreground">({misfits.length} hidden)</span> : null}
            </label>
          ) : null}
          {!tabbed ? (
            found.length === 0 ? nothing : <Entries entries={found} onPick={pick} />
          ) : searching ? (
            <div className="oas:min-h-0 oas:flex-1 oas:overflow-y-auto">{found.length === 0 ? nothing : <Entries entries={found} onPick={pick} />}</div>
          ) : (
            <Tabs value={active} onValueChange={setTab} className="oas:min-h-0 oas:flex-1">
              <TabsList className="oas:h-auto oas:w-full oas:shrink-0 oas:flex-wrap oas:justify-start">
                <TabsTrigger value={ALL_TAB}>All</TabsTrigger>
                {tabs.map((t) => (
                  <TabsTrigger key={t.id} value={t.id}>
                    {t.title}
                  </TabsTrigger>
                ))}
              </TabsList>
              <TabsContent value={active} className="oas:min-h-0 oas:overflow-y-auto">
                {inTab.length === 0 ? nothing : <Entries entries={inTab} onPick={pick} />}
              </TabsContent>
            </Tabs>
          )}
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}
