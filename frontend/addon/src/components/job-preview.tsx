import {
  Alert,
  AlertDescription,
  AlertTitle,
  captionClassName,
  cn,
  Fact,
  FactList,
  Inline,
  InlineCode,
  MetaList,
  Stack,
  Subsection,
} from '@oakestra/ui';
import { CircleCheckIcon, ExternalLinkIcon, MessageSquareOffIcon, ShieldCheckIcon, ZapIcon } from 'lucide-react';

import type { Decisions, Preview } from '../api';
import { PREVIEW_TITLES, formatPercent, inlineLinkClassName, isSent, safeHref } from '../lib';
import { upperFirst } from '../platforms/wording';
import { LabelChip } from './label-chip';
import { LabelNames } from './label-picker';
import { type Bar, byProbability, ProbabilityBars } from './probability-bars';

type HeadingLevel = 2 | 3 | 4 | 5 | 6;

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
function DecisionProbabilities({ decisions, headingLevel }: { decisions: Decisions; headingLevel?: HeadingLevel }) {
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
    <Subsection
      headingLevel={headingLevel}
      title={
        <span className="oas:inline-flex oas:items-center oas:gap-1.5">
          <ZapIcon className="oas:size-4 oas:text-muted-foreground" aria-hidden /> How sure <InlineCode>{decisions.model}</InlineCode> was
        </span>
      }
    >
      <Stack gap="sm">
        {groups.map((g) => (
          <div key={g.title} className="oas:space-y-1">
            <p className={captionClassName}>{g.title}</p>
            <ProbabilityBars label={g.title} bars={g.bars} />
          </div>
        ))}
      </Stack>
    </Subsection>
  );
}

/**
 * What a job wrote to the forge, or would have written on a dry run, laid out the way it appears
 * there. The notice on top says which of the two it is, because that is the first thing to know.
 * Labels take the repository's colours when a `LabelsRepository` above names it.
 */
export function JobPreview({
  preview,
  dryRun,
  decisions,
  headingLevel,
  forge = 'the forge',
}: {
  preview: Preview;
  dryRun: boolean;
  decisions?: Decisions;
  /** For a preview placed below a heading the page cannot see, such as a setup step's. */
  headingLevel?: HeadingLevel;
  /** What to call the forge the job wrote to: the platform's name, from the repository's connection. */
  forge?: string;
}) {
  const href = safeHref(preview.url);
  return (
    <Stack>
      {/* An agent writes nothing itself; a later step may, and has a preview of its own. */}
      {preview.kind === 'agent' ? null : isSent(preview) ? (
        <Alert variant={dryRun ? 'info' : 'success'}>
          {dryRun ? <ShieldCheckIcon aria-hidden /> : <CircleCheckIcon aria-hidden />}
          <AlertTitle>{dryRun ? 'Nothing was sent' : 'Sent'}</AlertTitle>
          <AlertDescription>
            {dryRun
              ? 'This is only a preview of what OakAssistant would send.'
              : preview.kind === 'message'
                ? `The message below went to ${preview.title ?? 'the chat'}.`
                : 'The service answered the request below.'}
          </AlertDescription>
        </Alert>
      ) : dryRun ? (
        <Alert variant="info">
          <ShieldCheckIcon aria-hidden />
          <AlertTitle>Nothing was posted</AlertTitle>
          <AlertDescription>
            This is only a preview of what OakAssistant would write. {upperFirst(forge)} was not changed.
            {preview.no_comment ? " The repository's comment setting would leave the comment out." : null}
          </AlertDescription>
        </Alert>
      ) : preview.no_comment ? (
        <Alert variant={preview.posted ? 'success' : 'info'}>
          <MessageSquareOffIcon aria-hidden />
          <AlertTitle>No comment, on purpose</AlertTitle>
          <AlertDescription>
            {preview.posted
              ? `The repository's comment setting left the comment out. The labels, assignee and issue type below were still set on ${forge}.`
              : `The repository's comment setting left the comment out, and there was nothing else to change. ${upperFirst(forge)} was not changed.`}{' '}
            Below is what the comment would have said.
          </AlertDescription>
        </Alert>
      ) : !preview.posted ? (
        <Alert variant="info">
          <ShieldCheckIcon aria-hidden />
          <AlertTitle>Nothing was posted</AlertTitle>
          <AlertDescription>
            {preview.already_posted
              ? `${upperFirst(forge)} already has this text from an earlier run. Below is what it contains.`
              : `This is only a preview of what OakAssistant would write. ${upperFirst(forge)} was not changed.`}
          </AlertDescription>
        </Alert>
      ) : (
        <Alert variant="success">
          <CircleCheckIcon aria-hidden />
          <AlertTitle>Posted</AlertTitle>
          <AlertDescription>
            {href ? (
              <a href={href} target="_blank" rel="noreferrer" className={cn('oas:inline-flex oas:items-center oas:gap-1', inlineLinkClassName)}>
                Open it on {forge}
                <ExternalLinkIcon className="oas:size-3 oas:shrink-0" aria-hidden />
                <span className="oas:sr-only"> (opens in a new tab)</span>
              </a>
            ) : (
              `The text below is now on ${forge}.`
            )}
          </AlertDescription>
        </Alert>
      )}

      {preview.kind === 'agent' && !preview.body ? null : <Subsection
        headingLevel={headingLevel}
        title={
          <Inline gap="sm" align="baseline">
            {PREVIEW_TITLES[preview.kind] ?? 'Comment'}
            <MetaList className="oas:font-normal">
              {preview.verdict ? <span>{VERDICTS[preview.verdict] ?? preview.verdict}</span> : null}
              {preview.no_comment ? <span>Not posted</span> : null}
            </MetaList>
          </Inline>
        }
      >
        <div className="oas:rounded-lg oas:border oas:bg-muted/30 oas:p-3 oas:text-sm">
          {preview.title ? <p className="oas:mb-2 oas:font-semibold oas:break-words">{preview.title}</p> : null}
          <div className="oas:whitespace-pre-wrap">{preview.body}</div>
        </div>
      </Subsection>}

      {preview.comments && preview.comments.length > 0 ? (
        <Subsection title="Inline comments" headingLevel={headingLevel}>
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
        </Subsection>
      ) : null}

      {preview.files && preview.files.length > 0 ? (
        <Subsection title={`Changed files (${preview.files.length})`} headingLevel={headingLevel}>
          <ul className="oas:space-y-1 oas:font-mono oas:text-xs">
            {preview.files.map((f) => (
              <li key={f.path} className="oas:break-all">
                {f.path}
                {f.deleted ? <span className="oas:font-sans oas:text-muted-foreground"> (deleted)</span> : null}
              </li>
            ))}
          </ul>
        </Subsection>
      ) : null}

      <FactList>
        {preview.branch ? (
          <Fact label="Branch">
            <InlineCode>{preview.branch}</InlineCode>
          </Fact>
        ) : null}
        {preview.commit ? (
          <Fact label="Commit">
            <InlineCode>{preview.commit.slice(0, 7)}</InlineCode>
          </Fact>
        ) : null}
        <Fact label={dryRun ? 'Labels it would set' : 'Labels'}>
          {preview.labels && preview.labels.length > 0 ? <LabelNames names={preview.labels} /> : undefined}
        </Fact>
        <Fact label={dryRun ? 'Assignee it would set' : 'Assignees'}>
          {preview.assignees && preview.assignees.length > 0 ? (
            <span className="oas:inline-flex oas:max-w-full oas:flex-wrap oas:gap-1.5">
              {preview.assignees.map((login) => (
                <LabelChip key={login} name={login} />
              ))}
            </span>
          ) : undefined}
        </Fact>
        <Fact label={dryRun ? 'Issue type it would set' : 'Issue type set'}>
          {preview.issue_type ? <LabelChip name={preview.issue_type} /> : undefined}
        </Fact>
      </FactList>
      {decisions ? <DecisionProbabilities decisions={decisions} headingLevel={headingLevel} /> : null}
      {preview.notes && preview.notes.length > 0 ? (
        <ul className="oas:list-disc oas:space-y-1 oas:pl-5 oas:text-sm oas:text-muted-foreground" aria-label="Notes">
          {preview.notes.map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      ) : null}
    </Stack>
  );
}
