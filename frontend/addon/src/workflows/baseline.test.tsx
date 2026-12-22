import { act, renderHook } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { useBaseline } from './baseline';

const v = (version: number) => ({ version });

describe('useBaseline', () => {
  it('follows the latest version while nothing is edited', () => {
    const { result, rerender } = renderHook(({ latest, dirty }) => useBaseline(latest, dirty), { initialProps: { latest: v(1), dirty: false } });
    rerender({ latest: v(2), dirty: false });
    expect(result.current.base.version).toBe(2);
    expect(result.current.stale).toBe(false);
  });

  it('keeps the version the edits started from, and says it is behind', () => {
    const { result, rerender } = renderHook(({ latest, dirty }) => useBaseline(latest, dirty), { initialProps: { latest: v(1), dirty: false } });
    rerender({ latest: v(1), dirty: true });
    rerender({ latest: v(2), dirty: true });
    expect(result.current.base.version).toBe(1);
    expect(result.current.stale).toBe(true);
  });

  it('moves to the latest only when asked, and then is no longer behind', () => {
    const { result, rerender } = renderHook(({ latest, dirty }) => useBaseline(latest, dirty), { initialProps: { latest: v(1), dirty: true } });
    rerender({ latest: v(2), dirty: true });
    act(() => result.current.adopt());
    expect(result.current.base.version).toBe(2);
    expect(result.current.stale).toBe(false);
  });

  it('takes the latest once the edits are gone', () => {
    const { result, rerender } = renderHook(({ latest, dirty }) => useBaseline(latest, dirty), { initialProps: { latest: v(1), dirty: true } });
    rerender({ latest: v(2), dirty: true });
    rerender({ latest: v(2), dirty: false });
    expect(result.current.base.version).toBe(2);
  });
});
