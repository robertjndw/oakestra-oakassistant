import { Button, Input, Popover, PopoverContent, PopoverTrigger } from '@oakestra/ui';
import { ChevronsUpDownIcon, TriangleAlertIcon } from 'lucide-react';
import { useState } from 'react';

import { type DataGroup, type DataNode, findData, typeWords } from '../data';
import { useDesigner } from '../context';
import { DataGroups, SamplesNote } from './data-groups';

/** The group a path belongs to, for the reader: "Triage (sort)", "Issue". */
export function sourceOf(groups: readonly DataGroup[], path: string): string | undefined {
  const inside = (n: DataNode): boolean => n.path === path || path.startsWith(`${n.path}.`) || (n.children ?? []).some(inside);
  return groups.find((g) => g.nodes.some(inside))?.title;
}

/**
 * The field a check looks at, chosen from what can be read there rather than typed: its name, where
 * it comes from and its type. Below open data (a webhook's body) a path can be typed. A field that is
 * not in the tree is shown with a warning and kept.
 */
export function FieldPicker({ field, groups, readOnly, onPick }: { field: string; groups: readonly DataGroup[]; readOnly: boolean; onPick: (path: string, node: DataNode | undefined) => void }) {
  const { samples } = useDesigner();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const node = field === '' ? undefined : findData(groups, field);
  const source = node ? sourceOf(groups, field) : undefined;
  const words = field === '' ? 'Choose a field' : node ? `${field} (${source ?? 'here'}, ${typeWords(node.type)})` : field;
  return (
    <div className="oas:flex oas:flex-col oas:gap-1">
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button type="button" variant="outline" disabled={readOnly} aria-label={`Field: ${words}`} className="oas:w-full oas:justify-between oas:font-normal">
            <span className="oas:flex oas:min-w-0 oas:flex-col oas:items-start oas:text-left">
              <span className="oas:truncate oas:font-mono oas:text-xs">{field === '' ? 'Choose a field' : field}</span>
              {node ? (
                <span className="oas:truncate oas:text-xs oas:text-muted-foreground">
                  {source ?? 'here'}, {typeWords(node.type)}
                </span>
              ) : null}
            </span>
            <ChevronsUpDownIcon aria-hidden className="oas:shrink-0 oas:opacity-50" />
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" className="oas:w-96">
          <Input aria-label="Search fields" placeholder="Search" value={query} onChange={(e) => setQuery(e.target.value)} autoComplete="off" />
          <div className="oas:mt-2 oas:max-h-80 oas:overflow-auto">
            <DataGroups
              groups={groups}
              samples={samples}
              query={query}
              verb="Use"
              empty="No fields available here."
              onPick={(path) => {
                onPick(path, findData(groups, path));
                setOpen(false);
                setQuery('');
              }}
            />
          </div>
          <SamplesNote samples={samples} />
        </PopoverContent>
      </Popover>
      {field !== '' && !node ? (
        <p className="oas:flex oas:items-center oas:gap-1 oas:text-xs oas:text-warning">
          <TriangleAlertIcon aria-hidden className="oas:size-3.5 oas:shrink-0" />
          {field} is not available to this step. It is kept as written.
        </p>
      ) : null}
    </div>
  );
}
