import { cn } from '@oakestra/ui';
import { CircleCheckIcon, CircleXIcon } from 'lucide-react';

import type { Check } from '../api';

/**
 * The lines of a verification: one per check with a pass or fail icon, its message and, for a
 * failing one, how to fix it. The backend's texts are shown as they are.
 */
export function CheckList({ checks, className }: { checks: Check[]; className?: string }) {
  if (checks.length === 0) return null;
  return (
    <ul className={cn('oas:space-y-2', className)} aria-label="Checks">
      {checks.map((check) => (
        <li key={check.id} className="oas:flex oas:gap-2 oas:text-sm" data-check={check.id}>
          {check.ok ? (
            <CircleCheckIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-success" aria-hidden />
          ) : (
            <CircleXIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-destructive" aria-hidden />
          )}
          <div className="oas:min-w-0">
            <p>
              <span className="oas:sr-only">{check.ok ? 'Passed: ' : 'Failed: '}</span>
              {check.message}
            </p>
            {!check.ok && check.hint ? (
              <p className="oas:text-muted-foreground">
                <span className="oas:font-medium oas:text-foreground">How to fix: </span>
                {check.hint}
              </p>
            ) : null}
          </div>
        </li>
      ))}
    </ul>
  );
}
