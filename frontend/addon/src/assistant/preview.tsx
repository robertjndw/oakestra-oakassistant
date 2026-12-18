import { useMemo } from 'react';

import type { Catalog, Problem, WorkflowDefinition } from '../api/types';
import Canvas from '../designer/canvas';
import { type DesignerActions, DesignerProvider } from '../designer/context';
import { layoutDefinition } from '../designer/layout';
import { mapProblems } from '../designer/problems';

const NO_ACTIONS: DesignerActions = {
  select: () => undefined,
  add: () => undefined,
  drop: () => undefined,
  describe: () => '',
  change: () => undefined,
};

/** The designer's canvas with nothing to edit. Loaded lazily by the view, since React Flow is most of the weight. */
export default function Preview({ definition, catalog, problems, selected, onSelect, label }: { definition: WorkflowDefinition; catalog: Catalog; problems: Problem[]; selected?: string; onSelect: (key: string | undefined) => void; label: string }) {
  const layout = useMemo(() => layoutDefinition(definition), [definition]);
  const mapped = useMemo(() => mapProblems(definition, problems), [definition, problems]);
  const actions = useMemo(() => ({ ...NO_ACTIONS, select: onSelect }), [onSelect]);
  return (
    <DesignerProvider value={{ def: definition, catalog, problems: mapped, selected, readOnly: true, actions }}>
      <div role="region" aria-label={label} className="oas:size-full">
        <Canvas layout={layout} />
      </div>
    </DesignerProvider>
  );
}
