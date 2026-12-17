import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Dialog, DialogBody, DialogContent, DialogDescription, DialogHeader, DialogTitle, Input } from '@oakestra/ui';
import { useState } from 'react';
import { Link } from 'react-router';

import { groupByCategory, matches } from './catalog';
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
}

/**
 * The list of what can be added, grouped by category, with a search. An entry that cannot be added
 * here is listed with its reason rather than hidden, so nobody wonders where a step went.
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
  const path = useAddonPath();
  const shown = groupByCategory(entries.filter((e) => matches(e, query)));
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) setQuery('');
        onOpenChange(next);
      }}
    >
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>Pick one to add it. Type to search.</DialogDescription>
        </DialogHeader>
        <DialogBody className="oas:flex oas:flex-col oas:gap-4">
          <Input aria-label="Search" placeholder="Search" value={query} onChange={(e) => setQuery(e.target.value)} autoComplete="off" />
          {shown.length === 0 ? <p className="oas:text-sm oas:text-muted-foreground">Nothing matches.</p> : null}
          {shown.map(([category, list]) => (
            <section key={category} aria-label={category} className="oas:flex oas:flex-col oas:gap-1">
              <h3 className="oas:text-xs oas:font-medium oas:tracking-wide oas:text-muted-foreground">{category}</h3>
              <ul className="oas:grid oas:gap-1 oas:sm:grid-cols-2">
                {list.map((e) => (
                  <li key={e.id}>
                    <button
                      type="button"
                      disabled={!!e.disabled}
                      aria-describedby={e.disabled ? `${e.id}-reason` : undefined}
                      onClick={() => {
                        onPick(e.id);
                        setQuery('');
                      }}
                      className="oas:flex oas:w-full oas:items-start oas:gap-2 oas:rounded-lg oas:border oas:px-3 oas:py-2 oas:text-left oas:enabled:hover:bg-accent oas:disabled:opacity-60 oas:focus-visible:ring-2 oas:focus-visible:ring-ring"
                    >
                      <NamedIcon name={e.icon} className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-muted-foreground" />
                      <span className="oas:min-w-0">
                        <span className="oas:block oas:text-sm oas:font-medium">{e.title}</span>
                        <span className="oas:block oas:text-xs oas:text-muted-foreground">{e.description}</span>
                        {e.disabled ? (
                          <span id={`${e.id}-reason`} className="oas:mt-1 oas:block oas:text-xs oas:text-destructive">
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
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}
