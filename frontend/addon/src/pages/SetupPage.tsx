import { useAddonPath } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Badge,
  Button,
  cn,
  focusRingClassName,
  Page,
  Progress,
  QueryState,
  rowHoverClassName,
  Skeleton,
  Stack,
  StatusBadge,
  type StatusTone,
} from '@oakestra/ui';
import { CheckIcon, ChevronDownIcon, CircleCheckIcon, InfoIcon, LockIcon } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';

import { type SetupStep, useIsAdmin, usePlatforms, useSetup } from '../api';
import { platformFor, returnHandlers } from '../platforms';
import { ForgeAccessStep, ForgeConnectionStep } from './setup/forge-steps';
import { EnvironmentStep, type StepProps, StepStatus } from './setup/parts';
import { DecisionModelStep, LLMStep, TestRunStep, WorkflowStep } from './setup/work-steps';

const soleKind = (platforms: readonly { kind: string }[] | undefined) => (platforms?.length === 1 ? platforms[0]?.kind : undefined);

const BODIES: Record<string, React.ComponentType<StepProps>> = {
  oakestra: EnvironmentStep,
  public_url: EnvironmentStep,
  forge_connection: ForgeConnectionStep,
  forge_access: ForgeAccessStep,
  llm_endpoint: LLMStep,
  decision_model: DecisionModelStep,
  workflow: WorkflowStep,
  test_run: TestRunStep,
};

function StepBody(props: StepProps) {
  const platforms = usePlatforms();
  // The platform's own component can only be chosen once the descriptors are here.
  if (props.step.id === 'forge_connection' && platforms.isPending) return <Skeleton className="oas:h-24 oas:w-full" />;
  const custom =
    props.step.id === 'forge_connection' ? platformFor(props.step.platform ?? soleKind(platforms.data), platforms.data)?.module?.ConnectionStep : undefined;
  const Body = custom ?? BODIES[props.step.id];
  // A step the UI does not know still shows what the backend says about it.
  return Body ? <Body {...props} /> : <StepStatus step={props.step} />;
}

const STATUS: Record<SetupStep['status'], { label: string; tone: StatusTone }> = {
  done: { label: 'Done', tone: 'success' },
  todo: { label: 'To do', tone: 'neutral' },
  failing: { label: 'Needs attention', tone: 'destructive' },
  blocked: { label: 'Locked', tone: 'neutral' },
};

const MARKER =
  'oas:flex oas:size-7 oas:shrink-0 oas:items-center oas:justify-center oas:rounded-full oas:border oas:text-xs oas:font-semibold';

function StepMarker({ step, index }: { step: SetupStep; index: number }) {
  if (step.status === 'done') {
    return (
      <span className={cn(MARKER, 'oas:border-success oas:bg-success oas:text-success-foreground')} aria-hidden>
        <CheckIcon className="oas:size-4" />
      </span>
    );
  }
  if (step.status === 'blocked') {
    return (
      <span className={cn(MARKER, 'oas:bg-muted oas:text-muted-foreground')} aria-hidden>
        <LockIcon className="oas:size-3.5" />
      </span>
    );
  }
  if (step.optional && step.status === 'todo') {
    return (
      <span className={cn(MARKER, 'oas:border-dashed oas:text-muted-foreground')} aria-hidden>
        {index + 1}
      </span>
    );
  }
  const tone = step.status === 'failing' ? 'oas:border-destructive oas:text-destructive' : 'oas:border-primary oas:text-primary';
  return (
    <span className={cn(MARKER, tone)} aria-hidden>
      {index + 1}
    </span>
  );
}

function StepCard({
  step,
  index,
  open,
  admin,
  onToggle,
  onDone,
}: {
  step: SetupStep;
  index: number;
  open: boolean;
  admin: boolean;
  onToggle: () => void;
  onDone: () => void;
}) {
  const locked = step.status === 'blocked';
  const panelId = `setup-step-${step.id}`;
  const summary = locked || !open ? step.message : '';
  const heading = (
    <>
      <StepMarker step={step} index={index} />
      <span className="oas:flex oas:min-w-0 oas:flex-1 oas:flex-col oas:items-start oas:gap-0.5 oas:text-left">
        <span className="oas:font-medium">
          <span className="oas:sr-only">Step {index + 1}: </span>
          {step.title}
        </span>
        {summary ? <span className="oas:text-sm oas:text-muted-foreground">{summary}</span> : null}
      </span>
      {step.optional && step.status !== 'done' ? <Badge variant="outline">Optional</Badge> : null}
      {step.optional && step.status === 'todo' ? null : (
        <StatusBadge tone={STATUS[step.status].tone}>{STATUS[step.status].label}</StatusBadge>
      )}
    </>
  );
  return (
    <li
      className={cn('oas:rounded-lg oas:border oas:bg-card oas:shadow-xs', locked && 'oas:bg-muted/40 oas:text-muted-foreground')}
      data-step={step.id}
      data-status={step.status}
    >
      {/* Steps sit right below the page title, so they are its second level. */}
      <h2>
        {locked ? (
          <div className="oas:flex oas:items-center oas:gap-3 oas:p-4" aria-disabled="true">
            {heading}
          </div>
        ) : (
          <button
            type="button"
            className={cn('oas:flex oas:w-full oas:items-center oas:gap-3 oas:rounded-lg oas:p-4', rowHoverClassName, focusRingClassName)}
            aria-expanded={open}
            aria-controls={panelId}
            onClick={onToggle}
          >
            {heading}
            <ChevronDownIcon
              className={cn('oas:size-4 oas:shrink-0 oas:text-muted-foreground oas:transition-transform oas:duration-200', open && 'oas:rotate-180')}
              aria-hidden
            />
          </button>
        )}
      </h2>
      {open && !locked ? (
        <div id={panelId} className="oas:space-y-4 oas:border-t oas:px-4 oas:py-4 oas:sm:pl-14">
          <p className="oas:max-w-readable oas:text-sm">{step.description}</p>
          <StepBody step={step} admin={admin} onDone={onDone} />
        </div>
      ) : null}
    </li>
  );
}

function SetupSteps({
  steps,
  complete,
  admin,
  pinned,
  setPinned,
}: {
  steps: SetupStep[];
  complete: boolean;
  admin: boolean;
  pinned: string | null;
  setPinned: (id: string | null) => void;
}) {
  const path = useAddonPath();
  // An optional step never counts and is never opened for the person; they open it when they want it.
  const required = steps.filter((s) => !s.optional);
  const doneCount = required.filter((s) => s.status === 'done').length;
  const openId = pinned ?? required.find((s) => s.status !== 'done')?.id ?? null;

  return (
    <Stack>
      {!admin ? (
        <Alert variant="info">
          <InfoIcon aria-hidden />
          <AlertTitle>Only an administrator can change this</AlertTitle>
          <AlertDescription>You can follow the progress here, but an administrator has to complete the steps.</AlertDescription>
        </Alert>
      ) : null}
      {complete ? (
        <Alert variant="success">
          <CircleCheckIcon aria-hidden />
          <AlertTitle>Setup is complete</AlertTitle>
          <AlertDescription>
            <p>Every step passed. Workflows can run now.</p>
            <Button asChild size="sm" variant="outline" className="oas:mt-2">
              <Link to={path('workflows')}>Go to the workflows</Link>
            </Button>
          </AlertDescription>
        </Alert>
      ) : null}
      <div className="oas:space-y-1.5">
        <p className="oas:text-sm oas:font-medium" aria-live="polite">
          {doneCount}/{required.length} steps done
        </p>
        <Progress value={(doneCount / Math.max(1, required.length)) * 100} aria-label="Setup progress" />
      </div>
      <ol className="oas:space-y-3">
        {steps.map((step, index) => (
          <StepCard
            key={step.id}
            step={step}
            index={index}
            open={openId === step.id}
            admin={admin}
            onToggle={() => setPinned(openId === step.id ? '' : step.id)}
            onDone={() => setPinned(null)}
          />
        ))}
      </ol>
    </Stack>
  );
}

export function SetupPage() {
  const setup = useSetup();
  const admin = useIsAdmin();
  // The step the person opened by hand ('' for none); until then the first step that is not done
  // is open.
  const [pinned, setPinned] = useState<string | null>(null);

  return (
    <Page title="Setup" description="Follow the steps from top to bottom. Each one checks itself, so you see right away whether it worked. The code host steps are optional: only the Repository trigger needs them.">
      {returnHandlers.map(({ kind, Return }) => (
        <Return key={kind} admin={admin} />
      ))}
      <QueryState query={setup} skeleton="list" errorTitle="Could not load the setup checklist">
        {({ steps, complete }) => (
          <SetupSteps steps={steps} complete={complete} admin={admin} pinned={pinned} setPinned={setPinned} />
        )}
      </QueryState>
    </Page>
  );
}
