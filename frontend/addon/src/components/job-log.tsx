import {
  Button,
  cn,
  CopyButton,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  downloadText,
  focusRingClassName,
  Inline,
  SourceTag,
  Stack,
  TabCount,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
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

function CallList({ calls }: { calls: TranscriptCall[] }) {
  return (
    // Focusable so keyboard users can scroll a long list; the rule does not know scroll regions.
    // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
    <div tabIndex={0} role="region" aria-label="Tool calls" className={scrollRegion}>
      <ol className="oas:grid oas:grid-cols-[auto_auto_1fr] oas:gap-x-3 oas:gap-y-1">
        {calls.map((call, i) => (
          <li
            key={`${call.step}-${i}`}
            className={`oas:col-span-3 oas:grid oas:grid-cols-subgrid oas:items-baseline${call.error ? ' oas:text-destructive' : ''}`}
          >
            <span className="oas:text-muted-foreground oas:tabular-nums" title="Step">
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
 * Server and runner events plus the agent's tool calls. A dialog rather than part of the sheet:
 * a log needs the width, and it is mostly read when a job went wrong.
 */
export function JobLogDialog({
  job,
  calls,
  title,
  onClose,
}: {
  job: JobDetail;
  calls: TranscriptCall[];
  title: string;
  onClose: () => void;
}) {
  const text = logText(job, calls);
  const tools = (
    <Inline gap="sm">
      <CopyButton value={text} label="Copy log" text="Copy" variant="outline" size="sm" />
      <Button type="button" variant="outline" size="sm" aria-label="Download log" onClick={() => downloadText(`oakassistant-job-${job.id}.log`, text)}>
        <DownloadIcon aria-hidden /> Download
      </Button>
    </Inline>
  );
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent size="xl">
        <DialogHeader>
          <DialogTitle>Log</DialogTitle>
          <DialogDescription>
            {title}, #{job.subject.number}. Times count from when the job was created ({formatTime(job.created_at)}).
          </DialogDescription>
        </DialogHeader>
        {calls.length > 0 ? (
          <Tabs defaultValue="events" className="oas:min-w-0">
            <div className="oas:flex oas:flex-wrap oas:items-center oas:justify-between oas:gap-2">
              <TabsList>
                <TabsTrigger value="events">
                  Events <TabCount count={job.events.length} />
                </TabsTrigger>
                <TabsTrigger value="calls">
                  Tool calls <TabCount count={calls.length} />
                </TabsTrigger>
              </TabsList>
              {tools}
            </div>
            <TabsContent value="events">
              <EventList job={job} />
            </TabsContent>
            <TabsContent value="calls">
              <CallList calls={calls} />
            </TabsContent>
          </Tabs>
        ) : (
          <Stack gap="sm" className="oas:min-w-0">
            <div className="oas:flex oas:justify-end">{tools}</div>
            <EventList job={job} />
          </Stack>
        )}
      </DialogContent>
    </Dialog>
  );
}
