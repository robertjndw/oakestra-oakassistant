import { Button, Collapsible, CollapsibleContent, CollapsibleTrigger, Input, Popover, PopoverContent, PopoverTrigger } from '@oakestra/ui';
import { ChevronRightIcon } from 'lucide-react';
import { type SyntheticEvent, useState } from 'react';

import type { RunStep } from '../api/types';
import { titleOf } from './catalog';
import { useDesigner, usePopup } from './context';
import { dataAt, type DataGroup, type DataNode, outputsOf, triggerData } from './data';
import { DataTree } from './data-tree';
import { DataGroups } from './inspector/data-groups';
import type { Slot } from './layout';
import { stepAt } from './model';
import { stateText } from './run-overlay';
import { ValueFields } from './value-view';

const ITEM_TYPES = new Set(['item', 'issue', 'pull']);
// Types with readable values. The others (a vetted triage, a plan) are only passed on whole, so they rank last.
const READABLE = /^(string|integer|number|boolean|login|branch|repository|any|data|comment|event|list<.*|map<.*)$/;

// Lower comes first: what later steps read most (the item, the change set, the fields asked of a model), then the rest.
function rank(n: DataNode): number {
  if (ITEM_TYPES.has(n.type)) return 0;
  if (n.name === 'changes') return 1;
  if (n.name === 'outcome') return 4;
  if (READABLE.test(n.type)) return 3;
  return 5;
}

/** The names of a step's outputs, most used first. Declared output fields replace `output`, and `state` is left out because every step has it. */
export function outputNames(nodes: readonly DataNode[]): string[] {
  const flat = nodes.flatMap((n): { node: DataNode; rank: number }[] => {
    if (n.name === 'state') return [];
    if (n.name === 'output' && n.children?.length) return n.children.map((c) => ({ node: c, rank: 2 }));
    return [{ node: n, rank: rank(n) }];
  });
  // A stable sort keeps the catalog's order within a rank.
  return flat.sort((a, b) => a.rank - b.rank).map((x) => x.node.name);
}

/** Monospace at 12px is close to 7.3px a character, so this stays within a card's width. */
export const MAX_CHARS = 33;

/** A step's data as an object: `triage { type, labels, +8 }`, with as many names as fit. */
export function objectText(id: string, names: readonly string[], max = MAX_CHARS): string {
  for (let n = names.length; n > 0; n--) {
    const more = names.length - n;
    const text = `${id} { ${names.slice(0, n).join(', ')}${more > 0 ? `, +${more}` : ''} }`;
    if (text.length <= max) return text;
  }
  return id;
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

/** The outputs, outcome and event of the step above an edge, from the run on the canvas. */
function RunGiven({ title, row, label }: { title: string; row: RunStep | undefined; label: string }) {
  const ran = row !== undefined && row.state !== 'pending';
  const given: Record<string, unknown> = ran ? { ...row.outputs } : {};
  if (ran && row.outcome && !('outcome' in given)) given.outcome = row.outcome;
  if (ran && row.event && Object.keys(row.event).length > 0) given.event = row.event;
  return (
    <>
      <div className="oas:border-b oas:px-3 oas:py-2">
        <p className="oas:text-sm oas:font-medium">Output of {title}</p>
        <p className="oas:text-xs oas:text-muted-foreground">{ran ? stateText(row.state) : 'This step did not run in this round.'}</p>
      </div>
      {ran ? (
        <div className="oas:overflow-auto oas:px-3 oas:py-2">
          {Object.keys(given).length > 0 ? <ValueFields values={given} label={label} /> : <p className="oas:text-xs oas:text-muted-foreground">No output.</p>}
        </div>
      ) : null}
    </>
  );
}

/**
 * The label on an edge: what the node above added. A click lists every field the steps below can
 * read, newest first, and choosing one copies its template. Clicks and keys stop here, or the canvas
 * would select and pan.
 */
export function EdgeData({ from, slot }: { from: string; slot?: Slot }) {
  const { def, catalog, samples, run } = useDesigner();
  const [open, setPopup, replaced] = usePopup(`edge:${from}:${slot ? `${slot.list}[${slot.index}]` : ''}`);
  const [query, setQuery] = useState('');
  const [status, setStatus] = useState('');
  // The canvas can close the pop-up without the Popover being told, so the text is cleared by the state, not by the event.
  const [wasOpen, setWasOpen] = useState(open);
  if (wasOpen !== open) {
    setWasOpen(open);
    if (!open) {
      setQuery('');
      setStatus('');
    }
  }
  const step = from === 'triggers' || from === 'run' ? undefined : stepAt(def, from);
  let text: string;
  let title: string;
  if (from === 'triggers') {
    text = triggerData(def, catalog).map((g) => (g.id === 'item' ? g.title.toLowerCase() : g.id)).join(', ');
    title = 'the trigger';
  } else if (from === 'run') {
    const given = dataAt(def, catalog, slot ? `${slot.list}[${slot.index}]` : 'finally[0]').find((g) => g.id === 'run');
    text = objectText('run', given?.nodes.map((n) => n.name) ?? []);
    title = 'the run';
  } else {
    const names = step ? outputNames(outputsOf(catalog, step)) : [];
    // A step with nothing but its state gets no label.
    if (!step || step.end || names.length === 0) return null;
    text = objectText(step.id ?? '', names);
    title = `${titleOf(catalog, step).title}${step.id ? ` (${step.id})` : ''}`;
  }
  // There is nothing to edit on a run's canvas, so the label opens the step's values instead of templates to copy.
  const row = run && step ? run.rowOf(from) : undefined;
  const ran = row !== undefined && row.state !== 'pending';
  const groups = open && !(run && step) ? dataAt(def, catalog, slot ? `${slot.list}[${slot.index}]` : undefined) : [];
  // Steps inside a branch or repeat may not be readable further down, so the group can be missing.
  const own = groups.find((g) => g.id === (step ? `step:${step.id}` : from === 'run' ? 'run' : 'item')) ?? groups[0];
  const rest = groups.filter((g) => g !== own);
  const pick = (path: string) => {
    const template = `{{ ${path} }}`;
    void copy(template).then((ok) => setStatus(ok ? `Copied ${template}` : `Could not copy. The template is ${template}`));
  };
  const tree = (g: DataGroup) => <DataTree nodes={g.nodes} samples={samples} onPick={pick} label={`Fields of ${g.title}`} verb="Copy" />;
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setPopup(next);
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={`Data from ${title}: ${text}${run && step && !ran ? ', not reached' : ''}`}
          title={run && step ? (ran ? 'Show the output' : 'This step did not run in this round') : 'Show this data'}
          onClick={stop}
          onKeyDown={stop}
          className={`oas:block oas:rounded-full oas:border oas:bg-background oas:px-2 oas:font-mono oas:text-xs oas:leading-5 oas:whitespace-nowrap oas:text-muted-foreground oas:hover:bg-accent oas:hover:text-foreground oas:focus-visible:ring-2 oas:focus-visible:ring-ring oas:focus-visible:outline-none${run && step && !ran ? ' oas:border-dashed oas:opacity-60' : ''}`}
        >
          {text}
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="center"
        className="oas:w-96 oas:p-0"
        aria-label={`Data from ${title}`}
        onCloseAutoFocus={(e) => {
          if (replaced) e.preventDefault();
        }}
      >
        {/* React events bubble out of the portal to the canvas, which must not see them. */}
        {/* eslint-disable-next-line jsx-a11y/no-static-element-interactions */}
        <div onClick={stop} onKeyDown={stop} onPointerDown={stop} onMouseDown={stop} onDoubleClick={stop} onWheel={stop} className="oas:flex oas:max-h-[28rem] oas:flex-col">
          {run && step ? (
            <RunGiven title={title} row={row} label={step.id ?? 'outputs'} />
          ) : (
            <>
              <div className="oas:flex oas:flex-col oas:gap-2 oas:border-b oas:px-3 oas:py-2">
                <div>
                  <p className="oas:text-sm oas:font-medium">Data from {title}</p>
                  <p className="oas:text-xs oas:text-muted-foreground">{samples ? `Samples from the ${samples.label}. ` : ''}Click a field to copy its template.</p>
                </div>
                <Input aria-label="Search fields" placeholder="Search all data available here" value={query} onChange={(e) => setQuery(e.target.value)} autoComplete="off" />
              </div>
              <div className="oas:flex oas:flex-col oas:gap-1 oas:overflow-auto oas:px-2 oas:py-2">
                {query.trim() ? (
                  <DataGroups groups={groups} samples={samples} query={query} onPick={pick} verb="Copy" />
                ) : (
                  <>
                    {own ? tree(own) : null}
                    {rest.length > 0 ? <p className="oas:mt-2 oas:px-1 oas:text-xs oas:text-muted-foreground">Also available here</p> : null}
                    {rest.map((g) => (
                      <Collapsible key={g.id}>
                        <CollapsibleTrigger asChild>
                          <Button type="button" variant="ghost" size="sm" className="oas:group oas:w-full oas:justify-start">
                            <ChevronRightIcon aria-hidden className="oas:group-data-[state=open]:rotate-90" />
                            {g.title}
                          </Button>
                        </CollapsibleTrigger>
                        <CollapsibleContent>{tree(g)}</CollapsibleContent>
                      </Collapsible>
                    ))}
                  </>
                )}
              </div>
              <p role="status" aria-live="polite" className="oas:border-t oas:px-3 oas:py-1.5 oas:font-mono oas:text-xs oas:text-muted-foreground oas:empty:hidden">
                {status}
              </p>
            </>
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}
