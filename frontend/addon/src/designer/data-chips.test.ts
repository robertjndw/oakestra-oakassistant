import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import type { WorkflowDefinition } from '../api/types';
import { outputsOf, triggerData } from './data';
import { fitChips, FOOTER_PX, stepChips, triggerChips } from './data-chips';

describe('card chips', () => {
  const catalog = catalogFixture();

  it('lists the fields asked of a model and the changes before the rest, and never state', () => {
    const labels = stepChips(outputsOf(catalog, { id: 'a', uses: 'agent', with: { tools: 'edit', output: { summary: 'string', risky: 'boolean' } } })).map((c) => c.label);
    expect(labels.slice(0, 3)).toEqual(['changes', 'summary', 'risky']);
    expect(labels).not.toContain('state');
    expect(labels).not.toContain('output');
    const wait = stepChips(outputsOf(catalog, { id: 'w', wait: { for: { go: [{ command: 'go' }] }, timeout: '1d' } })).map((c) => c.label);
    expect(wait).toEqual(['event', 'outcome']);
  });

  it('names what a trigger brings as people say it', () => {
    const issue: WorkflowDefinition = { name: 'x', triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }] } }], steps: [] };
    expect(triggerChips(triggerData(issue, catalog)).map((c) => c.label)).toEqual(['issue', 'event']);
    const both: WorkflowDefinition = { ...issue, triggers: [{ repository: { repositories: [], events: [{ event: 'issue.opened' }, { event: 'pull.opened' }] } }] };
    expect(triggerChips(triggerData(both, catalog)).map((c) => c.label)).toEqual(['issue or pull request', 'event']);
    const hook: WorkflowDefinition = { ...issue, triggers: [{ event: 'webhook.received' }] };
    expect(triggerChips(triggerData(hook, catalog)).map((c) => c.label)).toEqual(['event']);
  });

  it('fits as many chips as there is room for and counts the rest', () => {
    const chips = ['alpha', 'beta', 'gamma', 'delta', 'epsilon', 'zeta', 'eta', 'theta', 'iota', 'kappa'].map((label) => ({ label }));
    const { shown, more } = fitChips(chips);
    expect(shown.length).toBeGreaterThan(1);
    expect(shown.length + more).toBe(chips.length);
    expect(more).toBeGreaterThan(0);
    expect(fitChips(chips.slice(0, 2))).toEqual({ shown: chips.slice(0, 2), more: 0 });
    // A first name longer than the room is shown cut short, never left out for a lone "+1".
    expect(fitChips([{ label: 'x'.repeat(80) }, { label: 'y' }], FOOTER_PX)).toEqual({ shown: [{ label: 'x'.repeat(80) }], more: 1 });
  });
});
