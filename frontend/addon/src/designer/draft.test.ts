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
