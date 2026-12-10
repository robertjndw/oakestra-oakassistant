import { Alert, AlertDescription, AlertTitle, Button } from '@oakestra/ui';
import { CircleXIcon, ZapIcon } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { isActiveJob, useFeatures, useJob, useLLMEndpoints, useRepositories } from '../../api';
import { BackendErrorAlert } from '../../components/backend-error';
import { JobPreview } from '../../components/job-preview';
import { decisionHealth } from '../../components/decision-model-card';
import { DecisionModelDialog } from '../../components/decision-model-dialog';
import { LLMEndpointForm } from '../../components/llm-endpoint-form';
import { AddRepositoryForm } from '../../components/repository-form';
import { RunJobForm } from '../../components/run-job-form';
import { decisionsOf, formatRelative, JOB_STATE_LABELS, JobStateBadge } from '../../lib';
import { CheckAgainButton, type StepProps, StepStatus, useStepVerifier } from './parts';

export function LLMStep({ step, admin, onDone }: StepProps) {
  const endpoints = useLLMEndpoints();
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const features = useFeatures();
  const endpoint = endpoints.data?.find((e) => e.is_default) ?? endpoints.data?.[0];
  return (
    <div className="oas:space-y-4">
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="The check could not be run" error={error} />
      {admin && endpoints.isSuccess && features.isSuccess ? (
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
    </div>
  );
}

const SKIP_KEY = 'oas.setup.skipped.decision_model';

function readSkipped(): boolean {
  try {
    return localStorage.getItem(SKIP_KEY) === '1';
  } catch {
    return false;
  }
}

/** The optional decision model: a pitch, Set up and Skip for now, and the check once one exists. */
export function DecisionModelStep({ step, admin, onDone }: StepProps) {
  const endpoints = useLLMEndpoints();
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const [dialog, setDialog] = useState(false);
  const [skipped, setSkipped] = useState(readSkipped);
  const list = endpoints.data ?? [];
  const current = list.find((e) => e.decision_model);
  const skip = () => {
    try {
      localStorage.setItem(SKIP_KEY, '1');
    } catch {
      // Without storage the choice only lasts until the page reloads.
    }
    setSkipped(true);
    onDone();
  };
  return (
    <div className="oas:space-y-4">
      {current ? (
        <>
          <p className="oas:text-sm">
            <ZapIcon className="oas:mr-1 oas:inline oas:size-4" aria-hidden />
            <code>{current.decision_model}</code> on {current.name}
            {decisionHealth(current) === 'unchecked' ? ' has not been checked yet.' : ''}
          </p>
          {step.status === 'todo' ? <p className="oas:text-sm oas:text-muted-foreground">{step.message}</p> : <StepStatus step={step} checking={pending} />}
          <BackendErrorAlert title="The check could not be run" error={error} />
          {admin ? (
            <div className="oas:flex oas:flex-wrap oas:gap-2">
              <CheckAgainButton pending={pending} onClick={() => void verify()} label={step.status === 'done' ? 'Check again' : 'Check'} />
              <Button type="button" variant="outline" onClick={() => setDialog(true)}>
                Change
              </Button>
            </div>
          ) : null}
        </>
      ) : (
        <>
          {skipped ? <p className="oas:text-sm oas:text-muted-foreground">Skipped. You can set one up later.</p> : null}
          {admin ? (
            <div className="oas:flex oas:flex-wrap oas:gap-2">
              <Button type="button" onClick={() => setDialog(true)}>
                Set up
              </Button>
              {skipped ? null : (
                <Button type="button" variant="ghost" onClick={skip}>
                  Skip for now
                </Button>
              )}
            </div>
          ) : null}
        </>
      )}
      {dialog ? <DecisionModelDialog endpoints={list} current={current} onClose={() => setDialog(false)} /> : null}
    </div>
  );
}

export function RepositoryStep({ step, admin, onDone }: StepProps) {
  const repositories = useRepositories();
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const hasRepositories = (repositories.data?.length ?? 0) > 0;
  return (
    <div className="oas:space-y-4">
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="The check could not be run" error={error} />
      {admin ? (
        <>
          {hasRepositories ? (
            <>
              <CheckAgainButton pending={pending} onClick={() => void verify()} />
              <details className="oas:rounded-lg oas:border oas:p-3">
                <summary className="oas:cursor-pointer oas:text-sm oas:font-medium">Add another repository</summary>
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
    </div>
  );
}

export function TestRunStep({ step, admin, onDone }: StepProps) {
  const { verify, pending, error } = useStepVerifier(step, onDone);
  const [jobId, setJobId] = useState<string>();
  const job = useJob(jobId);
  const detail = job.data;
  const verifiedFor = useRef<string | undefined>(undefined);

  // The step turns done on the backend once a dry run finished, so ask it once when this one has.
  useEffect(() => {
    if (!detail || isActiveJob(detail.state) || verifiedFor.current === detail.id) return;
    verifiedFor.current = detail.id;
    void verify();
    // verify is recreated on every render and only reads the step id.
  }, [detail]);

  return (
    <div className="oas:space-y-4">
      <StepStatus step={step} checking={pending} />
      <BackendErrorAlert title="The check could not be run" error={error} />
      {admin ? (
        jobId ? (
          <div className="oas:space-y-4" aria-live="polite">
            {job.isError ? <BackendErrorAlert title="Could not read the test run" error={job.error} /> : null}
            {!detail ? (
              <p className="oas:text-sm oas:text-muted-foreground">Starting the test run...</p>
            ) : (
              <>
                <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-3 oas:text-sm">
                  <JobStateBadge state={detail.state} />
                  <span className="oas:text-muted-foreground">
                    {isActiveJob(detail.state)
                      ? `The test run takes a minute or two. It started ${formatRelative(detail.created_at)}.`
                      : (detail.events.at(-1)?.message ?? JOB_STATE_LABELS[detail.state])}
                  </span>
                </div>
                {detail.state === 'done' && detail.preview ? (
                  <JobPreview preview={detail.preview} dryRun decisions={decisionsOf(detail.result)} />
                ) : null}
                {detail.state === 'done' && !detail.preview ? (
                  <Alert variant="info">
                    <AlertTitle>Nothing was posted</AlertTitle>
                    <AlertDescription>The run finished and had nothing to write for this issue or pull request.</AlertDescription>
                  </Alert>
                ) : null}
                {detail.state === 'failed' || detail.state === 'cancelled' ? (
                  <Alert variant="destructive">
                    <CircleXIcon aria-hidden />
                    <AlertTitle>The test run did not finish</AlertTitle>
                    <AlertDescription>{detail.error || 'It was stopped before it could produce a result.'}</AlertDescription>
                  </Alert>
                ) : null}
                {!isActiveJob(detail.state) ? (
                  <Button type="button" variant="outline" onClick={() => setJobId(undefined)}>
                    Run another test
                  </Button>
                ) : null}
              </>
            )}
          </div>
        ) : (
          <RunJobForm
            idPrefix="test-run"
            forceDryRun
            submitLabel="Run test"
            onStarted={(started) => setJobId(started.id)}
          />
        )
      ) : null}
    </div>
  );
}
