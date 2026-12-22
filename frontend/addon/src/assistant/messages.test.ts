import { describe, expect, it } from 'vitest';

import type { AssistQuestion, AssistReply } from '../api/types';
import { buildMessages, definitionToSend, describeProposal, formatAnswers, MAX_BYTES, restate, type Round } from './messages';

const reply = (over: Partial<AssistReply> = {}): AssistReply => ({ message: 'Done.', questions: [], problems: [], warnings: [], attempts: 1, model: 'm', ...over });
const round = (id: number, user: string, r: Partial<AssistReply> | null = {}): Round => ({ id, user, reply: r ? reply(r) : undefined });

describe('restate', () => {
  it('numbers the questions after the message', () => {
    const questions: AssistQuestion[] = [
      { topic: 'Label', question: 'Which label?', assumption: 'bug', options: ['bug', 'defect'] },
      { question: 'Which channel?' },
    ];
    expect(restate(reply({ message: 'Almost.', questions }))).toBe('Almost.\n\nQuestions:\n1. [Label] Which label? (assumed: bug; options: bug, defect)\n2. Which channel?');
  });

  it('is the message alone without questions', () => {
    expect(restate(reply({ message: 'Hello' }))).toBe('Hello');
  });
});

describe('buildMessages', () => {
  it.each([
    ['no rounds', [], ['user:next']],
    ['a round with a reply', [round(1, 'a')], ['user:a', 'assistant:Done.', 'user:next']],
    ['a failed round is left out', [round(1, 'a', null), round(2, 'b')], ['user:b', 'assistant:Done.', 'user:next']],
  ] as const)('%s', (_name, rounds, want) => {
    expect(buildMessages(rounds, 'next').map((m) => `${m.role}:${m.content}`)).toEqual(want);
  });

  it('drops the oldest rounds past 20 messages and keeps the newest user message', () => {
    const rounds = Array.from({ length: 15 }, (_x, i) => round(i, `u${i}`));
    const out = buildMessages(rounds, 'next');
    expect(out.length).toBeLessThanOrEqual(20);
    expect(out.at(-1)).toEqual({ role: 'user', content: 'next' });
    expect(out[0]).toEqual({ role: 'user', content: 'u6' });
  });

  it('drops the oldest rounds past 32 KiB', () => {
    const big = 'x'.repeat(MAX_BYTES / 4);
    const rounds = [round(1, big), round(2, big), round(3, big), round(4, big)];
    const out = buildMessages(rounds, 'next');
    const total = out.reduce((n, m) => n + m.content.length, 0);
    expect(total).toBeLessThanOrEqual(MAX_BYTES);
    expect(out.at(-1)?.content).toBe('next');
    expect(out.length).toBeLessThan(9);
  });

  it('keeps the newest message even when it alone is too long', () => {
    const huge = 'y'.repeat(MAX_BYTES + 10);
    expect(buildMessages([round(1, 'a')], huge)).toEqual([{ role: 'user', content: huge }]);
  });
});

describe('formatAnswers', () => {
  const questions: AssistQuestion[] = [{ question: 'Which label?', options: ['bug'] }, { question: 'Where?', assumption: 'chat' }, { question: 'Why?' }, { question: 'Who?', assumption: 'the team' }];
  it('gives the answer, the kept assumption or no preference per question', () => {
    expect(formatAnswers(questions, ['Use the bug label', undefined, undefined, 'Only admins'])).toBe(
      ['1. Use the bug label', '2. Keep the assumption: chat', '3. No preference, you decide.', '4. Only admins'].join('\n'),
    );
  });
  it('treats a blank answer as left alone', () => {
    expect(formatAnswers([{ question: 'Why?' }], ['  '])).toBe('1. No preference, you decide.');
  });
});

describe('definitionToSend and describeProposal', () => {
  it('prefers the proposal to the draft', () => {
    const a = { name: 'a', triggers: [], steps: [] };
    const b = { name: 'b', triggers: [], steps: [] };
    expect(definitionToSend(a, b)).toBe(a);
    expect(definitionToSend(undefined, b)).toBe(b);
  });
  it('counts triggers and steps, nested ones too', () => {
    const def = {
      name: 'x',
      triggers: [{ id: 'a', event: 'webhook.received' }, { id: 'b', event: 'manual.started' }],
      steps: [{ id: 'one', uses: 'agent.run' }, { id: 'two', branch: { cases: [{ if: 'x', steps: [{ id: 'in', uses: 'agent.run' }] }] } }],
    };
    expect(describeProposal(def as never)).toBe('Proposed a workflow with 2 triggers and 3 steps');
    expect(describeProposal({ name: 'y', triggers: [{ id: 'a', event: 'e' }], steps: [{ id: 's', uses: 'agent.run' }] })).toBe('Proposed a workflow with 1 trigger and 1 step');
  });
});
