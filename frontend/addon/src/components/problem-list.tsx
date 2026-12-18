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

// The server starts a warning about one place with that place's path ("steps[2]: ..."); one about the whole workflow has none.
const WARNING_PATH = /^((?:steps|finally|triggers|if)[^\s:]*): ([\s\S]+)$/;

/** Problems stop a save; warnings only say something. Each is shown with where it is: `where`'s words, else its path. */
export function ProblemList({ problems, warnings = [], title = 'The workflow has problems', where }: { problems: Problem[]; warnings?: string[]; title?: string; where?: (problem: Problem) => string }) {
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
                  {where ? <span className="oas:font-medium">{where(p)}:</span> : <InlineCode>{p.path || 'workflow'}</InlineCode>} {p.message}
                </li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}
      {warnings.length > 0 ? (
        <Alert variant="warning">
          <TriangleAlertIcon aria-hidden />
          {warnings.length > 1 ? <AlertTitle>Warnings</AlertTitle> : null}
          <AlertDescription>
            <ul aria-label="Warnings" className="oas:space-y-1">
              {warnings.map((w, i) => {
                const at = where ? WARNING_PATH.exec(w) : null;
                return (
                  <li key={`${w}-${i}`}>
                    {at ? (
                      <>
                        <span className="oas:font-medium">{where!({ path: at[1]!, message: at[2]! })}:</span> {at[2]}
                      </>
                    ) : (
                      w
                    )}
                  </li>
                );
              })}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}
    </div>
  );
}
