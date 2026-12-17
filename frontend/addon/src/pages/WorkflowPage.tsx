import { type AddonCrumbProps, useAddonPath, useTabParam } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  ConfirmDialog,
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
} from '@oakestra/ui';
import { ArrowRightIcon, ListChecksIcon, PlayIcon, Trash2Icon } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';

import {
  useDeleteWorkflow,
  useIsAdmin,
  useRepositories,
  useRuns,
  useSetWorkflowEnabled,
  useWorkflow,
  type Workflow,
} from '../api';
import { TriggersCard } from '../components/triggers-card';
import { RunRow } from '../components/run-row';
import { RunItemLessDialog } from '../components/run-itemless-form';
import { RunNowDialog } from '../components/run-now-dialog';
import { SetupBanner } from '../components/setup-banner';
import { TriageOutcomesSection } from '../components/triage-outcomes';
import { DefinitionEditor } from '../components/workflow-editor';
import { WorkflowSettings } from '../components/workflow-settings';
import { WorkflowVersions } from '../components/workflow-versions';
import { repositoryName } from '../designer/nodes';
import { triggersWithoutRepository } from '../designer/model';
import { plural } from '../lib';
import { useBaseline, useUnsavedWarning } from '../workflows/baseline';
import { modeOf } from '../workflows/mode';

/** The server lists triggers only for a workflow whose triggers have no issue or pull request. */
const isItemLess = (w: Workflow) => (w.triggers?.length ?? 0) > 0;

const OVERVIEW = 'overview';
const SETTINGS = 'settings';
const DEFINITION = 'definition';
const VERSIONS = 'versions';
const RUNS = 'runs';
const TABS = [
  { id: OVERVIEW, label: 'Overview' },
  { id: SETTINGS, label: 'Settings' },
  { id: DEFINITION, label: 'Definition' },
  { id: VERSIONS, label: 'Versions' },
  { id: RUNS, label: 'Runs' },
];

// Shares the page's query, so the crumb costs no extra request.
export function WorkflowCrumb({ params }: AddonCrumbProps) {
  return useWorkflow(params.workflowId).data?.name ?? 'Workflow';
}

/** Where a workflow with a Repository trigger listens. Read here, changed in the trigger itself. */
function Repositories({ workflow, onEdit }: { workflow: Workflow; onEdit: () => void }) {
  const repositories = useRepositories();
  const path = useAddonPath();
  return (
    <SectionCard
      title="Repositories"
      description="Where its Repository trigger listens. Change them in the trigger on the Definition tab."
      actions={
        <Button variant="ghost" size="sm" onClick={onEdit}>
          Open the trigger <ArrowRightIcon aria-hidden />
        </Button>
      }
    >
      {workflow.repositories.length === 0 ? (
        <EmptyState size="sm" title="No repository chosen" description="Until one is chosen the workflow stays switched off." />
      ) : (
        <ItemGroup aria-label="Repositories">
          {workflow.repositories.map((ref, i) => {
            const id = workflow.repository_ids[i];
            const known = repositories.data?.find((r) => r.id === id);
            return (
              <div key={ref} className="oas:flex oas:items-center oas:justify-between oas:gap-3 oas:border-b oas:py-2 oas:text-sm oas:last:border-b-0">
                {known ? (
                  <Link to={path('integrations', 'repositories', known.id)} className="oas:underline-offset-2 oas:hover:underline">
                    {known.full_name}
                  </Link>
                ) : (
                  <span>{repositoryName(ref)}</span>
                )}
                {known && !known.enabled ? <StatusBadge tone="neutral">Paused</StatusBadge> : null}
              </div>
            );
          })}
        </ItemGroup>
      )}
    </SectionCard>
  );
}

function WorkflowRuns({ workflow, admin }: { workflow: Workflow; admin: boolean }) {
  const runs = useRuns({ workflowId: workflow.id });
  const repositories = useRepositories();
  const path = useAddonPath();
  const attached = (repositories.data ?? []).filter((r) => workflow.repository_ids.includes(r.id));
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
                {list.slice(0, 10).map((run) => (
                  <RunRow key={run.id} run={run} showWorkflow={false} repository={attached.length > 1 ? repositories.data?.find((r) => r.id === run.repository_id)?.full_name : undefined} />
                ))}
              </ItemGroup>
            )
          }
        </QueryState>
      </SectionCard>
      <TriageOutcomesSection workflow={workflow} repositories={attached} />
    </>
  );
}

/**
 * One workflow. Each editor (settings form, YAML) starts from the version the page had when it was
 * opened and says so when a newer one appears, rather than being reset under the edits.
 */
export function WorkflowPage() {
  const { workflowId } = useParams();
  const path = useAddonPath();
  const navigate = useNavigate();
  const admin = useIsAdmin();
  const query = useWorkflow(workflowId);
  const workflow = query.data;
  const enable = useSetWorkflowEnabled();
  const remove = useDeleteWorkflow();
  const tabIds = useMemo(() => TABS.map((t) => t.id), []);
  const [tab, setTab] = useTabParam(tabIds);
  const [dialog, setDialog] = useState<'run' | 'delete'>();
  const [dirty, setDirty] = useState({ settings: false, definition: false });
  const onSettingsDirty = useCallback((settings: boolean) => setDirty((d) => (d.settings === settings ? d : { ...d, settings })), []);
  const onDefinitionDirty = useCallback((definition: boolean) => setDirty((d) => (d.definition === definition ? d : { ...d, definition })), []);
  useUnsavedWarning(dirty.settings || dirty.definition);
  const close = () => setDialog(undefined);
  const [first] = workflow?.repository_ids ?? [];

  return (
    <Page
      title={workflow?.name}
      fallbackTitle="Workflow"
      pending={query.isPending}
      description={workflow?.description || undefined}
      meta={workflow ? <span>Version {workflow.version}</span> : null}
      tabs={
        workflow ? (
          <Tabs value={tab} onValueChange={setTab}>
            <TabsList variant="underline" aria-label="Workflow sections">
              {TABS.map((t) => {
                const unsaved = (t.id === SETTINGS && dirty.settings) || (t.id === DEFINITION && dirty.definition);
                return (
                  <TabsTrigger key={t.id} value={t.id}>
                    {t.label}
                    {/* Without the space outside the span the accessible name reads "Definition(unsaved changes)". */}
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
        workflow && admin ? (
          <>
            <Button onClick={() => setDialog('run')} disabled={workflow.repository_ids.length === 0 && !isItemLess(workflow)}>
              <PlayIcon aria-hidden /> Run now
            </Button>
            <Button variant="outline" onClick={() => setDialog('delete')}>
              <Trash2Icon aria-hidden /> Delete
            </Button>
          </>
        ) : null
      }
    >
      <SetupBanner />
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
          const mode = modeOf(found.definition);
          const missing = triggersWithoutRepository(found.definition).length > 0;
          return (
            <>
              {tab === OVERVIEW ? (
                <>
                  <SectionCard title="Status" description="Switching a workflow off only stops new runs. Runs in progress finish.">
                    <div className="oas:flex oas:items-center oas:gap-3">
                      {admin ? (
                        <Switch
                          id="workflow-enabled"
                          checked={found.enabled}
                          disabled={enable.isPending || (!found.enabled && missing)}
                          onCheckedChange={(enabled) => enable.mutate({ id: found.id, enabled })}
                        />
                      ) : null}
                      <label htmlFor={admin ? 'workflow-enabled' : undefined} className="oas:text-sm">
                        {found.enabled ? 'On: its triggers start runs' : 'Off: no new runs start'}
                      </label>
                      {admin ? null : <StatusBadge tone={found.enabled ? 'success' : 'neutral'}>{found.enabled ? 'On' : 'Off'}</StatusBadge>}
                    </div>
                    {missing ? (
                      <p className="oas:mt-2 oas:text-sm" data-testid="workflow-missing">
                        To switch it on, choose at least one repository in its Repository trigger on the Definition tab.
                      </p>
                    ) : null}
                    <p className="oas:mt-2 oas:text-sm oas:text-muted-foreground">
                      {plural(found.definition.triggers.length, 'trigger')}, {plural(found.definition.steps.length, 'step')}. Open the Definition tab for the details.
                    </p>
                    {mode ? (
                      <p className="oas:mt-1 oas:text-sm" data-testid="workflow-mode">
                        {mode.text} <span className="oas:text-muted-foreground">Change it in the Settings tab.</span>
                      </p>
                    ) : null}
                  </SectionCard>
                  {isItemLess(found) ? <TriggersCard workflow={found} admin={admin} /> : found.definition.triggers.length > 0 ? <Repositories workflow={found} onEdit={() => setTab(DEFINITION)} /> : null}
                </>
              ) : null}
              {/* Hidden rather than unmounted, so an unsaved draft survives a look at another tab. */}
              <div hidden={tab !== SETTINGS}>
                <SettingsTab workflow={found} admin={admin} first={first} onDirty={onSettingsDirty} />
              </div>
              <div hidden={tab !== DEFINITION}>
                <DefinitionEditor workflow={found} admin={admin} visible={tab === DEFINITION} onDirty={onDefinitionDirty} />
              </div>
              {tab === VERSIONS ? <WorkflowVersions workflow={found} admin={admin} /> : null}
              {tab === RUNS ? <WorkflowRuns workflow={found} admin={admin} /> : null}

              <ConfirmDialog
                open={dialog === 'delete'}
                onOpenChange={(open) => !open && close()}
                title={`Delete ${found.name}?`}
                description="Runs in progress are cancelled. Switching the workflow off instead only stops new runs and lets those finish. Past runs stay readable."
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
                  onStarted={(run) => {
                    close();
                    void navigate(path('runs', run.id));
                  }}
                />
              ) : (
              <RunNowDialog
                open={dialog === 'run'}
                onOpenChange={(open) => !open && close()}
                workflowId={found.id}
                title={`Run ${found.name} now`}
                onStarted={(run) => {
                  close();
                  void navigate(path('runs', run.id));
                }}
                onViewRuns={(workflow, repository) => void navigate(`${path('runs')}?workflow=${encodeURIComponent(workflow)}&repository=${encodeURIComponent(repository)}`)}
              />
              )}
            </>
          );
        }}
      </QueryState>
    </Page>
  );
}

/** The settings form starts from the version it was opened on; a newer version is offered, never forced. */
function SettingsTab({ workflow, admin, first, onDirty }: { workflow: Workflow; admin: boolean; first?: string; onDirty: (dirty: boolean) => void }) {
  const [dirty, setDirty] = useState(false);
  const { base, stale, adopt } = useBaseline(workflow, dirty);
  const report = useCallback(
    (next: boolean) => {
      setDirty(next);
      onDirty(next);
    },
    [onDirty],
  );
  return (
    <div className="oas:space-y-4">
      {stale ? (
        <Alert variant="warning">
          <AlertTitle>A newer version exists</AlertTitle>
          <AlertDescription>
            Version {workflow.version} was saved after the one you are editing (version {base.version}). Saving is refused until you load it.
            <div className="oas:mt-2">
              <Button variant="outline" size="sm" onClick={() => adopt()}>
                Load version {workflow.version} and drop my changes
              </Button>
            </div>
          </AlertDescription>
        </Alert>
      ) : null}
      <WorkflowSettings key={base.version} workflow={base} repositoryId={first} admin={admin} onDirty={report} onSaved={adopt} />
    </div>
  );
}
