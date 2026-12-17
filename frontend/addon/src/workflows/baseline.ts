import { useEffect, useState } from 'react';

/**
 * The version of a workflow an editor started from. The page's query moves on when somebody else (or
 * another tab of this page) saves; an editor with edits must not be reset by that, so it keeps its own
 * version and says it is out of date instead. A clean editor follows the page.
 */
export function useBaseline<T extends { version: number }>(latest: T, dirty: boolean) {
  const [base, setBase] = useState(latest);
  // Derived during render rather than in an effect: a clean editor never shows a stale base, not even for one frame.
  if (!dirty && base !== latest) setBase(latest);
  return {
    base,
    /** A newer version exists and there are edits that would be lost by moving to it. */
    stale: dirty && base.version !== latest.version,
    adopt: (next: T = latest) => setBase(next),
  };
}

/** Asks the browser to confirm before the tab is closed or reloaded while edits are unsaved. */
export function useUnsavedWarning(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [dirty]);
}
