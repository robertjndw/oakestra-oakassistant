import { Alert, AlertDescription, Button } from '@oakestra/ui';
import { LoaderCircleIcon, RefreshCwIcon } from 'lucide-react';

import { type SetupStep, useVerifyStep } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { CheckList } from '../../components/checks';
import { formatRelative } from '../../lib';

export interface StepProps {
  step: SetupStep;
  admin: boolean;
  /** Called when a verification came back done, so the checklist moves on. */
  onDone: () => void;
}

/** Runs the backend's verification of one step; the refreshed checklist arrives through the query. */
export function useStepVerifier(step: SetupStep, onDone: () => void) {
  const mutation = useVerifyStep();
  const verify = async (): Promise<SetupStep | undefined> => {
    try {
      const result = await mutation.mutateAsync(step.id);
      if (result.status === 'done') onDone();
      return result;
    } catch {
      return undefined;
    }
  };
  return { verify, pending: mutation.isPending, error: mutation.error };
}

/**
 * What the backend says about a step: its message and hint, then one line per check. The step's
 * own message repeats the first failing check, so it is left out when a check already says it.
 */
export function StepStatus({ step, checking }: { step: SetupStep; checking?: boolean }) {
  const repeated = step.checks.some((c) => !c.ok && c.message === step.message);
  const showMessage = step.status !== 'done' && !!step.message && !repeated;
  return (
    <div className="oas:space-y-3" aria-live="polite">
      {checking ? (
        <p className="oas:flex oas:items-center oas:gap-2 oas:text-sm oas:text-muted-foreground" role="status">
          <LoaderCircleIcon className="oas:size-4 oas:animate-spin" aria-hidden />
          Checking now. Some checks talk to GitHub or the language model and can take a little while.
        </p>
      ) : null}
      {showMessage ? (
        <Alert variant={step.status === 'failing' ? 'destructive' : 'warning'}>
          <AlertDescription>
            <p className="oas:font-medium oas:text-foreground">{step.message}</p>
            {step.hint ? <p>{step.hint}</p> : null}
          </AlertDescription>
        </Alert>
      ) : null}
      <CheckList checks={step.checks} />
      {step.checked_at != null && step.status !== 'blocked' ? (
        <p className="oas:text-xs oas:text-muted-foreground">Last checked {formatRelative(step.checked_at)}.</p>
      ) : null}
    </div>
  );
}

export function CheckAgainButton({
  onClick,
  pending,
  label = 'Check again',
  variant = 'outline',
}: {
  onClick: () => void;
  pending: boolean;
  label?: string;
  variant?: 'outline' | 'default';
}) {
  return (
    <Button type="button" variant={variant} onClick={onClick} disabled={pending}>
      {pending ? <LoaderCircleIcon className="oas:animate-spin" aria-hidden /> : <RefreshCwIcon aria-hidden />}
      {pending ? 'Checking...' : label}
    </Button>
  );
}

/** Steps with nothing to type: the environment of the addon decides, the page only checks it. */
export function EnvironmentStep({ step, admin, onDone }: StepProps) {
  const { verify, pending, error } = useStepVerifier(step, onDone);
  return (
    <div className="oas:space-y-4">
      <p className="oas:text-sm oas:text-muted-foreground">
        There is nothing to enter here. This is set in the environment of the addon by whoever installed it, so
        {admin ? ' ask them if a check below fails.' : ' an administrator has to fix it if a check below fails.'}
      </p>
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="The check could not be run" error={error} />
      {admin ? (
        <CheckAgainButton pending={pending} onClick={() => void verify()} />
      ) : null}
    </div>
  );
}
