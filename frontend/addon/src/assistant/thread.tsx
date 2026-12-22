import { Alert, AlertDescription, Button } from '@oakestra/ui';
import { CircleAlertIcon } from 'lucide-react';
import { type Ref, useEffect, useRef, useState } from 'react';

import { describeProposal, type Round } from './messages';
import { QuestionForm, QuestionRecord } from './question-form';

const EXAMPLES = [
  'Review a pull request when someone asks for it with a comment, and post the findings as one review',
  'Triage new issues: label them and ask for what is missing',
  'Every Monday at 8, write a report of last week\'s merged pull requests and send it to the team chat',
  'When an alert webhook arrives, open an issue with the details',
];

const EDIT_EXAMPLES = [
  'Also post a short summary to the team chat when the run ends',
  'Only run this for issues with the bug label',
  'Ask before anything is written to the repository',
  'Explain what each step does',
];

/** Seconds since `since`, and after a while a hint that a slow model is not a stuck one. */
function Waiting({ since, onStop }: { since: number; onStop: () => void }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  const seconds = Math.max(0, Math.floor((now - since) / 1000));
  return (
    <div role="status" className="oas:space-y-1.5 oas:text-sm oas:text-muted-foreground">
      <p>Writing the workflow... {seconds} s</p>
      {seconds >= 15 ? <p>Local models can take a few minutes. You can keep this page open.</p> : null}
      <Button type="button" variant="outline" size="xs" onClick={onStop}>
        Stop waiting
      </Button>
    </div>
  );
}

function Reply({ round }: { round: Round }) {
  const reply = round.reply!;
  const problems = reply.problems?.length ?? 0;
  return (
    <div className="oas:space-y-1.5">
      <p className="oas:text-sm oas:whitespace-pre-wrap">{reply.message}</p>
      {reply.definition ? (
        <p className="oas:text-sm">
          {describeProposal(reply.definition)}
          {problems > 0 ? <span className="oas:text-destructive">. It still has {problems === 1 ? '1 problem' : `${problems} problems`}</span> : null}
        </p>
      ) : null}
      <p className="oas:text-xs oas:text-muted-foreground">
        {reply.model ? `Written by ${reply.model}` : 'Written by the model'}
        {reply.attempts > 1 ? `, ${reply.attempts} tries` : ''}
      </p>
    </div>
  );
}

/** The rounds oldest first, as a log a screen reader announces from. */
export function Thread({
  rounds,
  pending,
  onStop,
  onSend,
  onShow,
  onPick,
  formRef,
  editing = false,
}: {
  rounds: Round[];
  pending?: { id: number; startedAt: number };
  onStop: () => void;
  onSend: (message: string) => void;
  onShow?: (path: string) => void;
  onPick: (example: string) => void;
  formRef?: Ref<HTMLDivElement>;
  /** The draft already has triggers or steps, so the examples are changes rather than new workflows. */
  editing?: boolean;
}) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [rounds, pending]);
  if (rounds.length === 0) {
    return (
      <div className="oas:flex oas:min-h-0 oas:flex-1 oas:flex-col oas:gap-3 oas:overflow-y-auto oas:p-3">
        <p className="oas:text-sm oas:text-muted-foreground">
          {editing
            ? 'Say what to change. The assistant changes the workflow, asks where something is unclear, and shows the result on the canvas. Try one of these.'
            : 'Say what the workflow should do. The assistant writes it, asks where something is unclear, and shows it on the canvas. Try one of these.'}
        </p>
        <ul aria-label="Examples" className="oas:flex oas:flex-col oas:items-start oas:gap-1.5">
          {(editing ? EDIT_EXAMPLES : EXAMPLES).map((e) => (
            <li key={e}>
              <Button type="button" variant="outline" size="sm" className="oas:h-auto oas:whitespace-normal oas:py-1.5 oas:text-left oas:font-normal" onClick={() => onPick(e)}>
                {e}
              </Button>
            </li>
          ))}
        </ul>
      </div>
    );
  }
  return (
    <div ref={box} role="log" aria-live="polite" aria-label="Conversation" className="oas:flex oas:min-h-0 oas:flex-1 oas:flex-col oas:gap-4 oas:overflow-y-auto oas:p-3">
      {rounds.map((round, i) => {
        const newest = i === rounds.length - 1;
        const questions = round.reply?.questions ?? [];
        return (
          <div key={round.id} className="oas:flex oas:flex-col oas:gap-3">
            <p className="oas:ml-auto oas:max-w-[85%] oas:rounded-lg oas:bg-muted oas:px-3 oas:py-2 oas:text-sm oas:whitespace-pre-wrap">{round.user}</p>
            {round.reply ? <Reply round={round} /> : null}
            {round.reply && questions.length > 0 ? (
              newest && !pending ? (
                <div ref={formRef}>
                  <QuestionForm key={round.id} questions={questions} onSend={onSend} onShow={onShow} />
                </div>
              ) : (
                <QuestionRecord questions={questions} />
              )
            ) : null}
            {round.error ? (
              <Alert variant="destructive">
                <CircleAlertIcon aria-hidden />
                <AlertDescription>{round.error} What you wrote is back in the message box.</AlertDescription>
              </Alert>
            ) : null}
            {pending?.id === round.id ? <Waiting since={pending.startedAt} onStop={onStop} /> : null}
          </div>
        );
      })}
    </div>
  );
}
