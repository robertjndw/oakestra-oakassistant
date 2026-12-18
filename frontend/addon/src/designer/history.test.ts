import { describe, expect, it } from 'vitest';

import { emptyHistory, record, redo, undo } from './history';

describe('history', () => {
  it('undoes and redoes, and a new edit drops what could have been redone', () => {
    let h = emptyHistory<number>();
    h = record(h, 1, undefined, 0);
    h = record(h, 2, undefined, 0);
    const back = undo(h, 3)!;
    expect(back.value).toBe(2);
    const again = redo(back.history, 2)!;
    expect(again.value).toBe(3);
    expect(record(back.history, 2, undefined, 0).future).toEqual([]);
    expect(undo(emptyHistory<number>(), 1)).toBeUndefined();
  });

  it('makes a run of edits to one field a single step', () => {
    let h = emptyHistory<string>();
    h = record(h, 'a', 'name', 0);
    h = record(h, 'ab', 'name', 100);
    h = record(h, 'abc', 'name', 200);
    expect(h.past).toEqual(['a']);
    h = record(h, 'abcd', 'other', 300);
    expect(h.past).toEqual(['a', 'abcd']);
    h = record(h, 'x', 'other', 5000);
    expect(h.past).toHaveLength(3);
  });
});
