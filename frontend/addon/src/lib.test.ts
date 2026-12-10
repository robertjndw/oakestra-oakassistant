import { describe, expect, it } from 'vitest';

import { formatSeconds, goDuration, parseGoDuration } from './lib';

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
