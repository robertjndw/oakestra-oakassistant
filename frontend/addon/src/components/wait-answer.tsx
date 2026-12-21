import { Alert, AlertDescription, Button, Field, FieldDescription, FieldLabel, SectionCard, Textarea } from '@oakestra/ui';
import { CircleXIcon, InfoIcon } from 'lucide-react';
import { useId, useState } from 'react';

import { errorText, type RunDetail, type RunStep, useAnswerRun, useIsAdmin, useRefreshRun } from '../api';
import { formatTime } from '../lib';

/** The server's bound on an answer's note, in characters. */
export const MAX_NOTE = 1000;

/** The open waits of a run that an admin answers from this page: those with at least one button. */
export const answerableWaits = (run: RunDetail): RunStep[] =>
  run.state === 'waiting' || run.state === 'running'
    ? run.steps.filter((s) => s.kind === 'wait' && s.state === 'waiting' && !!s.step_id && (s.waits_for?.answers?.length ?? 0) > 0)
    : [];

const isConflict = (error: unknown) => (error as { status?: number } | null)?.status === 409;

function WaitAnswer({ run, step }: { run: RunDetail; step: RunStep }) {
  const admin = useIsAdmin();
  const answer = useAnswerRun();
  const refresh = useRefreshRun();
  const noteId = useId();
  const [note, setNote] = useState('');
  const [chosen, setChosen] = useState<string>();
  const [problem, setProblem] = useState<{ conflict: boolean; text: string }>();
  const answers = step.waits_for?.answers ?? [];
  const message = step.waits_for?.message;
  const tooLong = [...note].length > MAX_NOTE;

  const send = (name: string) => {
    setChosen(name);
    setProblem(undefined);
    const trimmed = note.trim();
    answer.mutate(
      { runId: run.id, step: step.step_id!, case: name, ...(trimmed ? { note: trimmed } : {}) },
      {
        onSuccess: () => setNote(''),
        onError: (e) => {
          if (isConflict(e)) {
            setProblem({ conflict: true, text: 'The run no longer waits here: someone answered already, the wait timed out or the run was cancelled.' });
            void refresh(run.id);
          } else setProblem({ conflict: false, text: errorText(e) });
        },
      },
    );
  };

  return (
    <SectionCard
      title="Waiting for an answer"
      description={step.deadline ? `The run waits until ${formatTime(step.deadline)} at the latest (step ${step.step_id}).` : `The step ${step.step_id} waits for an answer.`}
    >
      <div className="oas:flex oas:flex-col oas:gap-4" role="group" aria-label={`Answer ${step.step_id}`}>
        {message ? (
          // The message may carry what a model or a webhook wrote, so it is only ever a text node.
          <p className="oas:text-sm oas:whitespace-pre-wrap oas:break-words" data-testid="wait-message">
            {message}
          </p>
        ) : null}
        {problem ? (
          <Alert variant={problem.conflict ? 'info' : 'destructive'}>
            {problem.conflict ? <InfoIcon aria-hidden /> : <CircleXIcon aria-hidden />}
            <AlertDescription>{problem.text}</AlertDescription>
          </Alert>
        ) : null}
        {admin ? (
          <>
            <Field className="oas:gap-1.5">
              <FieldLabel htmlFor={noteId}>Note (optional)</FieldLabel>
              <Textarea id={noteId} value={note} rows={3} maxLength={MAX_NOTE} aria-invalid={tooLong ? true : undefined} onChange={(e) => setNote(e.target.value)} />
              <FieldDescription>
                Later steps read it as the wait&apos;s event.note, and who answered as event.by. {[...note].length}/{MAX_NOTE}
              </FieldDescription>
            </Field>
            <div className="oas:flex oas:flex-wrap oas:gap-2">
              {answers.map((name) => (
                <Button key={name} type="button" variant="outline" disabled={answer.isPending || tooLong} loading={answer.isPending && chosen === name} onClick={() => send(name)}>
                  {name}
                </Button>
              ))}
            </div>
          </>
        ) : (
          <p className="oas:text-sm oas:text-muted-foreground">An admin answers here with one of: {answers.join(', ')}.</p>
        )}
      </div>
    </SectionCard>
  );
}

/** The answer panels of a run's open waits; nothing when none waits for a button. */
export function WaitAnswers({ run }: { run: RunDetail }) {
  const waits = answerableWaits(run);
  if (waits.length === 0) return null;
  return (
    <>
      {waits.map((step) => (
        <WaitAnswer key={`${step.path}|${step.iteration ?? ''}`} run={run} step={step} />
      ))}
    </>
  );
}
