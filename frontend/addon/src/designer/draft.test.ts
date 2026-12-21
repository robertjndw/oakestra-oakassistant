import { describe, expect, it } from 'vitest';

import { sameJson } from './draft';

describe('sameJson', () => {
  it('ignores the order of object keys at any depth', () => {
    expect(sameJson({ a: 1, b: { c: [1, { x: 1, y: 2 }], d: null } }, { b: { d: null, c: [1, { y: 2, x: 1 }] }, a: 1 })).toBe(true);
  });

  it('keeps the order of arrays and tells values apart', () => {
    expect(sameJson({ a: [1, 2] }, { a: [2, 1] })).toBe(false);
    expect(sameJson({ a: 1 }, { a: '1' })).toBe(false);
    expect(sameJson({ a: 1 }, { a: 1, b: undefined })).toBe(true);
    expect(sameJson({ a: 1 }, { a: 1, b: null })).toBe(false);
  });
});

describe('the server writing of pause steps', () => {
  it('takes a wait message and a delay back in the server key order as the same draft', () => {
    const designer = { id: 'ask', wait: { message: 'Go?', for: { yes: [{ event: 'dashboard.answered' }] }, timeout: '1d' } };
    const server = { wait: { for: { yes: [{ event: 'dashboard.answered' }] }, timeout: '1d', message: 'Go?' }, id: 'ask' };
    expect(sameJson(designer, server)).toBe(true);
    expect(sameJson({ id: 'p', delay: '2d' }, { delay: '2d', id: 'p' })).toBe(true);
    expect(sameJson({ id: 'p', delay: '48h' }, { id: 'p', delay: '2d' })).toBe(false);
  });
});
