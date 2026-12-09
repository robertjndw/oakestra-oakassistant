import { Alert, AlertDescription, AlertTitle, Badge } from '@oakestra/ui';
import { CircleCheckIcon, ShieldCheckIcon } from 'lucide-react';

import type { Preview } from '../api';
import { safeHref } from '../lib';

const VERDICTS: Record<string, string> = {
  comment: 'Comment only',
  request_changes: 'Requests changes',
};

/**
 * What a job wrote to the forge, or would have written on a dry run, laid out the way it appears
 * there. The notice on top says which of the two it is, because that is the first thing to know.
 */
export function JobPreview({ preview, dryRun }: { preview: Preview; dryRun: boolean }) {
  const href = safeHref(preview.url);
  return (
    <div className="oas:space-y-4">
      {dryRun || !preview.posted ? (
        <Alert variant="info">
          <ShieldCheckIcon aria-hidden />
          <AlertTitle>Nothing was posted</AlertTitle>
          <AlertDescription>
            {preview.already_posted
              ? 'GitHub already has this text from an earlier run. Below is what it contains.'
              : 'This is only a preview of what OakAssistant would write. GitHub was not changed.'}
          </AlertDescription>
        </Alert>
      ) : (
        <Alert variant="success">
          <CircleCheckIcon aria-hidden />
          <AlertTitle>Posted</AlertTitle>
          <AlertDescription>
            {href ? (
              <a href={href} target="_blank" rel="noreferrer" className="oas:underline">
                Open it on GitHub
              </a>
            ) : (
              'The text below is now on GitHub.'
            )}
          </AlertDescription>
        </Alert>
      )}

      <section aria-label="Text" className="oas:space-y-2">
        <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-2 oas:text-sm oas:font-medium">
          {preview.kind === 'review' ? 'Review' : 'Comment'}
          {preview.verdict ? <Badge variant="outline">{VERDICTS[preview.verdict] ?? preview.verdict}</Badge> : null}
        </div>
        <div className="oas:rounded-lg oas:border oas:bg-muted/30 oas:p-3 oas:text-sm oas:whitespace-pre-wrap">{preview.body}</div>
      </section>

      {preview.comments && preview.comments.length > 0 ? (
        <section aria-label="Comments on lines" className="oas:space-y-2">
          <h4 className="oas:text-sm oas:font-medium">Comments on single lines</h4>
          <ul className="oas:space-y-2">
            {preview.comments.map((c, i) => (
              <li key={`${c.path}:${c.line}:${i}`} className="oas:rounded-lg oas:border oas:p-3 oas:text-sm">
                <p className="oas:font-mono oas:text-xs oas:text-muted-foreground">
                  {c.path}, line {c.start_line && c.start_line !== c.line ? `${c.start_line} to ${c.line}` : c.line}
                </p>
                <p className="oas:mt-1 oas:whitespace-pre-wrap">{c.body}</p>
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      {preview.labels && preview.labels.length > 0 ? (
        <section aria-label="Labels" className="oas:flex oas:flex-wrap oas:items-center oas:gap-2 oas:text-sm">
          <span className="oas:font-medium">{dryRun ? 'Labels it would set' : 'Labels'}</span>
          {preview.labels.map((l) => (
            <Badge key={l} variant="secondary">
              {l}
            </Badge>
          ))}
        </section>
      ) : null}
      {preview.assignees && preview.assignees.length > 0 ? (
        <section aria-label="Assignees" className="oas:flex oas:flex-wrap oas:items-center oas:gap-2 oas:text-sm">
          <span className="oas:font-medium">{dryRun ? 'Assignee it would set' : 'Assignees'}</span>
          {preview.assignees.map((a) => (
            <Badge key={a} variant="secondary">
              {a}
            </Badge>
          ))}
        </section>
      ) : null}
      {preview.notes && preview.notes.length > 0 ? (
        <ul className="oas:list-disc oas:space-y-1 oas:pl-5 oas:text-sm oas:text-muted-foreground" aria-label="Notes">
          {preview.notes.map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
