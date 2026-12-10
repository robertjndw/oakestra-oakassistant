import { describe, expect, it } from 'vitest';

import { decidedFields, decisionTime, formatSeconds, goDuration, parseGoDuration, usageLine } from './lib';

describe('Go durations', () => {
  it('parses what time.ParseDuration accepts and nothing else', () => {
    const cases: [string, number | null][] = [
      ['90s', 90],
      ['1m0s', 60],
      ['1h30m', 5400],
      ['1.5h', 5400],
      ['500ms', 0.5],
      ['0', 0],
      ['', null],
      ['10', null],
      ['10 m', null],
      ['m', null],
      ['1d', null],
    ];
    for (const [text, want] of cases) expect(parseGoDuration(text), text).toBe(want);
  });

  it('writes the shortest form and reads back the same seconds', () => {
    for (const [seconds, text] of [
      [15, '15s'],
      [60, '1m'],
      [90, '1m30s'],
      [3600, '1h'],
      [28800, '8h'],
    ] as const) {
      expect(goDuration(seconds)).toBe(text);
      expect(parseGoDuration(text)).toBe(seconds);
    }
  });

  it('formats for people', () => {
    expect(formatSeconds(15)).toBe('15 s');
    expect(formatSeconds(120)).toBe('2 min');
    expect(formatSeconds(3600)).toBe('1 h');
    expect(formatSeconds(5400)).toBe('1 h 30 min');
  });
});

describe('decidedFields', () => {
  const block = { model: 'judge', depth: 'thorough' as const, duration_ms: 800, threshold: 0.7 };
  it('names only the fields in the block', () => {
    expect(decidedFields({ ...block, severity: { high: 0.8 } })).toBe('Severity');
    expect(decidedFields({ ...block, type: { bug: 0.9 }, labels: { ui: 0.8 } })).toBe('Type and labels');
    expect(decidedFields({ ...block, type: {}, labels: {}, missing: {} })).toBe('Type, labels and missing information');
  });
});

describe('decisionTime', () => {
  it('keeps milliseconds readable', () => {
    expect(decisionTime(0)).toBe('under 1 ms');
    expect(decisionTime(140.4)).toBe('140 ms');
    expect(decisionTime(2345)).toBe('2.3 s');
  });
});

describe('usageLine', () => {
  const limits = { max_steps: 80, token_ceiling: 5_800_000, request_ceiling: 160, context_tokens: 128_000, max_completion_tokens: 8192 };
  const usage = (steps: number, tokens: number) => ({ requests: 1, steps, prompt_tokens: tokens - 100, completion_tokens: 100 });

  it.each([
    ['steps of the limit and tokens', { llm_usage: usage(39, 706_800), limits }, false, '39 of 80 steps, 706.8K tokens'],
    ['the token ceiling in the detail', { llm_usage: usage(39, 706_800), limits }, true, '39 of 80 steps, 706.8K of 5.8M tokens'],
    ['tokens only before the runner delivered a result', { llm_usage: usage(0, 4800), limits }, false, '4.8K tokens'],
    ['steps without limits', { llm_usage: usage(3, 900), limits: undefined }, true, '3 steps, 900 tokens'],
    ['nothing before the job ran', { llm_usage: { requests: 0, steps: 0, prompt_tokens: 0, completion_tokens: 0 }, limits }, true, null],
  ])('shows %s', (_, job, ceiling, want) => {
    expect(usageLine(job, ceiling)).toBe(want);
  });
});
