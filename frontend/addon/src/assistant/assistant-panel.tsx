import { Button, ConfirmDialog } from '@oakestra/ui';
import { useEffect, useRef, useState } from 'react';

import type { WorkflowDefinition } from '../api/types';
import { listSteps } from '../designer/model';
import { type Changes, changeSummary, removedSummary } from './changes';
import { Composer } from './composer';
import { Thread } from './thread';
import type { Assistant } from './use-assistant';

const count = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`;

/** What the proposal is and what it changes, with the two ways to answer it. */
function ProposalBar({ definition, problems, changes, onUse, onDiscard }: { definition: WorkflowDefinition; problems: number; changes: Changes; onUse: () => void; onDiscard: () => void }) {
  const removed = removedSummary(changes);
  return (
    <section aria-label="Proposal" className="oas:space-y-2 oas:border-b oas:bg-muted/40 oas:px-3 oas:py-2.5">
      <div className="oas:flex oas:items-start oas:justify-between oas:gap-2">
        <div className="oas:min-w-0 oas:text-sm">
          <p className="oas:font-medium">
            Proposal: {count(definition.triggers?.length ?? 0, 'trigger')}, {count(listSteps(definition).length, 'step')}
            {problems > 0 ? <span className="oas:font-normal oas:text-destructive">, {count(problems, 'problem')}</span> : null}
          </p>
          <p className="oas:text-xs oas:text-muted-foreground">{changeSummary(changes)}</p>
          {removed ? <p className="oas:text-xs oas:text-muted-foreground">{removed.charAt(0).toUpperCase() + removed.slice(1)}</p> : null}
        </div>
        <div className="oas:flex oas:shrink-0 oas:gap-1.5">
          <Button type="button" size="sm" onClick={onUse}>
            {problems > 0 ? 'Use it anyway' : 'Use this'}
          </Button>
          <Button type="button" variant="outline" size="sm" onClick={onDiscard}>
            Discard
          </Button>
        </div>
      </div>
      <p className="oas:text-xs oas:text-muted-foreground">Nothing is saved until you use it and press Save.</p>
    </section>
  );
}

/**
 * The conversation in the editor's side panel. The proposal shows on the editor's canvas and only
 * reaches the draft through `onUse`; nothing here saves anything.
 */
export function AssistantPanel({ assistant, draft, changes, onUse, onShow }: { assistant: Assistant; draft: WorkflowDefinition; changes?: Changes; onUse: (definition: WorkflowDefinition) => void; onShow: (key: string | undefined) => void }) {
  const { rounds, pending, proposal, text, setText } = assistant;
  const [confirm, setConfirm] = useState(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const form = useRef<HTMLDivElement>(null);

  // After a turn ends focus goes where the person acts next: the first question, else the message box.
  const wasPending = useRef(pending !== undefined);
  useEffect(() => {
    if (wasPending.current && !pending) {
      const first = form.current?.querySelector<HTMLElement>('input, button[role="radio"], textarea');
      (first ?? input.current)?.focus();
    }
    wasPending.current = pending !== undefined;
  }, [pending]);

  const send = (message: string) => assistant.send(message, draft);

  return (
    <>
      <header className="oas:flex oas:items-center oas:justify-between oas:gap-2 oas:border-b oas:px-3 oas:py-2">
        <h3 className="oas:text-sm oas:font-semibold">Describe the workflow</h3>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          onClick={() => {
            if (rounds.length > 0 || proposal) setConfirm(true);
            else assistant.startOver();
          }}
        >
          Start over
        </Button>
      </header>
      {proposal && changes ? <ProposalBar definition={proposal.definition} problems={proposal.problems.length} changes={changes} onUse={() => onUse(proposal.definition)} onDiscard={assistant.clearProposal} /> : null}
      <Thread
        rounds={rounds}
        pending={pending}
        onStop={assistant.stop}
        onSend={send}
        onShow={onShow}
        onPick={(example) => {
          setText(example);
          input.current?.focus();
        }}
        formRef={form}
      />
      <div className="oas:border-t oas:p-3">
        <Composer value={text} onChange={setText} onSend={() => send(text)} disabled={pending !== undefined} inputRef={input} followUp={rounds.length > 0} />
      </div>
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title="Start over?"
        description="The conversation and the proposal are dropped. The draft in the editor stays as it is."
        confirmLabel="Start over"
        destructive
        onConfirm={() => {
          assistant.startOver();
          setConfirm(false);
          onShow(undefined);
        }}
      />
    </>
  );
}
