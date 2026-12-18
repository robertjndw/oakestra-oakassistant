import { createFakeBackend, type FakeRoutes, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { TooltipProvider } from '@oakestra/ui';
import { fireEvent, screen } from '@testing-library/react';
import { type ReactElement, type ReactNode, useState } from 'react';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { beforeAll, vi } from 'vitest';

import Designer from '../src/designer/designer';
import type { Problem, WorkflowDefinition } from '../src/api/types';
import type { Samples } from '../src/designer/data';
import { catalogFixture } from './designer';

// jsdom has none of the browser APIs React Flow measures with.
export function stubFlowDom() {
  beforeAll(() => {
  class RO {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal('ResizeObserver', RO);
  vi.stubGlobal('DOMMatrixReadOnly', class { m22 = 1; constructor() {} });
  });
}

export function Harness({
  initial,
  readOnly = false,
  problems = [],
  onChange,
  samples,
  tools,
  actions,
}: {
  initial: WorkflowDefinition;
  readOnly?: boolean;
  problems?: Problem[];
  onChange?: (d: WorkflowDefinition) => void;
  samples?: Samples;
  tools?: ReactNode;
  actions?: ReactNode;
}) {
  const [def, setDef] = useState(initial);
  const [past, setPast] = useState<WorkflowDefinition[]>([]);
  const [future, setFuture] = useState<WorkflowDefinition[]>([]);
  return (
    <TooltipProvider>
      <Designer
        definition={def}
        catalog={catalogFixture()}
        problems={problems}
        samples={samples}
        tools={tools}
        actions={actions}
        readOnly={readOnly}
        canUndo={past.length > 0}
        canRedo={future.length > 0}
        onUndo={() => {
          const prev = past[past.length - 1];
          if (!prev) return;
          setFuture([def, ...future]);
          setPast(past.slice(0, -1));
          setDef(prev);
        }}
        onRedo={() => {
          const next = future[0];
          if (!next) return;
          setPast([...past, def]);
          setFuture(future.slice(1));
          setDef(next);
        }}
        onChange={(next) => {
          setPast([...past, def]);
          setFuture([]);
          setDef(next);
          onChange?.(next);
        }}
      />
    </TooltipProvider>
  );
}

/** The designer reads repositories, accounts and integrations for its forms, so it needs a host; `routes` replace the empty answers. */
export function render(ui: ReactElement, routes: FakeRoutes = {}) {
  const backend = createFakeBackend({ 'GET /v1/repositories': () => [], 'GET /v1/connections': () => [], 'GET /v1/integrations': () => [], ...routes });
  return { ...renderInHost(ui, { addon: { addonId: ADDON_ID }, backend, path: '/', route: '/' }), backend };
}


// jsdom gives d3's mousedown handler no window, so a node is picked with a bare click instead.
export const pick = async (name: string) => {
  const node = await screen.findByRole('group', { name });
  fireEvent.click(node);
  node.focus();
};
