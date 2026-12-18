import { Alert, AlertDescription, Button, ConfirmDialog, Skeleton } from '@oakestra/ui';
import { CircleAlertIcon } from 'lucide-react';
import { lazy, Suspense, useEffect, useRef, useState } from 'react';

import type { Catalog, WorkflowDefinition } from '../api/types';
import { ProblemList } from '../components/problem-list';
import { Composer } from './composer';
import { Thread } from './thread';
import type { Assistant } from './use-assistant';

// React Flow is most of the weight of the canvas, so it loads only when the preview shows.
const Preview = lazy(() => import('./preview'));

const HEIGHT = 'oas:h-[max(32rem,calc(100dvh-21rem))]';

/**
 * The assistant beside a read-only canvas of what it proposes. The proposal only reaches the draft
 * through `onUse`; nothing here saves anything.
 */
export function AssistantView({ assistant, draft, catalog, onUse }: { assistant: Assistant; draft: WorkflowDefinition; catalog: Catalog; onUse: (definition: WorkflowDefinition) => void }) {
  const { rounds, pending, proposal, text, setText } = assistant;
  const [selected, setSelected] = useState<string>();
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

  const shown = proposal?.definition ?? draft;
  const problems = proposal?.problems ?? [];
  const warnings = proposal?.warnings ?? [];
  const empty = (shown.triggers ?? []).length === 0 && (shown.steps ?? []).length === 0;
  const send = (message: string) => assistant.send(message, draft);

  return (
    <div className="oas:grid oas:gap-4 oas:lg:grid-cols-[26rem_minmax(0,1fr)]">
      <section aria-label="Assistant" className={`oas:flex oas:min-h-96 oas:flex-col oas:overflow-hidden oas:rounded-lg oas:border oas:bg-card ${HEIGHT}`}>
        <header className="oas:flex oas:items-center oas:justify-between oas:gap-2 oas:border-b oas:px-3 oas:py-2">
          <h2 className="oas:text-sm oas:font-medium">Describe the workflow</h2>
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
        <Thread
          rounds={rounds}
          pending={pending}
          onStop={assistant.stop}
          onSend={send}
          onShow={setSelected}
          onPick={(example) => {
            setText(example);
            input.current?.focus();
          }}
          formRef={form}
        />
        <div className="oas:border-t oas:p-3">
          <Composer value={text} onChange={setText} onSend={() => send(text)} disabled={pending !== undefined} inputRef={input} followUp={rounds.length > 0} />
        </div>
      </section>
      <section aria-label="Preview" className="oas:flex oas:min-w-0 oas:flex-col oas:gap-3">
        <div className="oas:flex oas:min-h-8 oas:items-center oas:justify-between oas:gap-2">
          <h2 className="oas:text-sm oas:font-medium">{proposal ? 'Proposal' : 'The workflow as it is now'}</h2>
          {proposal ? (
            <div className="oas:flex oas:gap-2">
              <Button type="button" size="sm" onClick={() => onUse(proposal.definition)}>
                {problems.length > 0 ? 'Use it anyway' : 'Use this'}
              </Button>
              <Button type="button" variant="outline" size="sm" onClick={assistant.clearProposal}>
                Discard
              </Button>
            </div>
          ) : null}
        </div>
        <div className={`oas:min-w-0 oas:overflow-hidden oas:rounded-lg oas:border ${HEIGHT} oas:min-h-0`}>
          {empty ? (
            // An empty flow draws only its placeholders, which would sit under this sentence and say the same less clearly.
            <p className="oas:flex oas:size-full oas:items-center oas:justify-center oas:px-6 oas:text-center oas:text-sm oas:text-muted-foreground">Nothing here yet. The proposal shows up as soon as the assistant has one.</p>
          ) : (
            <Suspense fallback={<Skeleton className="oas:size-full" />}>
              <Preview definition={shown} catalog={catalog} problems={problems} selected={selected} onSelect={setSelected} label={proposal ? 'Proposal' : 'Current workflow'} />
            </Suspense>
          )}
        </div>
        {proposal && problems.length > 0 ? (
          <Alert variant="warning">
            <CircleAlertIcon aria-hidden />
            <AlertDescription>The assistant could not repair every problem. You can use the proposal and fix them in the Designer.</AlertDescription>
          </Alert>
        ) : null}
        <ProblemList problems={problems} warnings={warnings} title="The proposal has problems" />
        <p className="oas:text-xs oas:text-muted-foreground">Nothing is saved until you use the proposal and press Save in the Designer.</p>
      </section>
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
          setSelected(undefined);
        }}
      />
    </div>
  );
}
