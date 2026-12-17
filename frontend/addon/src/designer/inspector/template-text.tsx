import { Input, Textarea } from '@oakestra/ui';
import { type KeyboardEvent, type RefObject, useEffect, useId, useLayoutEffect, useRef, useState } from 'react';

import { accepts, type DataGroup, type DataNode, flatten, type Placement, type Target, typeWords } from '../data';

const MAX_SHOWN = 50;

/** An open `{{` before the caret: where it starts and what was typed after it. */
export function openTemplate(text: string, caret: number): { start: number; query: string } | undefined {
  const m = /\{\{\s*([\w.]*)$/.exec(text.slice(0, caret));
  return m ? { start: m.index, query: m[1] ?? '' } : undefined;
}

/** The text with the open template from `start` to the caret replaced by a closed one, and where the caret goes. */
export function closeTemplate(text: string, start: number, caret: number, path: string): { text: string; caret: number } {
  const snippet = `{{ ${path} }}`;
  // What was typed may already be closed after the caret; the braces are not doubled.
  const after = text.slice(caret).replace(/^\s*\}\}/, '');
  return { text: text.slice(0, start) + snippet + after, caret: start + snippet.length };
}

/** Whether the template would be the whole value, which the server types more strictly than text around it. */
export function placementOf(text: string, start: number, caret: number): Placement {
  return text.slice(0, start).trim() === '' && text.slice(caret).replace(/^\s*\}\}/, '').trim() === '' ? 'whole' : 'text';
}

/** What `{{` offers here: what fits the input, filtered by what was typed after it. */
export function suggestions(groups: readonly DataGroup[], target: Target, placement: Placement, query: string): DataNode[] {
  const q = query.toLowerCase();
  const found = flatten(groups).filter((n) => accepts(target, n, placement) && n.path.toLowerCase().includes(q));
  // What starts with the typed text comes first; the rest keeps the nearest-step-first order.
  const starts = (n: DataNode) => Number(!n.path.toLowerCase().startsWith(q));
  return found.sort((a, b) => starts(a) - starts(b)).slice(0, MAX_SHOWN);
}

/**
 * A text field where typing `{{` opens the values this input can read, filtered as one types. Arrow
 * keys move, Enter puts the closed template in, Escape closes the list without leaving the field.
 */
export function TemplateText({
  id,
  value,
  onChange,
  multiline,
  rows = 4,
  readOnly,
  maxLength,
  list,
  className,
  data,
  target,
  editorRef,
  label,
}: {
  id: string;
  value: string;
  onChange: (next: string) => void;
  multiline: boolean;
  rows?: number;
  readOnly: boolean;
  maxLength?: number;
  list?: string;
  className?: string;
  data: readonly DataGroup[];
  target: Target;
  editorRef?: RefObject<(HTMLInputElement & HTMLTextAreaElement) | null>;
  label?: string;
}) {
  const own = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  const ref = editorRef ?? own;
  const listId = useId();
  const [open, setOpen] = useState<{ start: number; caret: number; query: string }>();
  const [active, setActive] = useState(0);
  const caretAfter = useRef<number | undefined>(undefined);
  const items = open && !readOnly ? suggestions(data, target, placementOf(value, open.start, open.caret), open.query) : [];
  const shown = items.length > 0;

  // The value comes back through the parent, so the caret is placed once the field shows it.
  useLayoutEffect(() => {
    if (caretAfter.current === undefined) return;
    ref.current?.setSelectionRange(caretAfter.current, caretAfter.current);
    caretAfter.current = undefined;
  });

  const listRef = useRef<HTMLUListElement>(null);
  // A prompt is tall, so the list under it can open below the fold of the panel.
  useEffect(() => {
    if (shown) listRef.current?.scrollIntoView({ block: 'nearest' });
  }, [shown]);
  useEffect(() => {
    if (shown) listRef.current?.children[active]?.scrollIntoView({ block: 'nearest' });
  }, [shown, active]);

  const look = (text: string, caret: number) => {
    const t = openTemplate(text, caret);
    setOpen(t && { ...t, caret });
    setActive(0);
  };
  const choose = (n: DataNode) => {
    if (!open) return;
    const next = closeTemplate(value, open.start, open.caret, n.path);
    setOpen(undefined);
    onChange(next.text);
    caretAfter.current = next.caret;
  };
  const onKeyDown = (e: KeyboardEvent) => {
    if (!shown) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      setActive((a) => (a + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length);
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault();
      choose(items[Math.min(active, items.length - 1)]!);
    } else if (e.key === 'Escape') {
      // The designer's own Escape (leaving the selection) must not run as well.
      e.preventDefault();
      e.stopPropagation();
      setOpen(undefined);
    }
  };
  const optionId = (i: number) => `${listId}-${i}`;
  const props = {
    id,
    value,
    readOnly,
    maxLength,
    className,
    'aria-label': label,
    'aria-autocomplete': 'list' as const,
    'aria-controls': shown ? listId : undefined,
    'aria-activedescendant': shown ? optionId(Math.min(active, items.length - 1)) : undefined,
    onKeyDown,
    onBlur: () => setOpen(undefined),
    onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
      onChange(e.target.value);
      look(e.target.value, e.target.selectionStart ?? e.target.value.length);
    },
  };
  return (
    <div className="oas:relative">
      {multiline ? <Textarea ref={ref} rows={rows} {...props} /> : <Input ref={ref} list={list} {...props} />}
      {shown ? (
        <ul
          ref={listRef}
          id={listId}
          role="listbox"
          aria-label="Values to insert"
          className="oas:absolute oas:z-50 oas:mt-1 oas:max-h-60 oas:w-full oas:overflow-auto oas:rounded-md oas:border oas:bg-popover oas:p-1 oas:text-popover-foreground oas:shadow-xs"
        >
          {items.map((n, i) => (
            // The keys work on the field, which keeps the focus and names the active option.
            // eslint-disable-next-line jsx-a11y/click-events-have-key-events
            <li
              key={n.path}
              id={optionId(i)}
              role="option"
              aria-selected={i === active}
              // The field keeps the focus, so typing goes on where it was.
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => choose(n)}
              className="oas:flex oas:cursor-pointer oas:items-baseline oas:justify-between oas:gap-2 oas:rounded-sm oas:px-2 oas:py-1 oas:text-sm oas:aria-selected:bg-accent"
            >
              <span className="oas:truncate oas:font-mono oas:text-xs">{n.path}</span>
              <span className="oas:shrink-0 oas:text-xs oas:text-muted-foreground">{typeWords(n.type)}</span>
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
