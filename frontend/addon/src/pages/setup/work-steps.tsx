import { useAddonPath, usePreference } from '@oakestra/dashboard-sdk';
import { Alert, AlertDescription, AlertTitle, Button, cn, focusRingClassName, Inline, InlineCode, QueryErrorAlert, Stack } from '@oakestra/ui';
import { CircleXIcon, ZapIcon } from 'lucide-react';
import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { Link } from 'react-router';

import { isLiveRun, useLLMEndpoints, useRepositories, useRun } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { decisionHealth } from '../../components/decision-model-card';
import { DecisionModelDialog } from '../../components/decision-model-dialog';
import { LLMEndpointForm } from '../../components/llm-endpoint-form';
import { AddRepositoryForm } from '../../components/repository-form';
import { RunSteps } from '../../components/run-steps';
import { RunWorkflowForm } from '../../components/run-workflow-form';
import { formatRelative, RUN_STATE_LABELS, RunStateBadge } from '../../lib';
import { CheckAgainButton, type StepProps, StepStatus, useStepVerifier } from './parts';

export function LLMStep({ step, admin, onDone }: StepProps) {
  const endpoints = useLLMEndpoints();
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const endpoint = endpoints.data?.find((e) => e.is_default) ?? endpoints.data?.[0];
  return (
    <Stack>
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      {admin && endpoints.isSuccess ? (
        <LLMEndpointForm
          idPrefix="llm-step"
          endpoint={endpoint}
          submitLabel="Save and check"
          onSaved={() => verify()}
        />
      ) : null}
      {admin && endpoint ? (
        // The checklist only shows the last check of the model; a new one runs on this button alone.
        <CheckAgainButton pending={pending} onClick={() => void verify()} label={step.checked_at == null ? 'Check' : 'Check again'} />
      ) : null}
    </Stack>
  );
}

/** The optional decision model: a pitch, Set up and Skip for now, and the check once one exists. */
export function DecisionModelStep({ step, admin, onDone }: StepProps) {
  const endpoints = useLLMEndpoints();
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const [dialog, setDialog] = useState(false);
  // A choice of this admin in this browser, not a setting of the addon.
  const [skipped, setSkipped] = usePreference('setup.skipped.decision_model', false);
  const list = endpoints.data ?? [];
  const current = list.find((e) => e.decision_model);
  const skip = () => {
    setSkipped(true);
    onDone();
  };
  return (
    <Stack>
      {current ? (
        <>
          <p className="oas:text-sm">
            <ZapIcon className="oas:mr-1 oas:inline oas:size-4 oas:text-muted-foreground" aria-hidden />
            <InlineCode>{current.decision_model}</InlineCode> on {current.name}
            {decisionHealth(current) === 'unchecked' ? ' has not been checked yet.' : ''}
          </p>
          {step.status === 'todo' ? <p className="oas:text-sm oas:text-muted-foreground">{step.message}</p> : <StepStatus step={step} checking={pending} />}
          <BackendErrorAlert title="Could not run the check" error={error} />
          {admin ? (
            <Inline gap="sm">
              <CheckAgainButton pending={pending} onClick={() => void verify()} label={step.status === 'done' ? 'Check again' : 'Check'} />
              <Button type="button" variant="outline" onClick={() => setDialog(true)}>
                Edit
              </Button>
            </Inline>
          ) : null}
        </>
      ) : (
        <>
          {skipped ? <p className="oas:text-sm oas:text-muted-foreground">Skipped. You can set one up later.</p> : null}
          {admin ? (
            <Inline gap="sm">
              <Button type="button" onClick={() => setDialog(true)}>
                Set up decision model
              </Button>
              {skipped ? null : (
                <Button type="button" variant="ghost" onClick={skip}>
                  Skip for now
                </Button>
              )}
            </Inline>
          ) : null}
        </>
      )}
      {dialog ? <DecisionModelDialog endpoints={list} current={current} onClose={() => setDialog(false)} /> : null}
    </Stack>
  );
}

export function RepositoryStep({ step, admin, onDone }: StepProps) {
  const repositories = useRepositories();
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const hasRepositories = (repositories.data?.length ?? 0) > 0;
  return (
    <Stack>
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      {admin ? (
        <>
          {hasRepositories ? (
            <>
              <CheckAgainButton pending={pending} onClick={() => void verify()} />
              <details className="oas:rounded-lg oas:border oas:p-3">
                <summary className={cn('oas:w-fit oas:cursor-pointer oas:rounded-sm oas:text-sm oas:font-medium', focusRingClassName)}>Add another repository</summary>
                <div className="oas:mt-4">
                  <AddRepositoryForm idPrefix="repo-step-more" submitLabel="Add and check" onAdded={() => verify()} />
                </div>
              </details>
            </>
          ) : (
            <AddRepositoryForm idPrefix="repo-step" submitLabel="Add and check" onAdded={() => verify()} />
          )}
        </>
      ) : null}
    </Stack>
  );
}

export function TestRunStep({ step, admin, onDone }: StepProps) {
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const [runId, setRunId] = useState<string>();
  const run = useRun(runId);
  const detail = run.data;
  const verifiedFor = useRef<string | undefined>(undefined);
  const path = useAddonPath();

  // The step turns done on the backend once a dry run finished, so ask it once when this one has.
  const verifyOnce = useEffectEvent(() => void verify());
  useEffect(() => {
    if (!detail || isLiveRun(detail.state) || verifiedFor.current === detail.id) return;
    verifiedFor.current = detail.id;
    verifyOnce();
  }, [detail]);

  return (
    <Stack>
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      {admin ? (
        runId ? (
          <Stack aria-live="polite">
            {run.isError ? (
              <QueryErrorAlert title="Could not load the test run" error={run.error} onRetry={() => void run.refetch()} retrying={run.isFetching} />
            ) : null}
            {!detail ? (
              <p className="oas:text-sm oas:text-muted-foreground">Starting the test run...</p>
            ) : (
              <>
                <Inline className="oas:text-sm">
                  <RunStateBadge state={detail.state} />
                  <span className="oas:text-muted-foreground">
                    {isLiveRun(detail.state)
                      ? `The test run takes a minute or two. It started ${formatRelative(detail.created_at)}.`
                      : detail.reason || RUN_STATE_LABELS[detail.state]}
                  </span>
                  <Link to={path('runs', detail.id)} className="oas:underline oas:underline-offset-2">
                    Open the run
                  </Link>
                </Inline>
                {detail.steps.some((s) => s.preview) ? <RunSteps steps={detail.steps} repositoryId={detail.repository_id} dryRun /> : null}
                {detail.state === 'done' && !detail.steps.some((s) => s.preview) ? (
                  <Alert variant="info">
                    <AlertTitle>Nothing was posted</AlertTitle>
                    <AlertDescription>The run finished and had nothing to write for this issue or pull request.</AlertDescription>
                  </Alert>
                ) : null}
                {detail.state === 'failed' || detail.state === 'cancelled' ? (
                  <Alert variant="destructive">
                    <CircleXIcon aria-hidden />
                    <AlertTitle>The test run did not finish</AlertTitle>
                    <AlertDescription>{detail.reason || 'It was stopped before it could produce a result.'}</AlertDescription>
                  </Alert>
                ) : null}
                {!isLiveRun(detail.state) ? (
                  <Button type="button" variant="outline" onClick={() => setRunId(undefined)}>
                    Run another test
                  </Button>
                ) : null}
              </>
            )}
          </Stack>
        ) : (
          <RunWorkflowForm idPrefix="test-run" forceDryRun submitLabel="Run test" onStarted={(started) => setRunId(started.id)} />
        )
      ) : null}
    </Stack>
  );
}
