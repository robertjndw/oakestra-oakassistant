import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Alert, AlertDescription, AlertTitle, Button, EmptyState, FieldDescription, FieldError, FieldLabel, OptionSelect, Page, SectionCard, Skeleton, Tabs, TabsList, TabsTrigger } from '@oakestra/ui';
import { CircleAlertIcon, SaveIcon, SparklesIcon } from 'lucide-react';
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';

import { type Catalog, type Problem, useConnections, useCreateWorkflow, useIntegrations, useIsAdmin, useRepositories, useValidateWorkflow, useWorkflowCatalog, useWorkflows, useWorkflowTemplates, type Validation, type WorkflowDefinition } from '../api';
import { AssistantView } from '../assistant/assistant-view';
import { useAssistant } from '../assistant/use-assistant';
import { BackendErrorAlert } from '../components/backend-error';
import { BLANK_TEMPLATE } from '../components/new-workflow-dialog';
import { ProblemList, problemsOf } from '../components/problem-list';
import { useDraft } from '../designer/draft';
import { triggersWithoutRepository } from '../designer/model';
import { useUnsavedWarning } from '../workflows/baseline';
import { applyNeeds, choicesFor, type Need, needKey, needsOf, needValue } from '../workflows/needs';
import { readSettings } from '../workflows/settings';
import { draftOf, listensToRepositories } from '../workflows/templates';

// React Flow is most of the weight of the designer, so it loads only where a workflow is drawn.
const Designer = lazy(() => import('../designer/designer'));

/** How long the draft waits after an edit before it asks the server what it thinks. */
const CHECK_DELAY_MS = 700;

/**
 * What the template cannot know (a chat integration, a repository to open issues in): asked for here,
 * with nothing chosen on the person's behalf. The template's own value is a placeholder and never counts
 * as a choice; anything else in the draft does, also when it was typed in the designer.
 */
function NeedsCard({ base, definition, needs, missing, onChoose }: { base: WorkflowDefinition; definition: WorkflowDefinition; needs: readonly Need[]; missing: ReadonlySet<string>; onChoose: (need: Need, value: string) => void }) {
  const path = useAddonPath();
  const integrations = useIntegrations();
  const repositories = useRepositories();
  const connections = useConnections();
  const labels = useMemo(() => new Map(readSettings(base).map((s) => [s.name, s.label])), [base]);
  return (
    <SectionCard title="To fill in" description="The template leaves these to you.">
      <div className="oas:flex oas:flex-col oas:gap-4">
        {needs.map((n) => {
          const key = needKey(n);
          const options = choicesFor(n, integrations.data ?? [], repositories.data ?? [], connections.data ?? []);
          const noun = n.input === 'integration' ? 'integration' : 'repository';
          const article = n.input === 'integration' ? 'an' : 'a';
          const label = n.setting ? (labels.get(n.setting) ?? n.setting) : `The ${noun} for ${n.stepId}`;
          const current = needValue(definition, n);
          const value = typeof current === 'string' && current !== needValue(base, n) && options.some((o) => o.value === current) ? current : '';
          return (
            <div key={key} className="oas:space-y-1.5" data-invalid={missing.has(key) || undefined}>
              <FieldLabel htmlFor={`need-${key}`}>{label}</FieldLabel>
              <OptionSelect id={`need-${key}`} aria-label={label} value={value} options={options} placeholder={`Choose ${article} ${noun}`} disabled={options.length === 0} onValueChange={(v) => onChoose(n, v)} />
              {options.length === 0 ? (
                <FieldDescription>
                  {n.input === 'integration' ? 'There is no fitting integration yet. ' : 'No repository is added yet. '}
                  <Link to={path('integrations')} className="oas:underline oas:underline-offset-2">
                    {n.input === 'integration' ? 'Add one under Integrations' : 'Set up an account under Integrations'}
                  </Link>
                  .
                </FieldDescription>
              ) : null}
              {missing.has(key) ? <FieldError>{`Choose ${article} ${noun}.`}</FieldError> : null}
            </div>
          );
        })}
      </div>
    </SectionCard>
  );
}

/** The designer on a workflow that does not exist yet. The first save creates it and the page moves to it. */
function Draft({ base, catalog, admin, startInAssistant }: { base: WorkflowDefinition; catalog: Catalog; admin: boolean; startInAssistant: boolean }) {
  const path = useAddonPath();
  const navigate = useNavigate();
  const draft = useDraft(base, undefined);
  const assistant = useAssistant();
  const [view, setView] = useState<'designer' | 'assistant'>(admin && startInAssistant ? 'assistant' : 'designer');
  const check = useValidateWorkflow();
  const create = useCreateWorkflow();
  const connections = useConnections();
  const [checked, setChecked] = useState<Validation>();
  const [missing, setMissing] = useState<ReadonlySet<string>>(new Set());
  const needs = useMemo(() => needsOf(base), [base]);
  const definition = draft.definition;
  useUnsavedWarning(draft.dirty && !create.isSuccess);

  // A template's draft is checked at once too, so what it still needs shows before the first edit.
  const latest = useRef(0);
  useEffect(() => {
    const mine = ++latest.current;
    if (!admin) return;
    const timer = setTimeout(() => {
      check.mutateAsync({ definition }).then(
        (result) => mine === latest.current && setChecked(result),
        () => undefined,
      );
    }, CHECK_DELAY_MS);
    return () => clearTimeout(timer);
    // `check` is a new object every render; only the edits start a check.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [admin, definition]);

  const withoutRepository = triggersWithoutRepository(definition);
  const noAccount = listensToRepositories(definition) && connections.data !== undefined && connections.data.length === 0;
  // An empty draft needs no telling that it lacks a trigger and a step, unless someone tried to save it.
  const empty = (definition.triggers ?? []).length === 0 && (definition.steps ?? []).length === 0;
  const problems: Problem[] = create.error ? problemsOf(create.error) : empty ? [] : (checked?.problems ?? []);
  const warnings = create.error ? [] : (checked?.warnings ?? []);
  const off = withoutRepository.length > 0;

  const unchosen = needs.filter((n) => {
    const v = needValue(definition, n);
    return typeof v !== 'string' || v === '' || v === needValue(base, n);
  });
  const save = () => {
    setMissing(new Set(unchosen.map(needKey)));
    if (unchosen.length > 0) return;
    create.mutate(
      // Switched off until every Repository trigger names a repository: the server refuses it switched on.
      { definition, enabled: !off },
      { onSuccess: (saved) => void navigate(`${path('workflows', saved.id)}?tab=definition`, { replace: true }) },
    );
  };

  return (
    <Page
      title={definition.name || 'New workflow'}
      description="Not saved yet. Nothing runs until you save it."
      actions={
        admin ? (
          <>
            <Button variant="outline" asChild>
              <Link to={path('workflows')}>Cancel</Link>
            </Button>
          </>
        ) : null
      }
    >
      {!admin ? (
        <Alert variant="info">
          <AlertDescription>Only an administrator can create workflows.</AlertDescription>
        </Alert>
      ) : null}
      {noAccount ? (
        <Alert variant="warning">
          <CircleAlertIcon aria-hidden />
          <AlertTitle>No account to watch repositories with</AlertTitle>
          <AlertDescription>
            A Repository trigger needs an account, such as a GitHub App.{' '}
            <Link to={path('integrations')} className="oas:underline oas:underline-offset-2">
              Set one up under Integrations
            </Link>
            , then choose the repositories here.
          </AlertDescription>
        </Alert>
      ) : null}
      {off && admin ? (
        <Alert variant="info" data-testid="saved-switched-off">
          <AlertTitle>It will be saved switched off</AlertTitle>
          <AlertDescription>Choose at least one repository in the Repository trigger to switch it on. You can also save now and choose them later.</AlertDescription>
        </Alert>
      ) : null}
      {needs.length > 0 && admin ? (
        <NeedsCard
          base={base}
          definition={definition}
          needs={needs}
          missing={missing}
          onChoose={(need, value) => {
            setMissing((m) => new Set([...m].filter((k) => k !== needKey(need))));
            draft.setDefinition(applyNeeds(structuredClone(definition), [need], { [needKey(need)]: value }));
          }}
        />
      ) : null}
      {create.error && problems.length === 0 ? <BackendErrorAlert title="Could not save the workflow" error={create.error} /> : null}
      {admin ? (
        <Tabs value={view} onValueChange={(v) => setView(v as 'designer' | 'assistant')} className="oas:items-end">
          <TabsList aria-label="Editor view">
            <TabsTrigger value="designer">Designer</TabsTrigger>
            <TabsTrigger value="assistant">
              <SparklesIcon aria-hidden /> Assistant
            </TabsTrigger>
          </TabsList>
        </Tabs>
      ) : null}
      {view === 'assistant' ? (
        <AssistantView
          assistant={assistant}
          draft={definition}
          catalog={catalog}
          onUse={(proposal) => {
            create.reset();
            draft.setDefinition(proposal);
            assistant.clearProposal();
            setView('designer');
          }}
        />
      ) : (
        <Suspense fallback={<Skeleton className="oas:h-[42rem] oas:w-full" />}>
          <Designer
            definition={definition}
            catalog={catalog}
            problems={problems}
            readOnly={!admin || create.isPending}
            actions={
              admin ? (
                <Button size="sm" onClick={save} loading={create.isPending}>
                  <SaveIcon aria-hidden /> {off ? 'Save switched off' : 'Save'}
                </Button>
              ) : null
            }
            canUndo={draft.canUndo}
            canRedo={draft.canRedo}
            onUndo={draft.undo}
            onRedo={draft.redo}
            onChange={(next, key) => {
              create.reset();
              draft.setDefinition(next, key);
            }}
          />
        </Suspense>
      )}
      <ProblemList problems={[]} warnings={warnings} />
    </Page>
  );
}

/** `workflows/new?template=<id>`: an unsaved draft from a template, or a blank one for `blank`. */
export function NewWorkflowPage() {
  const [params] = useSearchParams();
  const id = params.get('template') ?? BLANK_TEMPLATE;
  const startInAssistant = params.get('view') === 'assistant';
  const path = useAddonPath();
  const admin = useIsAdmin();
  const templates = useWorkflowTemplates();
  const workflows = useWorkflows();
  const catalog = useWorkflowCatalog();
  // Computed once per template: the list of workflows refreshes in the background, and a new name under the edits would be a surprise.
  const [base, setBase] = useState<{ id: string; definition: WorkflowDefinition | undefined }>();
  if (templates.data && workflows.data && base?.id !== id) {
    setBase({ id, definition: draftOf(templates.data, workflows.data.map((w) => w.name), id, BLANK_TEMPLATE) });
  }

  const error = templates.error ?? workflows.error ?? catalog.error;
  if (error) {
    return (
      <Page title="New workflow">
        <BackendErrorAlert title="Could not load what a new workflow starts from" error={error} />
      </Page>
    );
  }
  if (!base || base.id !== id || !catalog.data) {
    return (
      <Page title="New workflow" pending>
        <Skeleton className="oas:h-[42rem] oas:w-full" />
      </Page>
    );
  }
  if (!base.definition) {
    return (
      <Page title="New workflow">
        <EmptyState
          title="Template not found"
          description="This server has no template of that name. Start from another one."
          actions={
            <Button variant="outline" asChild>
              <Link to={path('workflows')}>Back to workflows</Link>
            </Button>
          }
        />
      </Page>
    );
  }
  return <Draft key={id} base={base.definition} catalog={catalog.data} admin={admin} startInAssistant={startInAssistant} />;
}
