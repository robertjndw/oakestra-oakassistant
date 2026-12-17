import { fireEvent } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { Harness, render, stubFlowDom } from '../../test/designer-harness';
import { templateDefinition } from '../../test/fixtures';
import userEvent from '@testing-library/user-event';
import { screen } from '@testing-library/react';
import { hiddenSteps } from './layout';
import { listSteps } from './model';
import type { WorkflowDefinition } from '../api/types';

stubFlowDom();

describe.each(['review', 'triage', 'enrichment', 'fix-issue', 'alert-to-issue', 'weekly-docs', 'question-to-chat'])('the %s template in the designer', (id) => {
  it('is shown, every node can be opened, and nothing changes until the user edits', async () => {
    const def = templateDefinition(id);
    const original = structuredClone(def);
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={def} onChange={(d) => seen.push(d)} />);
    await screen.findByRole('region', { name: 'Workflow designer' });
    const steps = listSteps(def).map((e) => e.path);
    // What the settings switch off is left out until asked for; everything else is drawn from the start.
    const hidden = [...hiddenSteps(def)];
    const under = (path: string) => hidden.some((h) => path === h || path.startsWith(`${h}.`));
    for (const path of steps) expect(document.querySelector(`[data-id="step:${path}"]`), path).toSatisfy((n) => (n === null) === under(path));
    if (hidden.length > 0) fireEvent.click(screen.getByRole('button', { name: `Show ${hidden.length} switched-off ${hidden.length === 1 ? 'step' : 'steps'}` }));
    for (const path of steps) expect(document.querySelector(`[data-id="step:${path}"]`), path).not.toBeNull();
    for (const node of document.querySelectorAll('.react-flow__node')) {
      const id = node.getAttribute('data-id') ?? '';
      if (/^(step|trigger):/.test(id) || id === 'condition') fireEvent.click(node);
      // Opening a node renders its form, which must not write anything back.
      expect(seen, id).toHaveLength(0);
    }
    expect(def).toEqual(original);
  });

  it('saves as it was loaded plus exactly the edit that was made', async () => {
    const def = templateDefinition(id);
    const seen: WorkflowDefinition[] = [];
    render(<Harness initial={def} onChange={(d) => seen.push(d)} />);
    const user = userEvent.setup();
    const name = await screen.findByRole('textbox', { name: 'Name' });
    await user.clear(name);
    await user.type(name, 'X');
    expect(seen[seen.length - 1]).toEqual({ ...templateDefinition(id), name: 'X' });
  });
});
