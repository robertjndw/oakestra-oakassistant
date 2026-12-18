import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { outputsOf } from './data';
import { MAX_CHARS, objectText, outputNames } from './edge-data';

describe('the data on an edge', () => {
  const catalog = catalogFixture();

  it('names the changes and the fields asked of a model before the rest, and never state', () => {
    const names = outputNames(outputsOf(catalog, { id: 'a', uses: 'agent.run', with: { tools: 'edit', output: { summary: 'string', risky: 'boolean' } } }));
    expect(names.slice(0, 3)).toEqual(['changes', 'summary', 'risky']);
    expect(names).not.toContain('state');
    expect(names).not.toContain('output');
    expect(outputNames(outputsOf(catalog, { id: 'w', wait: { for: { go: [{ command: 'go' }] }, timeout: '1d' } }))).toEqual(['event', 'outcome']);
  });

  it('writes an object with as many names as fit and counts the rest', () => {
    expect(objectText('comment', ['comment', 'url'])).toBe('comment { comment, url }');
    const long = objectText('triage', ['type', 'confidence', 'labels', 'assignee', 'duplicates']);
    expect(long).toBe('triage { type, confidence, +3 }');
    expect(long.length).toBeLessThanOrEqual(MAX_CHARS);
    expect(objectText('x'.repeat(40), ['a'])).toBe('x'.repeat(40));
  });
});
