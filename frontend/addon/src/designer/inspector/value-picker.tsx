import { Button, Input, Popover, PopoverContent, PopoverTrigger } from '@oakestra/ui';
import { BracesIcon } from 'lucide-react';
import { useState } from 'react';

import type { Reference } from '../catalog';

/** The text of a reference as a template. */
export const templateOf = (path: string) => `{{ ${path} }}`;

/**
 * Offers what a template here may read: the event, the item, earlier steps and the previous round
 * of a repeat, each with its type. Choosing one reports the path; the caller decides where it goes.
 */
export function ValuePicker({
  references,
  label,
  onPick,
  disabled,
  acceptsData = true,
}: {
  references: readonly Reference[];
  label: string;
  onPick: (path: string) => void;
  disabled?: boolean;
  /** Untrusted data (a webhook's body) is only usable as text, a number or a boolean, so inputs of other types are not offered it. */
  acceptsData?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [inside, setInside] = useState('');
  const usable = references.filter((r) => acceptsData || r.type !== 'data');
  const body = acceptsData && usable.some((r) => r.path === 'event.body');
  const bodyPath = `event.body.${inside.trim().replace(/^\.+/, '')}`;
  const shown = usable.filter((r) => `${r.path} ${r.description} ${r.group}`.toLowerCase().includes(query.trim().toLowerCase()));
  const groups = [...new Set(shown.map((r) => r.group))];
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button type="button" variant="ghost" size="icon" disabled={disabled} aria-label={`Insert a value into ${label}`} title="Insert a value from the event or an earlier step">
          <BracesIcon aria-hidden />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="oas:w-80">
        <Input aria-label="Search values" placeholder="Search" value={query} onChange={(e) => setQuery(e.target.value)} autoComplete="off" />
        <div className="oas:mt-2 oas:max-h-64 oas:overflow-auto">
          {groups.length === 0 ? <p className="oas:p-2 oas:text-sm oas:text-muted-foreground">Nothing to insert here.</p> : null}
          {groups.map((g) => (
            <div key={g} role="group" aria-label={g} className="oas:mb-2">
              <div className="oas:px-2 oas:text-xs oas:font-medium oas:text-muted-foreground">{g}</div>
              {shown
                .filter((r) => r.group === g)
                .map((r) => (
                  <button
                    key={r.path}
                    type="button"
                    title={r.description}
                    onClick={() => {
                      onPick(r.path);
                      setOpen(false);
                      setQuery('');
                    }}
                    className="oas:flex oas:w-full oas:items-baseline oas:justify-between oas:gap-2 oas:rounded-sm oas:px-2 oas:py-1 oas:text-left oas:text-sm oas:hover:bg-accent oas:focus-visible:ring-2 oas:focus-visible:ring-ring"
                  >
                    <span className="oas:truncate oas:font-mono oas:text-xs">{r.path}</span>
                    <span className="oas:shrink-0 oas:text-xs oas:text-muted-foreground">{r.type}</span>
                  </button>
                ))}
            </div>
          ))}
        </div>
        {body ? (
          <div className="oas:mt-2 oas:flex oas:gap-1.5 oas:border-t oas:pt-2">
            <Input aria-label="Path inside the body" placeholder="Path in the body, such as alert.title" value={inside} onChange={(e) => setInside(e.target.value)} autoComplete="off" />
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={inside.trim() === ''}
              onClick={() => {
                onPick(bodyPath);
                setOpen(false);
                setInside('');
              }}
            >
              Insert
            </Button>
          </div>
        ) : null}
      </PopoverContent>
    </Popover>
  );
}
