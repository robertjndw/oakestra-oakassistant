import { Popover, PopoverContent, PopoverTrigger } from '@oakestra/ui';
import { CornerDownRightIcon } from 'lucide-react';
import { type SyntheticEvent, useState } from 'react';

import { useDesigner } from './context';
import type { DataGroup, DataNode } from './data';
import { DataTree } from './data-tree';

/** One chip on a card's footer: a name a later step can read. */
export interface Chip {
  label: string;
}

const ITEM_TYPES = new Set(['item', 'issue', 'pull']);
// A value nobody can look into (a vetted triage, a plan) is only passed on whole, so what can be read comes before it.
const READABLE = /^(string|integer|number|boolean|login|branch|repository|any|data|comment|event|list<.*|map<.*)$/;

// Lower comes first: what later steps read most (the item, the change set, the fields asked of a model), then the rest.
function rank(n: DataNode): number {
  if (ITEM_TYPES.has(n.type)) return 0;
  if (n.name === 'changes') return 1;
  if (n.name === 'outcome') return 4;
  if (READABLE.test(n.type)) return 3;
  return 5;
}

/** The chips of a step's outputs: the declared output fields in place of `output`, `state` never, as it is on every step. */
export function stepChips(nodes: readonly DataNode[]): Chip[] {
  const flat = nodes.flatMap((n): { node: DataNode; rank: number }[] => {
    if (n.name === 'state') return [];
    if (n.name === 'output' && n.children?.length) return n.children.map((c) => ({ node: c, rank: 2 }));
    return [{ node: n, rank: rank(n) }];
  });
  // A stable sort keeps the catalog's order within a rank.
  return flat.sort((a, b) => a.rank - b.rank).map((x) => ({ label: x.node.name }));
}

/** The chips of a trigger: one per group, the item as people say it ("issue"), then "event". */
export const triggerChips = (groups: readonly DataGroup[]): Chip[] => groups.map((g) => ({ label: g.id === 'item' ? g.title.toLowerCase() : g.id }));

// Chips are measured by estimate, not in the DOM: the canvas lays out before anything is painted, and
// the same chips must fit the same way every time. Monospace at 12px is close to 7.3px a character.
const CHAR_PX = 7.3;
const CHIP_PAD_PX = 12;
const GAP_PX = 4;
/** What the footer leaves for chips: the card's width less its padding and the arrow in front. */
export const FOOTER_PX = 264 - 16 - 14 - GAP_PX;

const widthOf = (label: string) => Math.ceil(label.length * CHAR_PX) + CHIP_PAD_PX;

/** As many chips as fit in `room` pixels, keeping room for a "+N" when some are left over. */
export function fitChips(chips: readonly Chip[], room = FOOTER_PX): { shown: Chip[]; more: number } {
  let used = 0;
  let n = 0;
  for (; n < chips.length; n++) {
    const next = used + (n > 0 ? GAP_PX : 0) + widthOf(chips[n]!.label);
    const rest = chips.length - n - 1;
    const reserve = rest > 0 ? GAP_PX + widthOf(`+${rest}`) : 0;
    if (next + reserve > room) break;
    used = next;
  }
  // A first name too long for the room is still shown, cut short, rather than leaving only "+1".
  const take = Math.max(n, Math.min(1, chips.length));
  return { shown: chips.slice(0, take), more: chips.length - take };
}

const stop = (e: SyntheticEvent) => e.stopPropagation();

async function copy(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

/**
 * A card's footer: what comes out of the node, as chips, and a popover with the whole tree. Picking
 * a field copies its template. The canvas must not take these clicks and keys for its own (select,
 * pan, drag), so they stop at the footer and its popover.
 */
export function DataFooter({ title, chips, groups, note }: { title: string; chips: readonly Chip[]; groups: readonly DataGroup[]; /** Said instead of chips when there are none. */ note?: string }) {
  const { samples } = useDesigner();
  const [open, setOpen] = useState(false);
  const [status, setStatus] = useState('');
  const { shown, more } = fitChips(chips);
  const words = chips.length > 0 ? chips.map((c) => c.label).join(', ') : (note ?? 'its state');
  const pick = (path: string) => {
    const template = `{{ ${path} }}`;
    void copy(template).then((ok) => setStatus(ok ? `Copied ${template}` : `Could not copy. The template is ${template}`));
  };
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setStatus('');
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          draggable={false}
          aria-label={`Data out of ${title}: ${words}`}
          title={words}
          onClick={stop}
          onKeyDown={stop}
          onPointerDown={stop}
          onMouseDown={stop}
          onDragStart={(e) => {
            e.preventDefault();
            e.stopPropagation();
          }}
          className="nodrag nopan oas:pointer-events-auto oas:flex oas:h-full oas:w-full oas:min-w-0 oas:items-center oas:gap-1 oas:overflow-hidden oas:rounded-b-[inherit] oas:px-2 oas:text-left oas:hover:bg-accent/60 oas:focus-visible:ring-2 oas:focus-visible:ring-ring oas:focus-visible:outline-none oas:focus-visible:ring-inset"
        >
          <CornerDownRightIcon className="oas:size-3.5 oas:shrink-0 oas:text-muted-foreground" aria-hidden />
          {shown.map((c) => (
            <span key={c.label} className="oas:h-5 oas:min-w-0 oas:truncate oas:rounded-sm oas:bg-muted oas:px-1.5 oas:font-mono oas:text-xs oas:leading-5 oas:text-foreground">
              {c.label}
            </span>
          ))}
          {chips.length === 0 ? <span className="oas:truncate oas:text-xs oas:text-muted-foreground">{note}</span> : null}
          {more > 0 ? <span className="oas:h-5 oas:shrink-0 oas:rounded-sm oas:px-1 oas:font-mono oas:text-xs oas:leading-5 oas:text-muted-foreground">+{more}</span> : null}
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="oas:w-96 oas:p-0" aria-label={`Data out of ${title}`}>
        {/* React events bubble out of the portal to the node; the canvas must not see them. */}
        {/* eslint-disable-next-line jsx-a11y/no-static-element-interactions */}
        <div onClick={stop} onKeyDown={stop} onPointerDown={stop} onMouseDown={stop} onDoubleClick={stop} onWheel={stop} className="oas:flex oas:max-h-96 oas:flex-col">
          <div className="oas:border-b oas:px-3 oas:py-2">
            <p className="oas:text-sm oas:font-medium">Data out of {title}</p>
            <p className="oas:text-xs oas:text-muted-foreground">{samples ? `Samples from the ${samples.label}. ` : ''}Click a field to copy its template.</p>
          </div>
          <div className="oas:flex oas:flex-col oas:gap-3 oas:overflow-auto oas:px-2 oas:py-2">
            {groups.map((g) => (
              <section key={g.id} aria-label={g.title} className="oas:flex oas:flex-col oas:gap-1">
                {groups.length > 1 ? <h4 className="oas:px-1 oas:text-xs oas:font-medium oas:text-muted-foreground">{g.title}</h4> : null}
                <DataTree nodes={g.nodes} samples={samples} onPick={pick} label={`Fields of ${g.title}`} verb="Copy" />
              </section>
            ))}
          </div>
          <p role="status" aria-live="polite" className="oas:border-t oas:px-3 oas:py-1.5 oas:font-mono oas:text-xs oas:text-muted-foreground oas:empty:hidden">
            {status}
          </p>
        </div>
      </PopoverContent>
    </Popover>
  );
}

/** A footer with nothing to read: a line on what the node does to the flow instead. */
export function FooterNote({ children }: { children: string }) {
  return (
    <span className="oas:flex oas:h-full oas:min-w-0 oas:items-center oas:gap-1 oas:px-2 oas:text-xs oas:text-muted-foreground" title={children}>
      <span className="oas:truncate">{children}</span>
    </span>
  );
}
