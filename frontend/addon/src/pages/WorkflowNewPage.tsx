import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Alert, AlertDescription, AlertTitle, Button, EmptyState, FieldDescription, FieldError, FieldLabel, OptionSelect, Page, SectionCard, Skeleton, UnsavedChangesGuard } from '@oakestra/ui';
import { CircleAlertIcon } from 'lucide-react';
import { useMemo, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';

import { type Catalog, useConnections, useCreateWorkflow, useIntegrations, useIsAdmin, useRepositories, useValidateWorkflow, useWorkflowCatalog, useWorkflows, useWorkflowTemplates, type WorkflowDefinition } from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { BLANK_TEMPLATE } from '../components/new-workflow-dialog';
import { EditorFrame, useWorkflowEditor, type View } from '../components/workflow-editor';
import { triggersWithoutRepository } from '../designer/model';
import { applyNeeds, choicesFor, type Need, needKey, needsOf, needValue } from '../workflows/needs';
import { readSettings } from '../workflows/settings';
import { draftOf, listensToRepositories } from '../workflows/templates';

/**
 * What the template cannot know (a chat service, a repository to open issues in): asked for here,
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
          const noun = n.kind === 'integration' ? 'service' : 'repository';
          const article = 'a';
          const label = n.setting ? (labels.get(n.setting) ?? n.setting) : `The ${noun} for ${n.stepId}`;
          const current = needValue(definition, n);
          const value = typeof current === 'string' && current !== needValue(base, n) && options.some((o) => o.value === current) ? current : '';
          return (
            <div key={key} className="oas:space-y-1.5" data-invalid={missing.has(key) || undefined}>
              <FieldLabel htmlFor={`need-${key}`}>{label}</FieldLabel>
              <OptionSelect id={`need-${key}`} aria-label={label} value={value} options={options} placeholder={`Choose ${article} ${noun}`} disabled={options.length === 0} onValueChange={(v) => onChoose(n, v)} />
              {options.length === 0 ? (
                <FieldDescription>
                  {n.kind === 'integration' ? 'There is no fitting service yet. ' : 'No repository is added yet. '}
                  <Link to={path('integrations')} className="oas:underline oas:underline-offset-2">
                    {n.kind === 'integration' ? 'Add one under Integrations' : 'Set up an account under Integrations'}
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

/** The editor on a workflow that does not exist yet. The first save creates it and the page moves to it. */
function Draft({ base, catalog, admin, startInAssistant }: { base: WorkflowDefinition; catalog: Catalog; admin: boolean; startInAssistant: boolean }) {
  const path = useAddonPath();
  const navigate = useNavigate();
  const [view, setView] = useState<View>(admin && startInAssistant ? 'assistant' : 'designer');
  const create = useCreateWorkflow();
  const read = useValidateWorkflow();
  const connections = useConnections();
  const [missing, setMissing] = useState<ReadonlySet<string>>(new Set());
  const needs = useMemo(() => needsOf(base, catalog), [base, catalog]);
  const unchosen = (def: WorkflowDefinition) =>
    needs.filter((n) => {
      const v = needValue(def, n);
      return typeof v !== 'string' || v === '' || v === needValue(base, n);
    });
  const editor = useWorkflowEditor({
    base,
    admin,
    view,
    onView: setView,
    checkUnedited: true,
    quietWhenEmpty: true,
    onSave: async (body, { off }) => {
      // Text is judged as the server reads it, so a repository or a choice typed in the YAML counts.
      const def = 'definition' in body ? body.definition : (await read.mutateAsync({ yaml: body.yaml })).definition;
      const open = def ? unchosen(def) : [];
      setMissing(new Set(open.map(needKey)));
      if (open.length > 0) return false;
      // Switched off until every Repository trigger names a repository: the server refuses it switched on.
      const saved = await create.mutateAsync({ ...body, enabled: !off && (!def || triggersWithoutRepository(def).length === 0) });
      void navigate(`${path('workflows', saved.id)}?tab=workflow`, { replace: true });
      return true;
    },
  });
  // Typed YAML is read by the server only on Validate, Save or a switch of view; until then the designer's
  // definition is older than the text, so nothing below may be judged on it or written into it.
  const typed = editor.draft.source === 'yaml';
  const definition = typed ? editor.validation?.definition : editor.draft.definition;

  const noAccount = definition !== undefined && listensToRepositories(definition) && connections.data !== undefined && connections.data.length === 0;
  const off = definition !== undefined && triggersWithoutRepository(definition).length > 0;

  return (
    <Page
      title={definition?.name || 'New workflow'}
      description="Not saved yet. Nothing runs until you save it."
      fill
      actions={
        admin ? (
          <Button variant="outline" asChild>
            <Link to={path('workflows')}>Cancel</Link>
          </Button>
        ) : null
      }
    >
      <UnsavedChangesGuard when={editor.draft.dirty && !create.isSuccess} />
      {needs.length > 0 && admin && !typed ? (
        <NeedsCard
          base={base}
          definition={editor.draft.definition}
          needs={needs}
          missing={missing}
          onChoose={(need, value) => {
            setMissing((m) => new Set([...m].filter((k) => k !== needKey(need))));
            editor.edit(applyNeeds(structuredClone(editor.draft.definition), [need], { [needKey(need)]: value }));
          }}
        />
      ) : null}
      <EditorFrame
        editor={editor}
        // Saved switched on as soon as every Repository trigger names a repository, so the label says so.
        saveLabel={definition === undefined ? 'Save' : off ? 'Save switched off' : 'Save and switch on'}
        saveOff={off ? undefined : { label: 'Save switched off', description: 'Nothing runs until you switch it on.', helps: (p) => p.message.includes('switched on') }}
        notices={
          <>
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
                <AlertDescription>It will be saved switched off: choose a repository in the Repository trigger to switch it on, or save now and choose later.</AlertDescription>
              </Alert>
            ) : null}
          </>
        }
      />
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
