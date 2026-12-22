import {
  Button,
  cn,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Stack,
} from '@oakestra/ui';
import { CircleCheckIcon, CircleXIcon, LoaderCircleIcon } from 'lucide-react';
import { type ReactNode, useState } from 'react';

import type { Check } from '../api';
import { BackendErrorAlert } from './backend-error';

/**
 * The lines of a verification: one per check with a pass or fail icon, its message and, for a
 * failing one, how to fix it. The backend's texts are shown as they are.
 */
export function CheckList({ checks, className }: { checks: Check[]; className?: string }) {
  if (checks.length === 0) return null;
  return (
    <ul className={cn('oas:space-y-2', className)} aria-label="Checks">
      {checks.map((check) => (
        <li key={check.id} className="oas:flex oas:gap-2 oas:text-sm" data-check={check.id}>
          {check.ok ? (
            <CircleCheckIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-success" aria-hidden />
          ) : (
            <CircleXIcon className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-destructive" aria-hidden />
          )}
          <div className="oas:min-w-0">
            <p>
              <span className="oas:sr-only">{check.ok ? 'Passed: ' : 'Failed: '}</span>
              {check.message}
            </p>
            {!check.ok && check.hint ? (
              <p className="oas:text-muted-foreground">
                <span className="oas:font-medium oas:text-foreground">How to fix: </span>
                {check.hint}
              </p>
            ) : null}
          </div>
        </li>
      ))}
    </ul>
  );
}

/** A spinner line announced to screen readers while something runs. */
export function PendingStatus({ children }: { children: ReactNode }) {
  return (
    <p className="oas:flex oas:items-center oas:gap-2 oas:text-sm" role="status">
      <LoaderCircleIcon className="oas:size-4 oas:animate-spin" aria-hidden /> {children}
    </p>
  );
}

/** The dialog of a row's Check button: progress, then the checks or why they could not run. */
export function CheckDialog({
  name,
  description,
  pendingText,
  pending,
  error,
  checks,
  onClose,
}: {
  name: string;
  description: ReactNode;
  pendingText: string;
  pending: boolean;
  error: unknown;
  checks?: Check[];
  onClose: () => void;
}) {
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Check {name}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        {pending ? <PendingStatus>{pendingText}</PendingStatus> : null}
        <BackendErrorAlert title="Could not run the check" error={error} />
        {checks ? <CheckList checks={checks} /> : null}
        <DialogFooter>
          <Button onClick={onClose}>Close</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * The state of a "Save and check" dialog: what was saved and its last check. `result` is unset until
 * the save went through and then holds what `SavedCheckResult` shows.
 */
export function useSavedCheck(verify: { mutateAsync: (id: string) => Promise<{ checks: Check[] }>; isPending: boolean; error: unknown }) {
  const [saved, setSaved] = useState<{ id: string; name: string }>();
  const [checks, setChecks] = useState<Check[]>();
  const check = async (id: string) => {
    setChecks(undefined);
    try {
      setChecks((await verify.mutateAsync(id)).checks);
    } catch {
      // verify.error is shown in the result.
    }
  };
  const afterSave = async (target: { id: string; name: string }) => {
    setSaved(target);
    await check(target.id);
  };
  const result = saved && { name: saved.name, pending: verify.isPending, error: verify.error, checks, onCheckAgain: () => void check(saved.id) };
  return { afterSave, result };
}

/**
 * What a "Save and check" dialog shows once the save went through: the check's progress, its lines,
 * or why it could not run. The save stands either way, so a failed check offers to run the check
 * again instead of going back to a form whose next submit would create a second entry.
 */
export function SavedCheckResult({
  name,
  pendingText,
  pending,
  error,
  checks,
  onCheckAgain,
  onClose,
}: {
  name: string;
  pendingText: string;
  pending: boolean;
  error: unknown;
  checks?: Check[];
  onCheckAgain: () => void;
  onClose: () => void;
}) {
  return (
    <Stack>
      {pending ? <PendingStatus>{pendingText}</PendingStatus> : null}
      {error && !pending ? <p className="oas:text-sm">{name} is saved, but the check did not run.</p> : null}
      {pending ? null : <BackendErrorAlert title="Could not run the check" error={error} />}
      {checks ? <CheckList checks={checks} /> : null}
      <DialogFooter>
        {error && !pending ? (
          <Button variant="outline" onClick={onCheckAgain}>
            Check again
          </Button>
        ) : null}
        <Button onClick={onClose} disabled={pending}>
          Close
        </Button>
      </DialogFooter>
    </Stack>
  );
}
