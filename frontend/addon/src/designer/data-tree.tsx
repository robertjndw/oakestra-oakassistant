import { Button, Input } from '@oakestra/ui';
import { ChevronDownIcon, ChevronRightIcon } from 'lucide-react';
import { useState } from 'react';

import { type DataNode, PATH_SEGMENT, type Samples, sampleOf, typeWords } from './data';

/** What a path typed below open data is: the element of a map, else the same open data. */
function openChild(node: DataNode): DataNode {
  const type = /^map<(.+)>$/.exec(node.type)?.[1] ?? node.type;
  return { path: `${node.path}.*`, name: '*', type, description: node.description };
}

const SAMPLE_CHARS = 60;

/** A run's value as one short line of text; React escapes it, so a value is never read as markup. */
export function sampleText(value: unknown): string | undefined {
  if (value === undefined) return undefined;
  const text = typeof value === 'string' ? JSON.stringify(value) : (JSON.stringify(value) ?? typeof value);
  return text.length > SAMPLE_CHARS ? `${text.slice(0, SAMPLE_CHARS - 1)}…` : text;
}

/** True when the node or anything below it mentions every word of the query. */
export function nodeMatches(n: DataNode, query: string): boolean {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return true;
  const own = `${n.path} ${n.description} ${typeWords(n.type)}`.toLowerCase();
  return words.every((w) => own.includes(w)) || (n.children ?? []).some((c) => nodeMatches(c, query));
}

interface TreeOptions {
  samples?: Samples;
  onPick?: (path: string) => void;
  /** Rows it returns false for are shown but cannot be picked. */
  canPick?: (n: DataNode) => boolean;
  query: string;
  /** The word on a row's pick button, for its accessible name: "Copy", "Insert", "Use". */
  verb: string;
}

function OpenPath({ node, onPick, verb }: { node: DataNode; onPick: (path: string) => void; verb: string }) {
  const [inside, setInside] = useState('');
  const rest = inside.trim().replace(/^\.+|\.+$/g, '');
  const unreadable = rest !== '' && !rest.split('.').every((s) => PATH_SEGMENT.test(s));
  return (
    <form
      className="oas:ml-6 oas:flex oas:flex-wrap oas:gap-1.5 oas:py-1"
      onSubmit={(e) => {
        e.preventDefault();
        e.stopPropagation();
        if (rest === '' || unreadable) return;
        onPick(`${node.path}.${rest}`);
        setInside('');
      }}
    >
      <Input aria-label={`Path inside ${node.path}`} placeholder="Path inside, such as alert.title" value={inside} onChange={(e) => setInside(e.target.value)} autoComplete="off" aria-invalid={unreadable || undefined} className="oas:h-7 oas:w-auto oas:flex-1 oas:text-xs" />
      <Button type="submit" variant="outline" size="sm" disabled={rest === '' || unreadable}>
        {verb}
      </Button>
      {unreadable ? <p className="oas:w-full oas:text-xs oas:text-destructive">A path can only name keys of letters, digits, _ and -, with dots between them.</p> : null}
    </form>
  );
}

function Row({ node, depth, opts }: { node: DataNode; depth: number; opts: TreeOptions }) {
  const searching = opts.query.trim() !== '';
  const [expanded, setExpanded] = useState(false);
  const children = (node.children ?? []).filter((c) => nodeMatches(c, opts.query));
  const hasChildren = children.length > 0 || (node.open === true && opts.onPick !== undefined);
  const isOpen = hasChildren && (expanded || (searching && children.length > 0));
  const sample = sampleText(sampleOf(opts.samples, node.path));
  const value = node.setting ? sampleText(node.setting.value) : undefined;
  const below = node.open ? openChild(node) : undefined;
  const typeable = below !== undefined && opts.onPick !== undefined && (opts.canPick?.(below) ?? true);
  const pickable = opts.onPick !== undefined && (opts.canPick?.(node) ?? true);
  const listId = `data-tree-${node.path.replace(/[^\w-]/g, '_')}`;
  return (
    <li className="oas:flex oas:flex-col">
      <div className="oas:flex oas:items-start oas:gap-1 oas:rounded-sm oas:py-0.5 oas:hover:bg-accent/50" style={{ paddingLeft: `${depth * 0.75}rem` }}>
        {hasChildren ? (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="oas:size-6 oas:shrink-0"
            aria-expanded={isOpen}
            aria-controls={listId}
            aria-label={`${isOpen ? 'Collapse' : 'Expand'} ${node.path}`}
            onClick={() => setExpanded(!isOpen)}
          >
            {isOpen ? <ChevronDownIcon aria-hidden /> : <ChevronRightIcon aria-hidden />}
          </Button>
        ) : (
          <span className="oas:size-6 oas:shrink-0" aria-hidden />
        )}
        <div className="oas:flex oas:min-w-0 oas:flex-1 oas:flex-col">
          <div className="oas:flex oas:items-baseline oas:gap-2">
            {pickable ? (
              <button
                type="button"
                onClick={() => opts.onPick?.(node.path)}
                aria-label={`${opts.verb} ${node.path}`}
                title={node.path}
                className="oas:truncate oas:rounded-sm oas:text-left oas:font-mono oas:text-xs oas:underline-offset-2 oas:hover:underline oas:focus-visible:ring-2 oas:focus-visible:ring-ring oas:focus-visible:outline-none"
              >
                {node.name}
              </button>
            ) : (
              <span className="oas:truncate oas:font-mono oas:text-xs" title={node.path}>
                {node.name}
              </span>
            )}
            <span className="oas:shrink-0 oas:text-xs oas:text-muted-foreground">{typeWords(node.type)}</span>
          </div>
          {node.description ? <span className="oas:text-xs oas:text-muted-foreground">{node.description}</span> : null}
          {node.enum?.length ? <span className="oas:text-xs oas:text-muted-foreground">One of: {node.enum.join(', ')}</span> : null}
          {value !== undefined ? (
            <span className="oas:truncate oas:font-mono oas:text-xs oas:text-muted-foreground" title={value}>
              Value: {value}
            </span>
          ) : null}
          {sample !== undefined ? (
            <span className="oas:truncate oas:font-mono oas:text-xs oas:text-muted-foreground" title={sample}>
              Sample: {sample}
            </span>
          ) : null}
        </div>
      </div>
      {isOpen ? (
        <ul id={listId} aria-label={`Fields of ${node.path}`} className="oas:flex oas:flex-col">
          {children.map((c) => (
            <Row key={c.path} node={c} depth={depth + 1} opts={opts} />
          ))}
          {typeable && opts.onPick ? (
            <li style={{ paddingLeft: `${depth * 0.75}rem` }}>
              <OpenPath node={node} onPick={opts.onPick} verb={opts.verb} />
            </li>
          ) : null}
        </ul>
      ) : null}
    </li>
  );
}

/**
 * Data a step can read or gives out, as a tree: each field with its type in words, what it means,
 * the values it can take and, when a run is known, what it held there. Nested fields start collapsed
 * (a search opens what matches). Below open data (a webhook's body) a path can be typed.
 */
export function DataTree({
  nodes,
  samples,
  onPick,
  label,
  query = '',
  canPick,
  verb = 'Use',
}: {
  nodes: readonly DataNode[];
  samples?: Samples;
  onPick?: (path: string) => void;
  label: string;
  query?: string;
  canPick?: (n: DataNode) => boolean;
  verb?: string;
}) {
  const shown = nodes.filter((n) => nodeMatches(n, query));
  if (shown.length === 0) return null;
  const opts: TreeOptions = { samples, onPick, canPick, query, verb };
  return (
    <ul aria-label={label} className="oas:flex oas:flex-col">
      {shown.map((n) => (
        <Row key={n.path} node={n} depth={0} opts={opts} />
      ))}
    </ul>
  );
}
