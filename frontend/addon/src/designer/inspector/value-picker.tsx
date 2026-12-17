import { Button, Input, Popover, PopoverContent, PopoverTrigger } from '@oakestra/ui';
import { BracesIcon } from 'lucide-react';
import { useState } from 'react';

import { accepts, type DataGroup, type DataNode, type Placement, type Samples, type Target } from '../data';
import { DataGroups, pruneGroups, SamplesNote } from './data-groups';

/** The text of a reference as a template. */
export const templateOf = (path: string) => `{{ ${path} }}`;

/**
 * What an input can be given from the groups: only what fits where it goes. When nothing fits, every
 * field is listed for reference but none can be chosen (`fitting` false).
 */
export function offered(groups: readonly DataGroup[], target: Target, placement: Placement): { groups: DataGroup[]; fitting: boolean; canPick: (n: DataNode) => boolean } {
  const canPick = (n: DataNode) => accepts(target, n, placement);
  const fit = pruneGroups(groups, canPick);
  return fit.length > 0 ? { groups: fit, fitting: true, canPick } : { groups: [...groups], fitting: false, canPick: () => false };
}

/**
 * Offers what a template here may read, as trees grouped by where the data comes from, nearest step
 * first, with sample values of a recent run. Choosing one reports the path; the caller decides where it goes.
 */
export function ValuePicker({
  data,
  target,
  placement,
  label,
  onPick,
  disabled,
  samples,
}: {
  data: readonly DataGroup[];
  target: Target;
  placement: Placement;
  label: string;
  onPick: (path: string) => void;
  disabled?: boolean;
  samples?: Samples;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const { groups, fitting, canPick } = offered(data, target, placement);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button type="button" variant="ghost" size="icon" disabled={disabled} aria-label={`Insert a value into ${label}`} title="Insert a value from the event or an earlier step">
          <BracesIcon aria-hidden />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="oas:w-96">
        <Input aria-label="Search values" placeholder="Search" value={query} onChange={(e) => setQuery(e.target.value)} autoComplete="off" />
        {fitting ? null : <p className="oas:mt-2 oas:text-xs oas:text-muted-foreground">Nothing here fits {label}. The fields are listed for reference.</p>}
        <div className="oas:mt-2 oas:max-h-80 oas:overflow-auto">
          <DataGroups
            groups={groups}
            samples={samples}
            query={query}
            canPick={canPick}
            verb="Insert"
            empty="Nothing to insert here."
            onPick={(path) => {
              onPick(path);
              setOpen(false);
              setQuery('');
            }}
          />
        </div>
        <SamplesNote samples={samples} />
      </PopoverContent>
    </Popover>
  );
}
