import { Button, Input, RadioGroup, RadioGroupItem } from '@oakestra/ui';
import { useId, useState } from 'react';

import type { AssistQuestion } from '../api/types';
import { type Answer, formatAnswers } from './messages';

interface State {
  /** The option picked, or OTHER for the text field. */
  choice?: string;
  text: string;
  /** Whether the assumption is being changed; a question without one is always open. */
  changing: boolean;
}

const OTHER = '\u0000other';

/** The answer a question's state stands for; a question left alone gives none. */
function answerOf(q: AssistQuestion, s: State): Answer {
  if (q.assumption && !s.changing) return undefined;
  if (!q.options?.length || s.choice === OTHER) return s.text.trim() || undefined;
  return s.choice;
}

function Item({ q, index, state, onChange, onShow }: { q: AssistQuestion; index: number; state: State; onChange: (next: State) => void; onShow?: (path: string) => void }) {
  const id = useId();
  const open = !q.assumption || state.changing;
  const field = (
    <Input
      aria-label={`Answer to question ${index + 1}`}
      value={state.text}
      onChange={(e) => onChange({ ...state, text: e.target.value })}
      placeholder="Your answer"
      className="oas:h-8 oas:text-sm"
    />
  );
  return (
    <li className="oas:space-y-1.5">
      <div className="oas:flex oas:items-start oas:gap-2">
        <span aria-hidden className="oas:text-sm oas:text-muted-foreground">
          {index + 1}.
        </span>
        <div className="oas:min-w-0 oas:flex-1">
          {q.topic ? <p className="oas:text-xs oas:text-muted-foreground">{q.topic}</p> : null}
          <p className="oas:text-sm">{q.question}</p>
        </div>
        {q.path && onShow ? (
          <Button type="button" variant="ghost" size="xs" aria-label={`Show what question ${index + 1} is about`} onClick={() => onShow(q.path!)}>
            Show
          </Button>
        ) : null}
      </div>
      <div className="oas:space-y-1.5 oas:pl-5">
        {q.assumption && !state.changing ? (
          <div className="oas:flex oas:items-center oas:justify-between oas:gap-2">
            <p className="oas:min-w-0 oas:text-sm oas:text-muted-foreground">Assumed: {q.assumption}</p>
            <Button type="button" variant="outline" size="xs" aria-label={`Change the assumption of question ${index + 1}`} onClick={() => onChange({ ...state, changing: true })}>
              Change
            </Button>
          </div>
        ) : null}
        {open && q.options?.length ? (
          <RadioGroup aria-label={`Options for question ${index + 1}`} value={state.choice ?? ''} onValueChange={(v) => onChange({ ...state, choice: v })} className="oas:gap-1.5">
            {[...q.options, OTHER].map((o, i) => (
              <div key={o} className="oas:flex oas:items-center oas:gap-2">
                <RadioGroupItem value={o} id={`${id}-${i}`} />
                <label htmlFor={`${id}-${i}`} className="oas:text-sm">
                  {o === OTHER ? 'Something else' : o}
                </label>
              </div>
            ))}
          </RadioGroup>
        ) : null}
        {open && (state.choice === OTHER || !q.options?.length) ? field : null}
        {q.assumption && state.changing ? (
          <Button type="button" variant="ghost" size="xs" onClick={() => onChange({ text: '', changing: false })}>
            Keep the assumption
          </Button>
        ) : null}
      </div>
    </li>
  );
}

/** The newest assistant turn's questions, answered in one message. */
export function QuestionForm({ questions, disabled, onSend, onShow }: { questions: AssistQuestion[]; disabled?: boolean; onSend: (message: string) => void; onShow?: (path: string) => void }) {
  const [states, setStates] = useState<State[]>(() => questions.map(() => ({ text: '', changing: false })));
  return (
    <form
      aria-label="Questions from the assistant"
      className="oas:space-y-3 oas:rounded-lg oas:border oas:bg-card oas:p-3"
      onSubmit={(e) => {
        e.preventDefault();
        onSend(formatAnswers(questions, questions.map((q, i) => answerOf(q, states[i]!))));
      }}
    >
      <ol className="oas:space-y-3">
        {questions.map((q, i) => (
          <Item key={i} q={q} index={i} state={states[i]!} onChange={(next) => setStates((all) => all.map((s, j) => (j === i ? next : s)))} onShow={onShow} />
        ))}
      </ol>
      <Button type="submit" size="sm" disabled={disabled}>
        Send answers
      </Button>
    </form>
  );
}

/** An older turn's questions, kept as a record; the next message holds the answers. */
export function QuestionRecord({ questions }: { questions: AssistQuestion[] }) {
  return (
    <ol aria-label="Questions that were asked" className="oas:space-y-1 oas:text-sm oas:text-muted-foreground">
      {questions.map((q, i) => (
        <li key={i}>
          {i + 1}. {q.question}
        </li>
      ))}
    </ol>
  );
}
