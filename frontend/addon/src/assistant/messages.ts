import type { AssistMessage, AssistQuestion, AssistReply, WorkflowDefinition } from '../api/types';
import { listSteps } from '../designer/model';

/** The server refuses a request past these, so the client trims instead of failing a long conversation. */
export const MAX_MESSAGES = 20;
export const MAX_BYTES = 32 * 1024;

/** One request and what came back. Neither a reply nor an error means the turn is still running. */
export interface Round {
  id: number;
  user: string;
  reply?: AssistReply;
  error?: string;
}

const bytes = (text: string) => new TextEncoder().encode(text).length;

/** One question as a line of the numbered list the model reads back: topic, question, what was assumed, the choices. */
function questionLine(q: AssistQuestion, index: number): string {
  const details = [q.assumption ? `assumed: ${q.assumption}` : '', q.options?.length ? `options: ${q.options.join(', ')}` : ''].filter(Boolean);
  return `${index + 1}. ${q.topic ? `[${q.topic}] ` : ''}${q.question}${details.length > 0 ? ` (${details.join('; ')})` : ''}`;
}

/** The assistant's turn as the model gets it back: its message, then its questions numbered so "2. yes" has something to point at. */
export function restate(reply: AssistReply): string {
  if (reply.questions.length === 0) return reply.message;
  return `${reply.message}\n\nQuestions:\n${reply.questions.map(questionLine).join('\n')}`;
}

/**
 * The conversation for one request, oldest first and ending with `next`. Rounds without a reply (a
 * failed or abandoned turn) never reached the model's history, so they are left out. The oldest
 * rounds go first when the request would be too long; the newest user message always stays.
 */
export function buildMessages(rounds: readonly Round[], next: string): AssistMessage[] {
  const pairs = rounds.flatMap((r): AssistMessage[][] => (r.reply ? [[{ role: 'user', content: r.user }, { role: 'assistant', content: restate(r.reply) }]] : []));
  const last: AssistMessage = { role: 'user', content: next };
  const size = (list: AssistMessage[][]) => list.reduce((n, p) => n + p.reduce((m, x) => m + bytes(x.content), 0), bytes(next));
  let kept = pairs;
  while (kept.length > 0 && (kept.length * 2 + 1 > MAX_MESSAGES || size(kept) > MAX_BYTES)) kept = kept.slice(1);
  return [...kept.flat(), last];
}

/** The answer to one question, or undefined when it was left alone. */
export type Answer = string | undefined;

/** The answers to a question form as one user message. */
export function formatAnswers(questions: readonly AssistQuestion[], answers: readonly Answer[]): string {
  return questions
    .map((q, i) => {
      const given = answers[i]?.trim();
      if (given) return `${i + 1}. ${given}`;
      return q.assumption ? `${i + 1}. Keep the assumption: ${q.assumption}` : `${i + 1}. No preference, you decide.`;
    })
    .join('\n');
}

/** What a follow-up changes: the proposal when there is one, else what the editor holds. */
export const definitionToSend = (proposal: WorkflowDefinition | undefined, draft: WorkflowDefinition): WorkflowDefinition => proposal ?? draft;

/** "Proposed a workflow with 2 triggers and 5 steps": steps are counted through branches, lanes and repeats, the finally steps too. */
export function describeProposal(def: WorkflowDefinition): string {
  const n = (count: number, word: string) => `${count} ${word}${count === 1 ? '' : 's'}`;
  return `Proposed a workflow with ${n(def.triggers?.length ?? 0, 'trigger')} and ${n(listSteps(def).length, 'step')}`;
}
