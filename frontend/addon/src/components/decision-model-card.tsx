import {
  Alert,
  AlertDescription,
  Button,
  ConfirmDialog,
  DropdownMenuItem,
  EmptyState,
  Fact,
  FactList,
  Inline,
  InlineCode,
  MetaList,
  Popover,
  PopoverContent,
  PopoverTrigger,
  RelativeTime,
  RowMenu,
  SectionCard,
  Stack,
  StatusBadge,
  type StatusTone,
} from '@oakestra/ui';
import { CircleHelpIcon, Trash2Icon, TriangleAlertIcon, ZapIcon } from 'lucide-react';
import { useState } from 'react';

import { errorText, type LLMEndpoint, useDeleteLLMEndpoint, useSetDecisionModel, useVerifyDecision } from '../api';
import { BackendErrorAlert } from './backend-error';
import { PendingStatus, CheckList } from './checks';
import { DecisionModelDialog } from './decision-model-dialog';
import { DecisionResult } from './decision-result';

export const DECIDES = ['Workflow conditions', 'Issue type', 'Labels', 'Duplicates', 'Missing info', 'Bug severity'] as const;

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
          A small model that does not write text. It answers short questions with a probability, such as whether a workflow's condition
          holds or which labels fit an issue, and does it in seconds.
        </p>
        <p>Serve one with the OpenAI API addon: add a model with Serves set to Decisions.</p>
        <p className="oas:text-muted-foreground">
          It works with servers that offer <InlineCode>/v1/systemone</InlineCode> or <InlineCode>/v1/decisions</InlineCode>.
        </p>
      </PopoverContent>
    </Popover>
  );
}

/** The optional second model of the Models page: empty, ready, or failing, with Check, Edit and Delete. */
export function DecisionModelCard({ endpoints, admin }: { endpoints: LLMEndpoint[]; admin: boolean }) {
  const current = endpoints.find((e) => e.decision_model);
  const [dialog, setDialog] = useState<'set' | 'remove'>();
  const verify = useVerifyDecision();
  const clear = useSetDecisionModel();
  const remove = useDeleteLLMEndpoint();
  const close = () => setDialog(undefined);
  const description = 'Answers the yes/no questions of workflow conditions and decides labels, issue type, duplicates and bug severity, in seconds.';

  if (!current) {
    return (
      <SectionCard title="Decision model (optional)" description={description}>
        <EmptyState
          framed
          size="sm"
          icon={<ZapIcon />}
          title="No decision model"
          description="Without one, your language model makes every decision."
          actions={
            <Inline justify="center">
              {admin ? <Button onClick={() => setDialog('set')}>Set up decision model</Button> : null}
              <WhatIsADecisionModel />
            </Inline>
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
            <Button size="sm" variant="outline" onClick={() => verify.mutate(current.id)} loading={verify.isPending}>
              Check
            </Button>
            <Button size="sm" variant="outline" onClick={() => setDialog('set')}>
              Edit
            </Button>
            <RowMenu label="More actions for the decision model">
              <DropdownMenuItem
                variant="destructive"
                onSelect={() => {
                  clear.reset();
                  remove.reset();
                  setDialog('remove');
                }}
              >
                <Trash2Icon aria-hidden /> Delete
              </DropdownMenuItem>
            </RowMenu>
          </>
        ) : undefined
      }
    >
      <Stack>
        {health === 'failing' ? (
          <Alert variant="warning">
            <TriangleAlertIcon aria-hidden />
            <AlertDescription>The decision model is not answering. Runs use your language model until it does.</AlertDescription>
          </Alert>
        ) : null}
        <FactList>
          <Fact label="Model">
            <InlineCode>{current.decision_model}</InlineCode>
          </Fact>
          <Fact label="Model server">
            {current.name} <span className="oas:text-muted-foreground">({current.base_url})</span>
          </Fact>
          <Fact label="API">{current.decision_api ? `/v1/${current.decision_api}` : 'Not known until it is checked'}</Fact>
          <Fact label="Status">
            <MetaList>
              <StatusBadge tone={status.tone}>{status.label}</StatusBadge>
              {v ? (
                <span>
                  Checked <RelativeTime value={v.checked_at} />
                </span>
              ) : null}
            </MetaList>
          </Fact>
          <Fact label="Decides">
            <MetaList className="oas:text-foreground">
              {DECIDES.map((thing) => (
                <span key={thing}>{thing}</span>
              ))}
            </MetaList>
          </Fact>
        </FactList>
        {verify.isPending ? <PendingStatus>Checking. The model answers a test decision.</PendingStatus> : null}
        <BackendErrorAlert title="Could not run the check" error={verify.error} />
        {verify.data ? <DecisionResult result={verify.data} /> : health === 'failing' && v ? <CheckList checks={v.checks} /> : null}
      </Stack>
      {dialog === 'set' ? <DecisionModelDialog endpoints={endpoints} current={current} onClose={close} /> : null}
      <ConfirmDialog
        open={dialog === 'remove'}
        onOpenChange={(open) => !open && close()}
        title="Delete the decision model?"
        description={`${
          decisionsOnly ? `${current.name} only serves decisions, so it is deleted as well.` : `${current.name} stays as a language model.`
        } Runs use your language model for every decision again.`}
        error={clear.error || remove.error ? errorText(clear.error ?? remove.error) : undefined}
        confirmLabel="Delete decision model"
        pendingLabel="Deleting..."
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
