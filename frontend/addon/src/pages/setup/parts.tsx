import { Alert, AlertDescription, AlertTitle, Button, captionClassName, RelativeTime, Stack } from '@oakestra/ui';
import { LoaderCircleIcon, RefreshCwIcon } from 'lucide-react';

import { type SetupStep, useVerifyStep } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { CheckList } from '../../components/checks';
import { useWording } from '../../platforms/wording';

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
  // The backend does not check a finished step behind an unfinished one. The checklist still says done, so
  // without this message the button would seem to do nothing.
  const blocked = mutation.data?.status === 'blocked' && step.status !== 'blocked' ? new Error(mutation.data.message) : null;
  return { verify, pending: mutation.isPending, error: mutation.error ?? blocked };
}

/**
 * What the backend says about a step: its message and hint, then one line per check. The step's
 * own message repeats the first failing check, so it is left out when a check already says it.
 */
export function StepStatus({ step, checking }: { step: SetupStep; checking?: boolean }) {
  const { name } = useWording(step.platform);
  const repeated = step.checks.some((c) => !c.ok && c.message === step.message);
  const showMessage = step.status !== 'done' && !!step.message && !repeated;
  return (
    <Stack gap="sm" aria-live="polite">
      {checking ? (
        <p className="oas:flex oas:items-center oas:gap-2 oas:text-sm oas:text-muted-foreground" role="status">
          <LoaderCircleIcon className="oas:size-4 oas:shrink-0 oas:animate-spin" aria-hidden />
          Checking now. Some checks talk to {name} or the language model and can take a little while.
        </p>
      ) : null}
      {showMessage ? (
        <Alert variant={step.status === 'failing' ? 'destructive' : 'warning'}>
          <AlertTitle>{step.message}</AlertTitle>
          {step.hint ? <AlertDescription>{step.hint}</AlertDescription> : null}
        </Alert>
      ) : null}
      <CheckList checks={step.checks} />
      {step.checked_at != null && step.status !== 'blocked' ? (
        <p className={captionClassName}>
          Last checked <RelativeTime value={step.checked_at} />.
        </p>
      ) : null}
    </Stack>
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
    <Button type="button" variant={variant} onClick={onClick} loading={pending}>
      <RefreshCwIcon aria-hidden />
      {pending ? 'Checking...' : label}
    </Button>
  );
}

/** Steps with nothing to type: the environment of the addon decides, the page only checks it. */
export function EnvironmentStep({ step, admin, onDone }: StepProps) {
  const { verify, pending, error } = useStepVerifier(step, onDone);
  return (
    <Stack>
      <p className="oas:text-sm oas:text-muted-foreground">
        There is nothing to enter here. This is set in the environment of the addon by whoever installed it, so
        {admin ? ' ask them if a check below fails.' : ' an administrator has to fix it if a check below fails.'}
      </p>
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      {admin ? (
        <CheckAgainButton pending={pending} onClick={() => void verify()} />
      ) : null}
    </Stack>
  );
}
