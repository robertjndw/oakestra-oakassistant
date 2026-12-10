import { Alert, AlertDescription, AlertTitle, Badge } from '@oakestra/ui';
import { CircleCheckIcon, MessageSquareOffIcon, ShieldCheckIcon, ZapIcon } from 'lucide-react';

import type { Decisions, Preview } from '../api';
import { formatPercent, safeHref } from '../lib';
import { type Bar, byProbability, ProbabilityBars } from './probability-bars';

const VERDICTS: Record<string, string> = {
  comment: 'Comment only',
  request_changes: 'Requests changes',
};

/** An answer below the threshold was not used; it stays listed so the threshold is easy to tune. */
function thresholdBars(entries: Record<string, number> | undefined, threshold: number, name = (key: string) => key): Bar[] {
  return byProbability(entries).map(([key, value]) => {
    const applied = value >= threshold;
    return {
      label: name(key),
      value,
      muted: !applied,
      note: applied ? undefined : `Left out (${formatPercent(value)}, below ${formatPercent(threshold)})`,
    };
  });
}

/** How sure the decision model was of each answer, as bars. */
function DecisionProbabilities({ decisions }: { decisions: Decisions }) {
  const { threshold } = decisions;
  const groups: { title: string; bars: Bar[] }[] = [
    { title: 'Issue type', bars: byProbability(decisions.type).map(([label, value], i) => ({ label, value, muted: i > 0 })) },
    { title: 'Labels', bars: thresholdBars(decisions.labels, threshold) },
    { title: 'Possible duplicates', bars: thresholdBars(decisions.duplicates, threshold, (n) => `#${n}`) },
    { title: 'Missing information', bars: thresholdBars(decisions.missing, threshold) },
    { title: 'Bug severity', bars: byProbability(decisions.severity).map(([label, value], i) => ({ label, value, muted: i > 0 })) },
  ].filter((g) => g.bars.length > 0);
  if (groups.length === 0) return null;
  return (
    <section aria-label="How sure the decision model was" className="oas:space-y-3">
      <h4 className="oas:flex oas:items-center oas:gap-1.5 oas:text-sm oas:font-medium">
        <ZapIcon className="oas:size-4" aria-hidden /> How sure <code>{decisions.model}</code> was
      </h4>
      {groups.map((g) => (
        <div key={g.title} className="oas:space-y-1.5">
          <p className="oas:text-xs oas:font-medium oas:text-muted-foreground">{g.title}</p>
          <ProbabilityBars label={g.title} bars={g.bars} />
        </div>
      ))}
    </section>
  );
}

/**
 * What a job wrote to the forge, or would have written on a dry run, laid out the way it appears
 * there. The notice on top says which of the two it is, because that is the first thing to know.
 */
export function JobPreview({ preview, dryRun, decisions }: { preview: Preview; dryRun: boolean; decisions?: Decisions }) {
  const href = safeHref(preview.url);
  return (
    <div className="oas:space-y-4">
      {dryRun ? (
        <Alert variant="info">
          <ShieldCheckIcon aria-hidden />
          <AlertTitle>Nothing was posted</AlertTitle>
          <AlertDescription>
            This is only a preview of what OakAssistant would write. GitHub was not changed.
            {preview.no_comment ? " The repository's comment setting would leave the comment out." : null}
          </AlertDescription>
        </Alert>
      ) : preview.no_comment ? (
        <Alert variant={preview.posted ? 'success' : 'info'}>
          <MessageSquareOffIcon aria-hidden />
          <AlertTitle>No comment, on purpose</AlertTitle>
          <AlertDescription>
            {preview.posted
              ? "The repository's comment setting left the comment out. The labels, assignee and issue type below were still set on GitHub."
              : "The repository's comment setting left the comment out, and there was nothing else to change. GitHub was not changed."}{' '}
            Below is what the comment would have said.
          </AlertDescription>
        </Alert>
      ) : !preview.posted ? (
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
          {preview.no_comment ? <Badge variant="outline">Not posted</Badge> : null}
          {preview.verdict ? <Badge variant="outline">{VERDICTS[preview.verdict] ?? preview.verdict}</Badge> : null}
        </div>
        <div className="oas:rounded-lg oas:border oas:bg-muted/30 oas:p-3 oas:text-sm oas:whitespace-pre-wrap">{preview.body}</div>
      </section>

      {preview.comments && preview.comments.length > 0 ? (
        <section aria-label="Comments on lines" className="oas:space-y-2">
          <h4 className="oas:text-sm oas:font-medium">Inline comments</h4>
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
      {preview.issue_type ? (
        <section aria-label="Issue type set" className="oas:flex oas:flex-wrap oas:items-center oas:gap-2 oas:text-sm">
          <span className="oas:font-medium">{dryRun ? 'Issue type it would set' : 'Issue type set'}</span>
          <Badge variant="secondary">{preview.issue_type}</Badge>
        </section>
      ) : null}
      {decisions ? <DecisionProbabilities decisions={decisions} /> : null}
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
