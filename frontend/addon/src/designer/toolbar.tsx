import { Panel } from '@xyflow/react';
import { Button, Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@oakestra/ui';
import { ArrowDownIcon, ArrowUpIcon, CopyIcon, PlusIcon, Trash2Icon, ZapIcon } from 'lucide-react';
import { Fragment, type ReactNode, type SyntheticEvent } from 'react';

export interface ToolbarEdit {
  /** "Add a step" or "Add a step after this one". */
  addLabel: string;
  onAdd: () => void;
  onAddTrigger: () => void;
  canMoveUp: boolean;
  canMoveDown: boolean;
  onMove: (delta: -1 | 1) => void;
  canDuplicate: boolean;
  onDuplicate: () => void;
  canDelete: boolean;
  onDelete: () => void;
}

// The canvas listens for pointer events on everything inside it, so a click here would also be a pane click or the start of a pan.
const stop = (e: SyntheticEvent) => e.stopPropagation();

/** The name is also the accessible name; the shortcut only shows in the tip. */
export function Tool({ label, shortcut, keys, disabled, onClick, children }: { label: string; shortcut?: string; keys?: string; disabled?: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label={label}
          aria-keyshortcuts={keys}
          disabled={disabled}
          onClick={onClick}
          className="oas:size-7 oas:focus-visible:ring-2 oas:focus-visible:ring-ring"
        >
          {children}
        </Button>
      </TooltipTrigger>
      <TooltipContent side="right" sideOffset={6}>
        {label}
        {shortcut ? <span className="oas:ml-2 oas:font-mono oas:opacity-70">{shortcut}</span> : null}
      </TooltipContent>
    </Tooltip>
  );
}

/**
 * The buttons that change the canvas, floating over it next to the zoom controls. `edit` is left out
 * when the designer is read-only; `tools` is a group a page adds at the end.
 */
export function Toolbar({ edit, tools }: { edit?: ToolbarEdit; tools?: ReactNode }) {
  const groups: ReactNode[] = [];
  if (edit) {
    groups.push(
      <Fragment key="add">
        <Tool label={edit.addLabel} shortcut="Ins" keys="Insert" onClick={edit.onAdd}>
          <PlusIcon aria-hidden />
        </Tool>
        <Tool label="Add a trigger" onClick={edit.onAddTrigger}>
          <ZapIcon aria-hidden />
        </Tool>
      </Fragment>,
      <Fragment key="move">
        <Tool label="Move up" shortcut="Alt+Up" keys="Alt+ArrowUp" disabled={!edit.canMoveUp} onClick={() => edit.onMove(-1)}>
          <ArrowUpIcon aria-hidden />
        </Tool>
        <Tool label="Move down" shortcut="Alt+Down" keys="Alt+ArrowDown" disabled={!edit.canMoveDown} onClick={() => edit.onMove(1)}>
          <ArrowDownIcon aria-hidden />
        </Tool>
      </Fragment>,
      <Fragment key="change">
        <Tool label="Duplicate" shortcut="Ctrl+D" keys="Control+D Meta+D" disabled={!edit.canDuplicate} onClick={edit.onDuplicate}>
          <CopyIcon aria-hidden />
        </Tool>
        <Tool label="Delete" shortcut="Del" keys="Delete" disabled={!edit.canDelete} onClick={edit.onDelete}>
          <Trash2Icon aria-hidden />
        </Tool>
      </Fragment>,
    );
  }
  if (tools) groups.push(<Fragment key="tools">{tools}</Fragment>);
  if (groups.length === 0) return null;
  return (
    <Panel position="top-left">
      <TooltipProvider delayDuration={300}>
        {/* eslint-disable-next-line jsx-a11y/click-events-have-key-events */}
        <div
          role="toolbar"
          aria-label="Designer actions"
          aria-orientation="vertical"
          onClick={stop}
          onDoubleClick={stop}
          onPointerDown={stop}
          onMouseDown={stop}
          onWheel={stop}
          className="nodrag nopan nowheel oas:flex oas:flex-col oas:items-center oas:overflow-hidden oas:rounded-md oas:border oas:bg-background oas:p-0.5 oas:shadow-xs"
        >
          {groups.map((g, i) => (
            <Fragment key={i}>
              {i > 0 ? <span aria-hidden className="oas:my-0.5 oas:h-px oas:w-5 oas:bg-border" /> : null}
              {g}
            </Fragment>
          ))}
        </div>
      </TooltipProvider>
    </Panel>
  );
}
