import {
  Alert,
  AlertDescription,
  Button,
  ConfirmDialog,
  EmptyState,
  Fact,
  FactList,
  Popover,
  PopoverContent,
  PopoverTrigger,
  SectionCard,
  StatusBadge,
  type StatusTone,
} from '@oakestra/ui';
import { CircleHelpIcon, TriangleAlertIcon, ZapIcon } from 'lucide-react';
import { useState } from 'react';

import { type LLMEndpoint, useDeleteLLMEndpoint, useSetDecisionModel, useVerifyDecision } from '../api';
import { formatRelative } from '../lib';
import { BackendErrorAlert } from './backend-error';
import { PendingStatus, CheckList } from './checks';
import { DecisionModelDialog } from './decision-model-dialog';
import { DecisionResult } from './decision-result';

export const DECIDES = 'Issue type · Labels · Duplicates · Missing info · Bug severity';

export type DecisionHealth = 'ready' | 'failing' | 'unchecked';

/** What the last check says; a check of an older model, address or key says nothing about this one. */
export function decisionHealth(endpoint: LLMEndpoint): DecisionHealth {
  const v = endpoint.decision_verification;
  if (!v || !v.current) return 'unchecked';
  return v.checks.every((c) => c.ok) ? 'ready' : 'failing';
}

const HEALTH: Record<DecisionHealth, { tone: StatusTone; label: string }> = {
  ready: { tone: 'success', label: 'Ready' },
  failing: { tone: 'warning', label: 'Not answering' },
  unchecked: { tone: 'neutral', label: 'Not checked' },
};

export function WhatIsADecisionModel() {
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button type="button" variant="ghost" size="sm">
          <CircleHelpIcon aria-hidden /> What is a decision model?
        </Button>
      </PopoverTrigger>
      <PopoverContent className="oas:w-80 oas:space-y-2 oas:text-sm">
        <p>
          A small model that does not write text. It answers short questions with a probability, such as which labels fit an issue, and does
          it in seconds.
        </p>
        <p>Serve one with the OpenAI API addon: add a model with Serves set to Decisions.</p>
        <p className="oas:text-muted-foreground">
          It works with servers that offer <code>/v1/systemone</code> or <code>/v1/decisions</code>.
        </p>
      </PopoverContent>
    </Popover>
  );
}

/** The optional second model of the Models page: empty, ready, or failing, with Check, Change and Remove. */
export function DecisionModelCard({ endpoints, admin }: { endpoints: LLMEndpoint[]; admin: boolean }) {
  const current = endpoints.find((e) => e.decision_model);
  const [dialog, setDialog] = useState<'set' | 'remove'>();
  const verify = useVerifyDecision();
  const clear = useSetDecisionModel();
  const remove = useDeleteLLMEndpoint();
  const close = () => setDialog(undefined);
  const description = 'Decides labels, issue type, duplicates and bug severity in seconds.';

  if (!current) {
    return (
      <SectionCard title="Decision model (optional)" description={description}>
        <EmptyState
          className="oas:rounded-lg oas:border oas:border-dashed oas:py-8"
          icon={<ZapIcon />}
          title="No decision model"
          description="Without one, your language model makes every decision."
          actions={
            <div className="oas:flex oas:flex-wrap oas:justify-center oas:gap-2">
              {admin ? <Button onClick={() => setDialog('set')}>Set up decision model</Button> : null}
              <WhatIsADecisionModel />
            </div>
          }
        />
        {dialog === 'set' ? <DecisionModelDialog endpoints={endpoints} onClose={close} /> : null}
      </SectionCard>
    );
  }

  const health = decisionHealth(current);
  const v = current.decision_verification;
  const status = HEALTH[health];
  // A decisions-only server has nothing else to offer, so removing its model removes it.
  const decisionsOnly = !current.serves_chat;
  const removing = clear.isPending || remove.isPending;
  return (
    <SectionCard
      title="Decision model (optional)"
      description={description}
      actions={
        admin ? (
          <>
            <Button size="sm" variant="outline" onClick={() => verify.mutate(current.id)} disabled={verify.isPending}>
              Check
            </Button>
            <Button size="sm" variant="outline" onClick={() => setDialog('set')}>
              Change
            </Button>
            <Button size="sm" variant="ghost" onClick={() => { clear.reset(); remove.reset(); setDialog('remove'); }}>
              Remove
            </Button>
          </>
        ) : undefined
      }
    >
      <div className="oas:space-y-4">
        {health === 'failing' ? (
          <Alert variant="warning">
            <TriangleAlertIcon aria-hidden />
            <AlertDescription>The decision model is not answering. Jobs use your language model until it does.</AlertDescription>
          </Alert>
        ) : null}
        <FactList>
          <Fact label="Model">
            <span className="oas:font-medium">{current.decision_model}</span>
          </Fact>
          <Fact label="Server">
            {current.name} <span className="oas:text-muted-foreground">({current.base_url})</span>
          </Fact>
          <Fact label="API">{current.decision_api ? `/v1/${current.decision_api}` : 'Not known until it is checked'}</Fact>
          <Fact label="Status">
            <span className="oas:flex oas:flex-wrap oas:items-center oas:gap-2">
              <StatusBadge tone={status.tone}>{status.label}</StatusBadge>
              {v ? <span className="oas:text-muted-foreground">checked {formatRelative(v.checked_at)}</span> : null}
            </span>
          </Fact>
          <Fact label="Decides">{DECIDES}</Fact>
        </FactList>
        {verify.isPending ? <PendingStatus>Checking. The model answers a test decision.</PendingStatus> : null}
        <BackendErrorAlert title="The check could not be run" error={verify.error} />
        {verify.data ? <DecisionResult result={verify.data} /> : health === 'failing' && v ? <CheckList checks={v.checks} /> : null}
      </div>
      {dialog === 'set' ? <DecisionModelDialog endpoints={endpoints} current={current} onClose={close} /> : null}
      <ConfirmDialog
        open={dialog === 'remove'}
        onOpenChange={(open) => !open && close()}
        title="Remove the decision model?"
        description={
          <>
            <span className="oas:block">
              {decisionsOnly
                ? `${current.name} only serves decisions, so it is deleted as well.`
                : `${current.name} stays as a language model.`}{' '}
              Jobs use your language model for every decision again.
            </span>
            <BackendErrorAlert className="oas:mt-3" title="It could not be removed" error={clear.error ?? remove.error} />
          </>
        }
        confirmLabel="Remove decision model"
        destructive
        pending={removing}
        onConfirm={() =>
          decisionsOnly
            ? remove.mutate(current, { onSuccess: close })
            : clear.mutate({ id: current.id, model: '' }, { onSuccess: close })
        }
      />
    </SectionCard>
  );
}
