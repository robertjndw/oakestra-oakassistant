import { useRef, useState } from 'react';

import { errorText, useAssistWorkflow } from '../api';
import type { AssistReply, Problem, WorkflowDefinition } from '../api/types';
import { buildMessages, definitionToSend, type Round } from './messages';

/** What the newest reply that carried a definition proposes. */
export interface Proposal {
  definition: WorkflowDefinition;
  yaml?: string;
  problems: Problem[];
  warnings: string[];
}

const proposalOf = (reply: AssistReply): Proposal | undefined => (reply.definition ? { definition: reply.definition, yaml: reply.yaml, problems: reply.problems ?? [], warnings: reply.warnings ?? [] } : undefined);

/**
 * The conversation, kept in memory only. The server keeps none, so every turn carries it all. A turn
 * is stamped when it starts and only the newest stamp may write its answer: "Start over" and "Stop
 * waiting" move the stamp on, and a late reply then finds nothing to land on.
 */
export function useAssistant() {
  const assist = useAssistWorkflow();
  const [rounds, setRounds] = useState<Round[]>([]);
  const [pending, setPending] = useState<{ id: number; startedAt: number }>();
  const [proposal, setProposal] = useState<Proposal>();
  const [text, setText] = useState('');
  const stamp = useRef(0);

  const send = (message: string, draft: WorkflowDefinition) => {
    const content = message.trim();
    if (content === '' || pending) return;
    const id = ++stamp.current;
    const body = { messages: buildMessages(rounds, content), definition: definitionToSend(proposal?.definition, draft) };
    setRounds((r) => [...r, { id, user: content }]);
    setPending({ id, startedAt: Date.now() });
    setText('');
    assist.mutateAsync(body).then(
      (reply) => {
        if (stamp.current !== id) return;
        setRounds((r) => r.map((x) => (x.id === id ? { ...x, reply } : x)));
        const next = proposalOf(reply);
        if (next) setProposal(next);
        setPending(undefined);
      },
      (error: unknown) => {
        if (stamp.current !== id) return;
        setRounds((r) => r.map((x) => (x.id === id ? { ...x, error: errorText(error) } : x)));
        setText(content);
        setPending(undefined);
      },
    );
  };

  return {
    rounds,
    pending,
    proposal,
    text,
    setText,
    send,
    /** Drops the running turn: its answer is ignored when it comes, and what was typed goes back. */
    stop: () => {
      const running = rounds.find((r) => r.id === pending?.id);
      stamp.current++;
      if (running) {
        setRounds((r) => r.filter((x) => x.id !== running.id));
        setText(running.user);
      }
      setPending(undefined);
    },
    startOver: () => {
      stamp.current++;
      setRounds([]);
      setPending(undefined);
      setProposal(undefined);
      setText('');
    },
    clearProposal: () => setProposal(undefined),
  };
}

export type Assistant = ReturnType<typeof useAssistant>;
