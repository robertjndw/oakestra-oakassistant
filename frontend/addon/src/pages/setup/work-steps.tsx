import { useAddonPath, usePreference } from '@oakestra/dashboard-sdk';
import { Alert, AlertDescription, AlertTitle, Button, Inline, InlineCode, QueryErrorAlert, Stack } from '@oakestra/ui';
import { CircleXIcon, ZapIcon } from 'lucide-react';
import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { Link } from 'react-router';

import { isLiveRun, useLLMEndpoints, useRun, useWorkflows } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { decisionHealth } from '../../components/decision-model-card';
import { DecisionModelDialog } from '../../components/decision-model-dialog';
import { LLMEndpointForm } from '../../components/llm-endpoint-form';
import { RunSteps, useRunNamesOf } from '../../components/run-steps';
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

/** The first workflow: made from a template, switched on, and opened from the Workflows page. */
export function WorkflowStep({ step, admin, onDone }: StepProps) {
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const path = useAddonPath();
  return (
    <Stack>
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="Could not run the check" error={error} />
      <p className="oas:text-sm oas:text-muted-foreground">
        A workflow is a trigger and the steps that follow it. Start from a template, choose what starts it, and switch the workflow on. A template for
        code review needs an account under Integrations first.
      </p>
      <Inline gap="sm">
        {admin ? (
          <Button asChild>
            <Link to={path('workflows', 'new')}>Create a workflow</Link>
          </Button>
        ) : null}
        <Button asChild variant="outline">
          <Link to={path('workflows')}>Open the workflows</Link>
        </Button>
        {admin ? <CheckAgainButton pending={pending} onClick={() => void verify()} /> : null}
      </Inline>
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
  const names = useRunNamesOf(detail);
  const workflows = useWorkflows();
  // The form here starts runs on an issue or pull request. A workflow started by a webhook, a
  // schedule or a form gets its dry run from its own page, which knows its inputs; any finished dry
  // run completes this step.
  const onItems = workflows.data?.some((w) => w.enabled && w.repository_ids.length > 0) ?? true;
  const itemLess = workflows.data?.filter((w) => (w.triggers?.length ?? 0) > 0) ?? [];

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
                {detail.steps.some((s) => s.preview) ? <RunSteps steps={detail.steps} repositoryId={detail.repository_id} dryRun runId={detail.id} names={names} /> : null}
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
        ) : !onItems && itemLess.length > 0 ? (
          <Stack gap="sm">
            <p className="oas:text-sm">Start a dry run from the workflow&apos;s page with Run now, and come back here once it finished.</p>
            <ul className="oas:list-disc oas:pl-5 oas:text-sm" aria-label="Workflows to try">
              {itemLess.map((w) => (
                <li key={w.id}>
                  <Link to={path('workflows', w.id)} className="oas:underline oas:underline-offset-2">
                    {w.name}
                  </Link>
                </li>
              ))}
            </ul>
            <CheckAgainButton pending={pending} onClick={() => void verify()} />
          </Stack>
        ) : (
          <RunWorkflowForm idPrefix="test-run" forceDryRun submitLabel="Run test" onStarted={(started) => setRunId(started.id)} />
        )
      ) : null}
    </Stack>
  );
}
