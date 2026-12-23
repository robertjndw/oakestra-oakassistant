import { describe, expect, it } from 'vitest';

import {
  decidedFields,
  describeCases,
  formatTimeout,
  decisionTime,
  formatOffset,
  formatSeconds,
  goDuration,
  jobDuration,
  parseGoDuration,
  previewSummary,
  splitEvent,
  jobUsage,
  usageLine,
} from './lib';

describe('Go durations', () => {
  it('parses what time.ParseDuration accepts and nothing else', () => {
    const cases: [string, number | null][] = [
      ['90s', 90],
      ['1m0s', 60],
      ['1h30m', 5400],
      ['1.5h', 5400],
      ['500ms', 0.5],
      ['0', 0],
      ['', null],
      ['10', null],
      ['10 m', null],
      ['m', null],
      ['1d', null],
    ];
    for (const [text, want] of cases) expect(parseGoDuration(text), text).toBe(want);
  });

  it('writes the shortest form and reads back the same seconds', () => {
    for (const [seconds, text] of [
      [15, '15s'],
      [60, '1m'],
      [90, '1m30s'],
      [3600, '1h'],
      [28800, '8h'],
    ] as const) {
      expect(goDuration(seconds)).toBe(text);
      expect(parseGoDuration(text)).toBe(seconds);
    }
  });

  it('formats for people', () => {
    expect(formatSeconds(15)).toBe('15 s');
    expect(formatSeconds(120)).toBe('2 min');
    expect(formatSeconds(3600)).toBe('1 h');
    expect(formatSeconds(5400)).toBe('1 h 30 min');
  });
});

describe('decidedFields', () => {
  const block = { model: 'judge', depth: 'thorough' as const, duration_ms: 800, threshold: 0.7 };
  it('names only the fields in the block', () => {
    expect(decidedFields({ ...block, severity: { high: 0.8 } })).toBe('Severity');
    expect(decidedFields({ ...block, type: { bug: 0.9 }, labels: { ui: 0.8 } })).toBe('Type and labels');
    expect(decidedFields({ ...block, type: {}, labels: {}, missing: {} })).toBe('Type, labels and missing information');
  });
});

describe('decisionTime', () => {
  it('keeps milliseconds readable', () => {
    expect(decisionTime(0)).toBe('under 1 ms');
    expect(decisionTime(140.4)).toBe('140 ms');
    expect(decisionTime(2345)).toBe('2.3 s');
  });
});

describe('usageLine', () => {
  const limits = { max_steps: 80, token_ceiling: 5_800_000, request_ceiling: 160, context_tokens: 128_000, max_completion_tokens: 8192 };
  const usage = (steps: number, tokens: number) => ({ requests: 1, steps, prompt_tokens: tokens - 100, completion_tokens: 100 });

  it.each([
    ['steps and tokens of their limits', { llm_usage: usage(39, 706_800), limits }, '39/80 turns, 706.8K/5.8M tokens'],
    ['tokens only before the runner delivered a result', { llm_usage: usage(0, 4800), limits }, '4.8K/5.8M tokens'],
    ['steps without limits', { llm_usage: usage(3, 900), limits: undefined }, '3 turns, 900 tokens'],
    ['nothing before the job ran', { llm_usage: { requests: 0, steps: 0, prompt_tokens: 0, completion_tokens: 0 }, limits }, null],
  ])('shows %s', (_, job, want) => {
    expect(usageLine(jobUsage(job))).toBe(want);
  });
});

describe('job log lines', () => {
  it('takes the source off a stored event and leaves other text whole', () => {
    expect(splitEvent('server: Queued.')).toEqual({ source: 'server', text: 'Queued.' });
    expect(splitEvent('runner: Agent started with model m.')).toEqual({ source: 'runner', text: 'Agent started with model m.' });
    expect(splitEvent('The job was queued.')).toEqual({ text: 'The job was queued.' });
    expect(splitEvent('serverless: no')).toEqual({ text: 'serverless: no' });
  });

  it('formats offsets as a clock that grows an hour field only when needed', () => {
    const cases: [number, string][] = [
      [0, '+0:00'],
      [-5, '+0:00'],
      [65_400, '+1:05'],
      [3_599_999, '+59:59'],
      [3_723_000, '+1:02:03'],
    ];
    for (const [ms, want] of cases) expect(formatOffset(ms), String(ms)).toBe(want);
  });
});

describe('job overview', () => {
  it('sums up what a job wrote and whether it reached the forge', () => {
    const base = { kind: 'review', body: '', posted: false };
    expect(previewSummary({ ...base, posted: true, comments: [{ path: 'a', line: 1, body: '' }] }, false)).toBe('Review, 1 inline comment, posted');
    expect(previewSummary({ ...base, kind: 'comment', labels: ['bug', 'docs'], assignees: ['x'] }, true)).toBe(
      'Comment, 2 labels, 1 assignee, not posted (dry run)',
    );
    expect(previewSummary({ ...base, already_posted: true }, false, 'GitHub')).toBe('Review, already on GitHub from an earlier run');
    expect(previewSummary({ ...base, already_posted: true }, false)).toBe('Review, already on the code host from an earlier run');
    expect(previewSummary(base, false)).toBe('Review, not posted');
  });

  it('names the wait apart from the run and counts on while the job is active', () => {
    const created = 1_000_000;
    expect(jobDuration({ created_at: created }, created + 30_000)).toBe('Waiting for 30 s');
    expect(jobDuration({ created_at: created, started_at: created + 200 }, created + 65_000)).toBe('Running for 1 min 5 s');
    expect(jobDuration({ created_at: created, started_at: created + 4_000, finished_at: created + 184_000 }, 0)).toBe('3 min 0 s, after waiting 4 s');
    expect(jobDuration({ created_at: created, finished_at: created + 5_000 }, 0)).toBeUndefined();
  });
});

describe('wait wording', () => {
  it('writes a timeout in words', () => {
    expect(formatTimeout('14d')).toBe('14 days');
    expect(formatTimeout('1h')).toBe('1 hour');
    expect(formatTimeout('30m')).toBe('30 minutes');
    expect(formatTimeout('soon')).toBe('soon');
  });

  it('describes what each case of a wait matches', () => {
    expect(
      describeCases({
        approved: [{ command: 'approve', from: ['alice', 'bob'] }, { event: 'comment.thumbs_up', of: 'plan' }],
        feedback: [{ event: 'pull.feedback' }],
        done: [{ event: 'pull.closed' }],
        answered: [{ event: 'comment.created', by: 'item_author' }],
      }),
    ).toEqual([
      'approved: the "/oak approve" command by alice or bob or a thumbs-up on the comment of the step plan by anyone with write access',
      'feedback: review feedback on the pull request',
      'done: the pull request being closed or merged',
      'answered: comment.created by the author of the issue or pull request',
    ]);
  });
});
