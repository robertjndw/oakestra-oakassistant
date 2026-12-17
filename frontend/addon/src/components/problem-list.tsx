import { Alert, AlertDescription, AlertTitle, InlineCode } from '@oakestra/ui';
import { CircleAlertIcon, TriangleAlertIcon } from 'lucide-react';

import type { Problem } from '../api';

/** What a refused definition looks like in the backend's 422: `error.details.problems`. */
export function problemsOf(error: unknown): Problem[] {
  const body = (error as { body?: { error?: { details?: { problems?: unknown } } } } | null)?.body;
  const list = body?.error?.details?.problems;
  if (!Array.isArray(list)) return [];
  return (list as { path?: unknown; message?: unknown }[]).flatMap((p): Problem[] => (typeof p?.path === 'string' && typeof p?.message === 'string' ? [{ path: p.path, message: p.message }] : []));
}

/** Problems stop a save; warnings only say something. Each problem is shown with the path it is about. */
export function ProblemList({ problems, warnings = [], title = 'The definition has problems' }: { problems: Problem[]; warnings?: string[]; title?: string }) {
  return (
    <div className="oas:space-y-3">
      {problems.length > 0 ? (
        <Alert variant="destructive">
          <CircleAlertIcon aria-hidden />
          <AlertTitle>{title}</AlertTitle>
          <AlertDescription>
            <ul aria-label="Problems" className="oas:space-y-1">
              {problems.map((p, i) => (
                <li key={`${p.path}-${i}`}>
                  <InlineCode>{p.path || 'definition'}</InlineCode> {p.message}
                </li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}
      {warnings.length > 0 ? (
        <Alert variant="warning">
          <TriangleAlertIcon aria-hidden />
          <AlertTitle>{warnings.length === 1 ? 'A warning' : 'Warnings'}</AlertTitle>
          <AlertDescription>
            <ul aria-label="Warnings" className="oas:space-y-1">
              {warnings.map((w, i) => (
                <li key={`${w}-${i}`}>{w}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}
    </div>
  );
}
