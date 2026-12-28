import { Button } from '@oakestra/ui';
import { ChevronUpIcon, CircleAlertIcon } from 'lucide-react';
import { type KeyboardEvent, type ReactNode, type Ref, useId, useRef } from 'react';

import type { Problem } from '../api/types';

/**
 * The draft's problems: a button that opens the list. Floats over the canvas, so the canvas does not move
 * when the background check finds or clears problems.
 */
export function ProblemPanel({ problems, title, open, onOpen, where, onPick, action, ref }: { problems: readonly Problem[]; title: string; open: boolean; onOpen: (open: boolean) => void; where: (problem: Problem) => string; onPick: (problem: Problem) => void; action?: ReactNode; ref?: Ref<HTMLDivElement> }) {
  const heading = useId();
  const button = useRef<HTMLButtonElement>(null);
  if (!open) {
    return (
      <Button ref={button} type="button" variant="outline" size="sm" aria-expanded={false} onClick={() => onOpen(true)} className="oas:pointer-events-auto oas:bg-background oas:text-destructive oas:shadow-xs">
        <CircleAlertIcon aria-hidden /> {title}
      </Button>
    );
  }
  const close = () => {
    onOpen(false);
    // The button only exists after the list has closed.
    requestAnimationFrame(() => button.current?.focus());
  };
  return (
    // Escape closes the panel from anywhere inside it.
    // eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions
    <div
      ref={ref}
      role="group"
      aria-labelledby={heading}
      tabIndex={-1}
      data-problem-panel
      onKeyDown={(e: KeyboardEvent) => {
        if (e.key === 'Escape') close();
      }}
      className="nodrag nopan nowheel oas:pointer-events-auto oas:flex oas:max-h-64 oas:w-80 oas:max-w-full oas:flex-col oas:overflow-hidden oas:rounded-lg oas:border oas:border-destructive/40 oas:bg-background oas:text-sm oas:shadow-xs oas:outline-none oas:focus-visible:ring-2 oas:focus-visible:ring-ring"
    >
      <div className="oas:flex oas:shrink-0 oas:items-center oas:gap-2 oas:border-b oas:py-1 oas:pr-1 oas:pl-3 oas:text-destructive">
        <CircleAlertIcon aria-hidden className="oas:size-4 oas:shrink-0" />
        <h3 id={heading} className="oas:min-w-0 oas:flex-1 oas:font-medium">
          {title}
        </h3>
        <Button type="button" variant="ghost" size="icon-sm" aria-label="Hide the problems" aria-expanded onClick={close} className="oas:text-muted-foreground">
          <ChevronUpIcon aria-hidden />
        </Button>
      </div>
      <ul aria-label="Where the problems are" className="oas:min-h-0 oas:flex-1 oas:divide-y oas:overflow-auto">
        {problems.map((p, i) => (
          <li key={`${p.path}-${i}`}>
            <button type="button" className="oas:block oas:w-full oas:px-3 oas:py-2 oas:text-left oas:hover:bg-accent oas:focus-visible:bg-accent oas:focus-visible:outline-none" onClick={() => onPick(p)}>
              <span className="oas:block oas:font-medium">{where(p)}</span>
              <span className="oas:block oas:break-words oas:text-muted-foreground">{p.message}</span>
            </button>
          </li>
        ))}
      </ul>
      {action ? <div className="oas:shrink-0 oas:border-t oas:p-2">{action}</div> : null}
    </div>
  );
}
