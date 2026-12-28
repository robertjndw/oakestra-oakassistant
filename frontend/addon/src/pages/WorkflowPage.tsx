import { type AddonCrumbProps, useAddonPath, useNotify, useTabParam } from '@oakestra/dashboard-sdk';
import {
  Button,
  ConfirmDialog,
  DisabledReason,
  EmptyState,
  ItemGroup,
  Page,
  QueryState,
  SectionCard,
  StatusBadge,
  Switch,
  Tabs,
  TabsList,
  TabsTrigger,
  Tooltip,
  TooltipContent,
  TooltipTrigger,
  UnsavedChangesGuard,
} from '@oakestra/ui';
import { ArrowRightIcon, ListChecksIcon, PlayIcon, Trash2Icon } from 'lucide-react';
import { useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';

import {
  useDeleteWorkflow,
  useIsAdmin,
  useRepositories,
  useRuns,
  useSetWorkflowEnabled,
  useWorkflow,
  useWorkflowCatalog,
  type RunDetail,
  type Workflow,
} from '../api';
import { RunRow } from '../components/run-row';
import { RunItemLessDialog } from '../components/run-itemless-form';
import { RunNowDialog } from '../components/run-now-dialog';
import { TriageOutcomesSection } from '../components/triage-outcomes';
import { DefinitionEditor } from '../components/workflow-editor';
import { WorkflowVersions } from '../components/workflow-versions';
import { triggersWithoutRepository } from '../designer/model';
import { modeOf } from '../workflows/mode';
import { SWITCH_ON_NEEDS_REPOSITORY } from '../workflows/templates';

/** What deleting does, including to the workflows that start this one: their steps will be skipped without an error. */
function deleteText({ used_by: users = [] }: Workflow): string {
  const base = 'Runs in progress are cancelled. Switching the workflow off instead only stops new runs and lets those finish. Past runs stay readable.';
  if (users.length === 0) return base;
  const names = users.map((u) => u.name).join(', ');
  return `${base} It is started by ${users.length === 1 ? 'the workflow' : `${users.length} workflows:`} ${names}. The steps that start it will be skipped.`;
}

/** The server lists triggers only for a workflow whose triggers have no issue or pull request. */
const isItemLess = (w: Workflow) => (w.triggers?.length ?? 0) > 0;

const WORKFLOW = 'workflow';
const VERSIONS = 'versions';
const RUNS = 'runs';
// An unknown tab id falls back to the first, so a link with `?tab=definition` still opens the editor.
const TABS = [
  { id: WORKFLOW, label: 'Workflow' },
  { id: RUNS, label: 'Runs' },
  { id: VERSIONS, label: 'Versions' },
];

// Shares the page's query, so the crumb costs no extra request.
export function WorkflowCrumb({ params }: AddonCrumbProps) {
  return useWorkflow(params.workflowId).data?.name ?? 'Workflow';
}

const NO_REPOSITORY = 'A run needs a repository. Choose one in the Repository trigger and save.';

/**
 * On or off, in the header beside Run now. The reason it cannot be switched on is read from the
 * disabled control and also stays on the page, since a tooltip on a disabled switch is easy to miss.
 */
function EnabledSwitch({ workflow, admin, blocked }: { workflow: Workflow; admin: boolean; blocked: boolean }) {
  const enable = useSetWorkflowEnabled();
  const word = workflow.enabled ? 'On' : 'Off';
  const explanation = workflow.enabled ? 'On: its triggers start runs. Switching it off only stops new runs; runs in progress finish.' : 'Off: no new runs start. Runs in progress finish.';
  if (!admin) {
    return (
      <StatusBadge tone={workflow.enabled ? 'success' : 'neutral'} title={explanation}>
        {word}
      </StatusBadge>
    );
  }
  const cannot = !workflow.enabled && blocked;
  const control = (
    <span className="oas:flex oas:items-center oas:gap-2">
      <Switch id="workflow-enabled" aria-label="Workflow switched on" checked={workflow.enabled} disabled={enable.isPending || cannot} onCheckedChange={(enabled) => enable.mutate({ id: workflow.id, enabled })} />
      <label htmlFor="workflow-enabled" className="oas:text-sm oas:font-medium">
        {word}
      </label>
    </span>
  );
  if (cannot) return <DisabledReason reason={SWITCH_ON_NEEDS_REPOSITORY}>{control}</DisabledReason>;
  return (
    <Tooltip>
      <TooltipTrigger asChild>{control}</TooltipTrigger>
      <TooltipContent>{explanation}</TooltipContent>
    </Tooltip>
  );
}

function WorkflowRuns({ workflow, admin }: { workflow: Workflow; admin: boolean }) {
  const runs = useRuns({ workflowId: workflow.id, limit: 10 });
  const repositories = useRepositories();
  const path = useAddonPath();
  const listened = (repositories.data ?? []).filter((r) => workflow.repository_ids.includes(r.id));
  return (
    <>
      <SectionCard
        title="Runs"
        description="The latest runs of this workflow."
        actions={
          <Button variant="ghost" size="sm" asChild>
            <Link to={`${path('runs')}?workflow=${encodeURIComponent(workflow.id)}`}>
              View all runs <ArrowRightIcon aria-hidden />
            </Link>
          </Button>
        }
        flush
      >
        <QueryState query={runs} scope="section" errorTitle="Could not load the runs">
          {(list) =>
            list.length === 0 ? (
              <EmptyState icon={<ListChecksIcon />} title="No runs yet" description={admin ? 'They appear when a trigger fires. You can also start one with Run now.' : 'They appear when a trigger fires.'} />
            ) : (
              <ItemGroup aria-label="Runs of this workflow">
                {list.map((run) => (
                  <RunRow key={run.id} run={run} showWorkflow={false} repository={listened.length > 1 ? repositories.data?.find((r) => r.id === run.repository_id)?.full_name : undefined} />
                ))}
              </ItemGroup>
            )
          }
        </QueryState>
      </SectionCard>
      <TriageOutcomesSection workflow={workflow} repositories={listened} />
    </>
  );
}

/**
 * One workflow. The editor starts from the version the page had when it was opened and says so when a
 * newer one appears, rather than being reset under the edits.
 */
export function WorkflowPage() {
  const { workflowId } = useParams();
  const path = useAddonPath();
  const navigate = useNavigate();
  const notify = useNotify();
  const admin = useIsAdmin();
  const query = useWorkflow(workflowId);
  const catalog = useWorkflowCatalog();
  const workflow = query.data;
  const remove = useDeleteWorkflow();
  const tabIds = useMemo(() => TABS.map((t) => t.id), []);
  const [tab, setTab] = useTabParam(tabIds);
  const [dialog, setDialog] = useState<'run' | 'delete'>();
  const [dirty, setDirty] = useState(false);
  const close = () => setDialog(undefined);
  // Opening the run would ask to discard unsaved edits, so offer a link instead.
  const started = (run: RunDetail) => {
    close();
    const open = () => void navigate(path('runs', run.id));
    if (dirty) notify.success(run.dry_run ? 'Dry run started' : 'Run started', { action: { label: 'Open run', onClick: open } });
    else open();
  };
  const mode = workflow ? modeOf(workflow.definition, catalog.data) : undefined;
  const missing = workflow ? triggersWithoutRepository(workflow.definition).length > 0 : false;

  return (
    <Page
      title={workflow?.name}
      fallbackTitle="Workflow"
      loading={query.isPending}
      // Only the editor fills the screen; Runs and Versions are lists that scroll the page.
      fill={tab === WORKFLOW && workflow !== undefined}
      meta={workflow ? [<span key="version">Version {workflow.version}</span>, ...(mode ? [<span key="mode" data-testid="workflow-mode">{mode.text}</span>] : [])] : null}
      tabs={
        workflow ? (
          <Tabs value={tab} onValueChange={setTab}>
            <TabsList variant="underline" aria-label="Workflow sections">
              {TABS.map((t) => {
                const unsaved = t.id === WORKFLOW && dirty;
                return (
                  <TabsTrigger key={t.id} value={t.id}>
                    {t.label}
                    {/* Without the space outside the span the accessible name reads "Workflow(unsaved changes)". */}
                    {unsaved ? <>{' '}<span className="oas:sr-only">(unsaved changes)</span></> : null}
                    {unsaved ? <span aria-hidden className="oas:ml-1 oas:inline-block oas:size-1.5 oas:rounded-full oas:bg-primary" /> : null}
                  </TabsTrigger>
                );
              })}
            </TabsList>
          </Tabs>
        ) : null
      }
      actions={
        workflow ? (
          <>
            <EnabledSwitch workflow={workflow} admin={admin} blocked={missing} />
            {admin ? (
              <>
                <DisabledReason reason={workflow.repository_ids.length === 0 && !isItemLess(workflow) ? NO_REPOSITORY : undefined}>
                  <Button onClick={() => setDialog('run')} disabled={workflow.repository_ids.length === 0 && !isItemLess(workflow)}>
                    <PlayIcon aria-hidden /> Run now
                  </Button>
                </DisabledReason>
                <Button variant="outline" onClick={() => {
                    // Refresh used_by, which changes when other workflows are saved. This page does not poll.
                    void query.refetch();
                    setDialog('delete');
                  }}>
                  <Trash2Icon aria-hidden /> Delete
                </Button>
              </>
            ) : null}
          </>
        ) : null
      }
    >
      <UnsavedChangesGuard when={dirty} />
      <QueryState
        query={query}
        errorTitle="Could not load the workflow"
        notFound={{
          title: 'Workflow not found',
          description: 'There is no workflow with this id (any more).',
          back: { href: path('workflows'), label: 'Back to workflows' },
        }}
      >
        {(found) => {
          return (
            // The page's last child, which `fill` stretches down to the bottom of the screen.
            <div className="oas:flex oas:min-w-0 oas:flex-col oas:gap-6">
              {missing && !found.enabled ? (
                <p className="oas:text-sm oas:text-destructive" data-testid="workflow-missing">
                  {SWITCH_ON_NEEDS_REPOSITORY}
                </p>
              ) : null}
              {/* Hidden rather than unmounted, so an unsaved draft survives a look at another tab. */}
              <div hidden={tab !== WORKFLOW} className={tab === WORKFLOW ? 'oas:flex oas:min-h-0 oas:flex-1 oas:flex-col' : undefined}>
                <DefinitionEditor workflow={found} admin={admin} visible={tab === WORKFLOW} onDirty={setDirty} />
              </div>
              {tab === VERSIONS ? <WorkflowVersions workflow={found} admin={admin} unsaved={dirty} /> : null}
              {tab === RUNS ? <WorkflowRuns workflow={found} admin={admin} /> : null}

              <ConfirmDialog
                open={dialog === 'delete'}
                onOpenChange={(open) => !open && close()}
                title={`Delete ${found.name}?`}
                description={deleteText(found)}
                confirmLabel="Delete"
                pendingLabel="Deleting..."
                destructive
                pending={remove.isPending}
                onConfirm={() => remove.mutate(found, { onSuccess: () => void navigate(path('workflows')), onSettled: close })}
              />
              {isItemLess(found) ? (
                <RunItemLessDialog
                  open={dialog === 'run'}
                  onOpenChange={(open) => !open && close()}
                  workflow={found}
                  enabled={found.enabled}
                  unsaved={dirty}
                  onStarted={started}
                />
              ) : (
                <RunNowDialog
                  open={dialog === 'run'}
                  onOpenChange={(open) => !open && close()}
                  workflowId={found.id}
                  enabled={found.enabled}
                  unsaved={dirty}
                  onStarted={started}
                  onViewRuns={(workflow, repository) => {
                    if (dirty) {
                      // The Runs tab lists them too, and the draft survives there.
                      close();
                      setTab(RUNS);
                    } else void navigate(`${path('runs')}?workflow=${encodeURIComponent(workflow)}&repository=${encodeURIComponent(repository)}`);
                  }}
                />
              )}
            </div>
          );
        }}
      </QueryState>
    </Page>
  );
}
