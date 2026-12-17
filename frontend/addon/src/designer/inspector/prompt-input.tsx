import { Button, FieldDescription, FieldError, FieldLabel } from '@oakestra/ui';
import { useRef, useState } from 'react';

import type { CatalogInput, Json } from '../../api/types';
import type { DataGroup } from '../data';
import { useDesigner } from '../context';
import { inputLabel } from './input-control';
import { TemplateText } from './template-text';
import { templateOf, ValuePicker } from './value-picker';

/** The built-in prompt of a step type, when its catalog entry gives one. */
export const builtInPrompt = (input: CatalogInput): string | undefined => (typeof input.default === 'string' && input.default !== '' ? input.default : undefined);

/**
 * What the prompt becomes when its text is edited: nothing is stored while it equals the built-in
 * prompt, so a step keeps following the built-in one as it improves.
 */
export function promptValue(text: string, builtIn: string | undefined): string | undefined {
  // The server reads an empty prompt, and one equal to the built-in text but for surrounding space, as the built-in one.
  if (text.trim() === '' || (builtIn !== undefined && text.trim() === builtIn.trim())) return undefined;
  return text;
}

/**
 * The instruction an agent step gets, first and tall. Without a value of its own it shows the
 * built-in prompt, editable in place; once changed it says so and offers the built-in one back.
 */
export function PromptInput({ id, input, value, onChange, readOnly, error, data }: { id: string; input: CatalogInput; value: Json | undefined; onChange: (next: Json | undefined) => void; readOnly: boolean; error?: string; data: readonly DataGroup[] }) {
  const { samples } = useDesigner();
  const ref = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  const builtIn = builtInPrompt(input);
  const own = typeof value === 'string' ? value : undefined;
  const stored = own ?? builtIn ?? '';
  // While nothing is stored the field shows what was typed (emptied to write anew, or the built-in text
  // with a space more), not the built-in text again; any change from outside (undo, YAML) replaces it.
  const [draft, setDraft] = useState(stored);
  const [seen, setSeen] = useState(own);
  if (own !== seen) {
    setSeen(own);
    setDraft(stored);
  }
  const text = own ?? draft;
  const changed = builtIn !== undefined && promptValue(own ?? '', builtIn) !== undefined;
  const set = (next: string) => {
    const v = promptValue(next, builtIn);
    setDraft(next);
    setSeen(v);
    onChange(v);
  };
  return (
    <div className="oas:flex oas:flex-col oas:gap-1.5">
      <div className="oas:flex oas:items-center oas:justify-between oas:gap-2">
        <FieldLabel htmlFor={id}>{input.required ? inputLabel(input) : `${inputLabel(input)} (optional)`}</FieldLabel>
        {readOnly ? null : (
          <ValuePicker
            data={data}
            samples={samples}
            target={input}
            placement="text"
            label={inputLabel(input)}
            onPick={(path) => {
              const el = ref.current;
              const at = el?.selectionStart ?? text.length;
              const end = el?.selectionEnd ?? at;
              set(text.slice(0, at) + templateOf(path) + text.slice(end));
            }}
          />
        )}
      </div>
      <TemplateText id={id} editorRef={ref} multiline rows={14} value={text} readOnly={readOnly} className="oas:font-mono oas:text-xs" data={data} target={input} onChange={set} />
      {changed ? (
        <div className="oas:flex oas:flex-wrap oas:items-center oas:justify-between oas:gap-2">
          <span className="oas:text-xs oas:text-muted-foreground">Changed from the built-in prompt.</span>
          {readOnly ? null : (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                setDraft(builtIn);
                setSeen(undefined);
                onChange(undefined);
              }}
            >
              Use the built-in prompt
            </Button>
          )}
        </div>
      ) : builtIn !== undefined ? (
        <span className="oas:text-xs oas:text-muted-foreground">This is the built-in prompt. Edit it to change it for this step.</span>
      ) : null}
      {input.description ? <FieldDescription>{input.description}</FieldDescription> : null}
      {error ? <FieldError>{error}</FieldError> : null}
    </div>
  );
}
