import type { DataGroup, DataNode, Samples } from '../data';
import { DataTree, nodeMatches } from '../data-tree';

/** The nodes `keep` accepts, with the parents on the way to them; the parents stay as headings. */
export function pruneNodes(nodes: readonly DataNode[], keep: (n: DataNode) => boolean): DataNode[] {
  return nodes.flatMap((n) => {
    const children = pruneNodes(n.children ?? [], keep);
    if (!keep(n) && children.length === 0) return [];
    return [{ ...n, ...(n.children ? { children } : {}) }];
  });
}

/** The groups that still hold something once pruned. */
export function pruneGroups(groups: readonly DataGroup[], keep: (n: DataNode) => boolean): DataGroup[] {
  return groups.map((g) => ({ ...g, nodes: pruneNodes(g.nodes, keep) })).filter((g) => g.nodes.length > 0);
}

/** Groups of data, each a heading and its tree, nearest source first as given; the search filters them all. */
export function DataGroups({
  groups,
  samples,
  query = '',
  onPick,
  canPick,
  verb,
  empty = 'Nothing to show here.',
}: {
  groups: readonly DataGroup[];
  samples?: Samples;
  query?: string;
  onPick?: (path: string) => void;
  canPick?: (n: DataNode) => boolean;
  verb?: string;
  empty?: string;
}) {
  const shown = groups.filter((g) => g.nodes.some((n) => nodeMatches(n, query)));
  if (shown.length === 0) return <p className="oas:p-2 oas:text-sm oas:text-muted-foreground">{query.trim() ? 'Nothing matches the search.' : empty}</p>;
  return (
    <div className="oas:flex oas:flex-col oas:gap-2">
      {shown.map((g) => (
        <section key={g.id} aria-label={g.title} className="oas:flex oas:flex-col">
          <h4 className="oas:px-1 oas:text-xs oas:font-medium oas:text-muted-foreground">{g.title}</h4>
          <DataTree nodes={g.nodes} samples={g.id === 'settings' ? undefined : samples} onPick={onPick} canPick={canPick} query={query} verb={verb} label={g.title} />
        </section>
      ))}
    </div>
  );
}

/** Says which run the sample values are from, when there are any. */
export function SamplesNote({ samples }: { samples?: Samples }) {
  if (!samples) return null;
  return <p className="oas:text-xs oas:text-muted-foreground">Sample values from the {samples.label}.</p>;
}
