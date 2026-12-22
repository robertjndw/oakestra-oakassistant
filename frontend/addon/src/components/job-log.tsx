import {
  Button,
  cn,
  CopyButton,
  downloadText,
  focusRingClassName,
  plural,
  SectionCard,
  SourceTag,
  StatusBadge,
  TabCount,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@oakestra/ui';
import { DownloadIcon } from 'lucide-react';
import { useLayoutEffect, useRef } from 'react';

import type { JobDetail, TranscriptCall } from '../api';
import { formatOffset, formatTime, splitEvent } from '../lib';

/** A Fast job never ran the agent, so its transcript has no calls to show. */
export const toolCallsOf = (job: JobDetail, fast: boolean): TranscriptCall[] => (fast ? [] : (job.transcript?.calls ?? []));

/** Plain text of the whole log, for the clipboard and the download. */
export function logText(job: JobDetail, calls: TranscriptCall[]): string {
  const lines = job.events.map((event) => {
    const { source, text } = splitEvent(event.message);
    return [new Date(event.at).toISOString(), formatOffset(event.at - job.created_at), source ?? '-', text].join('  ');
  });
  if (calls.length > 0) {
    lines.push('', 'Tool calls');
    for (const call of calls) lines.push(`${call.step}. ${call.tool}${call.args ? ` ${call.args}` : ''}${call.error ? ' (failed)' : ''}`);
  }
  return `${lines.join('\n')}\n`;
}

/** Sticks to the end as lines arrive, unless the reader scrolled up; the next poll must not yank them back. */
function useFollow(dependency: unknown) {
  const ref = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);
  useLayoutEffect(() => {
    const element = ref.current;
    if (element && atEnd.current) element.scrollTop = element.scrollHeight;
  }, [dependency]);
  const onScroll = (event: React.UIEvent<HTMLDivElement>) => {
    const el = event.currentTarget;
    atEnd.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
  };
  return { ref, onScroll };
}

const scrollRegion = cn('oas:max-h-[60vh] oas:overflow-auto oas:rounded-lg oas:border oas:bg-muted/40 oas:p-3 oas:font-mono oas:text-xs', focusRingClassName);

function EventList({ job }: { job: JobDetail }) {
  const follow = useFollow(job.events.length);
  if (job.events.length === 0) return <p className="oas:text-sm oas:text-muted-foreground">Nothing has been recorded yet.</p>;
  return (
    // Focusable so keyboard users can scroll a long log; the rule does not know scroll regions.
    // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
    <div {...follow} tabIndex={0} role="region" aria-label="Events" className={scrollRegion}>
      <ol className="oas:grid oas:grid-cols-[auto_auto_1fr] oas:gap-x-3 oas:gap-y-1.5">
        {job.events.map((event) => {
          const { source, text } = splitEvent(event.message);
          return (
            <li key={event.seq} className="oas:col-span-3 oas:grid oas:grid-cols-subgrid oas:items-baseline">
              <time dateTime={new Date(event.at).toISOString()} title={formatTime(event.at)} className="oas:text-muted-foreground oas:tabular-nums">
                {formatOffset(event.at - job.created_at)}
              </time>
              <span>{source ? <SourceTag>{source}</SourceTag> : null}</span>
              <span className="oas:font-sans oas:text-sm oas:break-words">{text}</span>
            </li>
          );
        })}
      </ol>
    </div>
  );
}

export type LogTab = 'events' | 'calls';

const LOG_ID = 'oas-job-log';
const FIRST_FAILED_ID = 'oas-first-failed-call';
const TOOLTIP_CALLS = 5;

const shorten = (text: string, max: number) => (text.length > max ? `${text.slice(0, max - 1)}…` : text);

/**
 * Count of failed tool calls, listing them on hover. A failed call only means the tool returned
 * an error (missing file, bad arguments) and the model usually retries, so it is a warning, not a
 * job failure. Clicking jumps to the first one in the log.
 */
export function FailedCalls({ calls, total, onShow }: { calls: TranscriptCall[]; total: number; onShow: () => void }) {
  const failed = calls.filter((c) => c.error);
  if (failed.length === 0) return null;
  // The transcript keeps only the first calls, so later failures are not counted.
  const partial = calls.length < total;
  const show = () => {
    onShow();
    // The tab's content mounts on the next render.
    requestAnimationFrame(() => {
      document.getElementById(LOG_ID)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      document.getElementById(FIRST_FAILED_ID)?.scrollIntoView({ block: 'nearest' });
    });
  };
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button type="button" onClick={show} className={cn('oas:cursor-pointer oas:rounded-md', focusRingClassName)}>
          <StatusBadge tone="warning">
            {partial ? 'at least ' : ''}
            {failed.length} failed
          </StatusBadge>
        </button>
      </TooltipTrigger>
      <TooltipContent className="oas:max-w-sm oas:space-y-1.5 oas:text-left">
        <p className="oas:font-medium">
          {plural(failed.length, 'tool call')} returned an error{partial ? ` in the first ${calls.length} recorded` : ''}
        </p>
        <ol className="oas:space-y-0.5 oas:font-mono">
          {failed.slice(0, TOOLTIP_CALLS).map((call, i) => (
            <li key={`${call.step}-${i}`} className="oas:truncate">
              <span className="oas:opacity-70">Turn {call.step}</span> {call.tool}
              {call.args ? <span className="oas:opacity-70"> {shorten(call.args, 60)}</span> : null}
            </li>
          ))}
        </ol>
        {failed.length > TOOLTIP_CALLS ? <p>and {failed.length - TOOLTIP_CALLS} more</p> : null}
        <p className="oas:opacity-70">The model gets the error back and can retry, so this doesn't fail the step. Click to see them in the log.</p>
      </TooltipContent>
    </Tooltip>
  );
}

function CallList({ calls }: { calls: TranscriptCall[] }) {
  const firstFailed = calls.findIndex((c) => c.error);
  return (
    // Focusable so keyboard users can scroll a long list; the rule does not know scroll regions.
    // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
    <div tabIndex={0} role="region" aria-label="Tool calls" className={scrollRegion}>
      <ol className="oas:grid oas:grid-cols-[auto_auto_1fr] oas:gap-x-3 oas:gap-y-1">
        {calls.map((call, i) => (
          <li
            key={`${call.step}-${i}`}
            id={i === firstFailed ? FIRST_FAILED_ID : undefined}
            className={`oas:col-span-3 oas:grid oas:grid-cols-subgrid oas:items-baseline${call.error ? ' oas:text-destructive' : ''}`}
          >
            <span className="oas:text-muted-foreground oas:tabular-nums" title="Turn">
              {call.step}.
            </span>
            <span className="oas:font-medium">{call.tool}</span>
            <span className="oas:break-all">
              {call.args ?? ''}
              {call.error ? ' (failed)' : ''}
            </span>
          </li>
        ))}
      </ol>
    </div>
  );
}

/**
 * Server and runner events plus the agent's tool calls, as a section of the job's page. It is not
 * collapsed: the log is what people open a failed or a running job for.
 */
export function JobLog({ job, calls, tab, onTabChange }: { job: JobDetail; calls: TranscriptCall[]; tab: LogTab; onTabChange: (tab: LogTab) => void }) {
  const text = logText(job, calls);
  const tools = (
    <>
      <CopyButton value={text} label="Copy log" text="Copy" variant="outline" size="sm" />
      <Button type="button" variant="outline" size="sm" aria-label="Download log" onClick={() => downloadText(`oakassistant-job-${job.id}.log`, text)}>
        <DownloadIcon aria-hidden /> Download
      </Button>
    </>
  );
  return (
    <SectionCard id={LOG_ID} className="oas:scroll-mt-4" title="Log" description={`Times count from when the step was queued (${formatTime(job.created_at)}).`} actions={tools}>
      {calls.length > 0 ? (
        <Tabs value={tab} onValueChange={(value) => onTabChange(value as LogTab)} className="oas:min-w-0">
          <TabsList>
            <TabsTrigger value="events">
              Events <TabCount count={job.events.length} />
            </TabsTrigger>
            <TabsTrigger value="calls">
              Tool calls <TabCount count={calls.length} />
            </TabsTrigger>
          </TabsList>
          <TabsContent value="events">
            <EventList job={job} />
          </TabsContent>
          <TabsContent value="calls">
            <CallList calls={calls} />
          </TabsContent>
        </Tabs>
      ) : (
        <EventList job={job} />
      )}
    </SectionCard>
  );
}
