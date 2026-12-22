import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Button, DisabledReason, EmptyState, Item, ItemActions, ItemContent, ItemTitle, MetaList, Page, QueryState, stretchedLinkClassName, StatusBadge, Switch } from '@oakestra/ui';
import { DataList } from '@oakestra/ui/data-table';
import { PlusIcon, WorkflowIcon } from 'lucide-react';
import { useState } from 'react';
import { Link, useNavigate } from 'react-router';

import { type Catalog, useIsAdmin, useRepositories, useSetWorkflowEnabled, useWorkflowCatalog, useWorkflows, type Workflow } from '../api';
import { NewWorkflowDialog, newWorkflowQuery } from '../components/new-workflow-dialog';
import { SetupBanner } from '../components/setup-banner';
import { triggerTitle } from '../designer/catalog';
import { repositoryOf, triggersWithoutRepository } from '../designer/model';
import { plural } from '../lib';
import { modeOf } from '../workflows/mode';
import { SWITCH_ON_NEEDS_REPOSITORY } from '../workflows/templates';

// Module scope: these feed the row model and must keep their identity.
const searchValue = (workflow: Workflow) => `${workflow.name} ${workflow.description}`;
const sortOptions = [
  { id: 'name', label: 'Name', value: (workflow: Workflow) => workflow.name },
  { id: 'changed', label: 'Changed most recently', value: (workflow: Workflow) => workflow.updated_at, desc: true },
] as const;

/** Where a workflow listens, in a few words: its repositories, or what starts it when it has none. */
function whereText(workflow: Workflow, names: string[], catalog: Catalog | undefined): string {
  const triggers = workflow.definition.triggers ?? [];
  if (triggers.some((t) => repositoryOf(t))) {
    if (workflow.repository_ids.length === 0) return 'No repository chosen';
    return names.length > 0 ? names.join(', ') : plural(workflow.repository_ids.length, 'repository', 'repositories');
  }
  if (triggers.length === 0) return 'No trigger yet';
  return [...new Set(triggers.map((t) => (catalog ? triggerTitle(catalog, t) : (t.event ?? 'Trigger'))))].join(', ');
}

function EnabledSwitch({ workflow, admin }: { workflow: Workflow; admin: boolean }) {
  const set = useSetWorkflowEnabled();
  if (!admin) return <StatusBadge tone={workflow.enabled ? 'success' : 'neutral'}>{workflow.enabled ? 'On' : 'Off'}</StatusBadge>;
  // Said before the server refuses, as the workflow's own page does.
  const blocked = !workflow.enabled && triggersWithoutRepository(workflow.definition).length > 0;
  return (
    <DisabledReason className="oas:relative oas:z-10" reason={blocked ? SWITCH_ON_NEEDS_REPOSITORY : undefined}>
      <Switch
        className="oas:relative oas:z-10"
        checked={workflow.enabled}
        disabled={set.isPending || blocked}
        aria-label={`Switch ${workflow.name} on or off`}
        onCheckedChange={(enabled) => set.mutate({ id: workflow.id, enabled })}
      />
    </DisabledReason>
  );
}

export function WorkflowsPage() {
  const query = useWorkflows();
  const repositories = useRepositories();
  const catalog = useWorkflowCatalog();
  const admin = useIsAdmin();
  const path = useAddonPath();
  const navigate = useNavigate();
  const [creating, setCreating] = useState(false);

  const newButton = admin ? (
    <Button onClick={() => setCreating(true)}>
      <PlusIcon aria-hidden /> New workflow
    </Button>
  ) : null;

  return (
    <Page title="Workflows" description="What OakAssistant does: what starts a run, and the steps it takes." actions={query.data && query.data.length > 0 ? newButton : null}>
      <SetupBanner />
      <QueryState query={query} skeleton="list" errorTitle="Could not load the workflows">
        {(rows) => (
          <DataList
            label="Workflows"
            noun="workflow"
            data={rows}
            getRowId={(workflow) => workflow.id}
            searchValue={searchValue}
            searchPlaceholder="Search workflows"
            sortOptions={sortOptions}
            emptyState={
              <EmptyState
                icon={<WorkflowIcon />}
                title="No workflows yet"
                description={admin ? 'Start from a template or from a blank one.' : 'An administrator has to create the first workflow.'}
                actions={newButton}
              />
            }
            renderItem={(workflow) => {
              const mode = modeOf(workflow.definition, catalog.data);
              const names = workflow.repository_ids.map((id) => repositories.data?.find((r) => r.id === id)?.full_name ?? '').filter(Boolean);
              return (
                <Item>
                  <ItemContent>
                    <ItemTitle>
                      <Link to={path('workflows', workflow.id)} className={stretchedLinkClassName}>
                        {workflow.name}
                      </Link>
                    </ItemTitle>
                    {workflow.description ? <p className="oas:truncate oas:text-sm oas:text-muted-foreground">{workflow.description}</p> : null}
                    <MetaList size="xs">
                      <span>Version {workflow.version}</span>
                      {mode ? <span>{mode.text}</span> : null}
                      <span className="oas:min-w-0 oas:truncate" title={names.join(', ')}>
                        {whereText(workflow, names, catalog.data)}
                      </span>
                    </MetaList>
                  </ItemContent>
                  <ItemActions>
                    <EnabledSwitch workflow={workflow} admin={admin} />
                  </ItemActions>
                </Item>
              );
            }}
          />
        )}
      </QueryState>
      <NewWorkflowDialog
        open={creating}
        onOpenChange={setCreating}
        onChoose={(template) => {
          setCreating(false);
          void navigate(`${path('workflows', 'new')}?${newWorkflowQuery(template)}`);
        }}
      />
    </Page>
  );
}
