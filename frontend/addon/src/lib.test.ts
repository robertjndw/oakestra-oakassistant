import { describe, expect, it } from 'vitest';

import { decidedFields, decisionTime, formatOffset, formatSeconds, goDuration, parseGoDuration, splitEvent } from './lib';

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

describe('job log lines', () => {
  it('takes the source off a stored event and leaves other text whole', () => {
    expect(splitEvent('server: Queued.')).toEqual({ source: 'server', text: 'Queued.' });
    expect(splitEvent('runner: Agent started with model m.')).toEqual({ source: 'runner', text: 'Agent started with model m.' });
    expect(splitEvent('The job was queued.')).toEqual({ text: 'The job was queued.' });
    expect(splitEvent('serverless: no')).toEqual({ text: 'serverless: no' });
  });

  it('formats offsets as a clock that grows an hour field only when needed', () => {
    const cases: [number, string][] = [
      [0, '+0:00'],
      [-5, '+0:00'],
      [65_400, '+1:05'],
      [3_599_999, '+59:59'],
      [3_723_000, '+1:02:03'],
    ];
    for (const [ms, want] of cases) expect(formatOffset(ms), String(ms)).toBe(want);
  });
});
