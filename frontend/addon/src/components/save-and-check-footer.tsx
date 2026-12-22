import { Button, DialogFooter, SubmitButton } from '@oakestra/ui';

/** The end of a form that saves and then checks: a dialog's footer when it can be cancelled, on a page the submit button alone. */
export function SaveAndCheckFooter({ busy, submitLabel, onCancel }: { busy: boolean; submitLabel: string; onCancel?: () => void }) {
  const submit = (
    <SubmitButton pending={busy} pendingLabel="Saving and checking...">
      {submitLabel}
    </SubmitButton>
  );
  if (!onCancel) return submit;
  return (
    <DialogFooter>
      <Button type="button" variant="outline" onClick={onCancel} disabled={busy}>
        Cancel
      </Button>
      {submit}
    </DialogFooter>
  );
}
