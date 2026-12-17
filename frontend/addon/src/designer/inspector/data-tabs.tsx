import { Input, Tabs, TabsContent, TabsList, TabsTrigger } from '@oakestra/ui';
import { type ReactNode, useState } from 'react';

import type { DataGroup, Samples } from '../data';
import { DataGroups, SamplesNote } from './data-groups';
import { templateOf } from './value-picker';

/**
 * Data as a reader looks it up: grouped, searchable, with samples. Choosing a field copies its
 * template, ready to paste into an input, and says so.
 */
export function DataPanel({ groups, samples, intro, empty }: { groups: readonly DataGroup[]; samples?: Samples; intro: string; empty: string }) {
  const [query, setQuery] = useState('');
  const [copied, setCopied] = useState<string>();
  const copy = (path: string) => {
    const text = templateOf(path);
    // A browser without clipboard access still gets told the text to type.
    void navigator.clipboard?.writeText(text).catch(() => undefined);
    setCopied(text);
  };
  return (
    <div className="oas:flex oas:flex-col oas:gap-2">
      <p className="oas:text-sm oas:text-muted-foreground">{intro}</p>
      <Input aria-label="Search fields" placeholder="Search" value={query} onChange={(e) => setQuery(e.target.value)} autoComplete="off" />
      <SamplesNote samples={samples} />
      <p role="status" className="oas:min-h-4 oas:text-xs oas:text-muted-foreground">
        {copied ? `Copied ${copied}. Paste it into an input.` : ''}
      </p>
      <DataGroups groups={groups} samples={samples} query={query} onPick={copy} verb="Copy" empty={empty} />
    </div>
  );
}

/** A selected node's views: how it is configured, what it can read and what it gives the steps after it. */
export function InspectorTabs({ configure, input, output }: { configure: ReactNode; input?: ReactNode; output: ReactNode }) {
  return (
    <Tabs defaultValue="configure" className="oas:flex oas:flex-col oas:gap-3">
      <TabsList variant="segmented" aria-label="Views of the selection">
        <TabsTrigger value="configure">Configure</TabsTrigger>
        {input ? <TabsTrigger value="input">Input</TabsTrigger> : null}
        <TabsTrigger value="output">Output</TabsTrigger>
      </TabsList>
      <TabsContent value="configure">{configure}</TabsContent>
      {input ? <TabsContent value="input">{input}</TabsContent> : null}
      <TabsContent value="output">{output}</TabsContent>
    </Tabs>
  );
}
