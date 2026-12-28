import { describe, expect, it } from 'vitest';

import type { Run, RunDetail, RunStep } from '../api/types';
import { sampleOf } from './data';
import { newestDoneRun, sampleRun, samplesOfRun } from './samples';

const run = (over: Partial<RunDetail>): RunDetail => ({
  id: 'run_1',
  workflow_id: 'wf_1',
  workflow_name: 'Triage',
  version: 1,
  repository_id: 'repo_1',
  item: null,
  started_by: { kind: 'event', name: 'issue.opened' },
  state: 'done',
  decisions: {},
  automatic: true,
  dry_run: false,
  created_at: 1,
  updated_at: 2,
  steps: [],
  ...over,
});

const row = (over: Partial<RunStep>): RunStep => ({ id: 'r', path: 'steps[0]', kind: 'step', state: 'done', outputs: {}, attempt: 1, started_at: 1, ...over });

describe('newestDoneRun', () => {
  it('takes the newest finished run that has rows of its own', () => {
    const runs: Run[] = [run({ id: 'old', ended_at: 10 }), run({ id: 'failed', state: 'failed', ended_at: 40 }), run({ id: 'new', ended_at: 30 })];
    expect(newestDoneRun(runs)?.id).toBe('new');
    expect(newestDoneRun([])).toBeUndefined();
    expect(newestDoneRun(undefined)).toBeUndefined();
  });
});

describe('sampleRun', () => {
  it('prefers a run that finished well, and takes a failed one before none', () => {
    const failed = run({ id: 'failed', state: 'failed', ended_at: 40 });
    expect(sampleRun([failed, run({ id: 'done', ended_at: 10 })])?.id).toBe('done');
    expect(sampleRun([failed, run({ id: 'older', state: 'failed', ended_at: 20 }), run({ id: 'live', state: 'running' })])?.id).toBe('failed');
    expect(sampleRun([run({ state: 'running' })])).toBeUndefined();
  });
});

describe('samplesOfRun', () => {
  it('holds what a webhook or a form sent, where the steps read it', () => {
    const samples = samplesOfRun(run({ trigger_event: 'webhook.received', event: { name: 'webhook.received', data: { body: { alerts: [{ labels: { severity: 'critical' } }] } }, truncated: false } }));
    expect(sampleOf(samples, 'event.body.alerts.0.labels.severity')).toBe('critical');
    expect(sampleOf(samples, 'event.body.alerts.1.labels')).toBeUndefined();
    expect(sampleOf(samples, 'event.name')).toBe('webhook.received');
  });

  it('puts each main step under its id, the last round winning, with the run item', () => {
    const detail = run({
      item: { kind: 'issue', number: 7, title: 'Crash', url: 'https://example.test/7' },
      trigger_event: 'issue.opened',
      ended_at: 99,
      steps: [
        row({ path: 'steps[0]', step_id: 'triage', outputs: { type: 'bug', output: { summary: 'x' } }, outcome: 'labelled' }),
        row({ path: 'steps[1].repeat.steps[0]', step_id: 'try', iteration: '10', outputs: { n: 10 } }),
        row({ path: 'steps[1].repeat.steps[0]', step_id: 'try', iteration: '9', outputs: { n: 9 } }),
        row({ path: 'steps[2]', step_id: 'wait', kind: 'wait', event: { name: 'comment.created' } }),
        row({ path: 'steps[3]', step_id: 'later', state: 'pending', outputs: { n: 1 } }),
        row({ path: 'finally[0]', step_id: 'fin', outputs: { n: 1 } }),
      ],
    });
    const samples = samplesOfRun(detail, (ms) => `run at ${ms}`);
    expect(samples.label).toBe('run at 99');
    expect(samples.values).toEqual({
      'item.number': 7,
      'item.title': 'Crash',
      'item.url': 'https://example.test/7',
      'event.name': 'issue.opened',
      'steps.triage.type': 'bug',
      'steps.triage.output': { summary: 'x' },
      'steps.triage.state': 'done',
      'steps.triage.outcome': 'labelled',
      'steps.try.n': 10,
      'steps.try.state': 'done',
      'steps.wait.state': 'done',
      'steps.wait.event': { name: 'comment.created' },
    });
  });
});
