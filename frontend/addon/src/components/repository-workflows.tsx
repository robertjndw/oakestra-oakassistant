import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Button, EmptyState, Item, ItemActions, ItemContent, ItemGroup, ItemTitle, MetaList, QueryState, SectionCard, StatusBadge } from '@oakestra/ui';
import { PlusIcon, WorkflowIcon } from 'lucide-react';
import { Link } from 'react-router';

import { type Repository, useIsAdmin, useSetWorkflowRepository, useWorkflows } from '../api';

/**
 * The workflows of one repository, with the others to attach. Attaching rewrites a workflow's
 * repositories, which is a new version of it, so a stale page is refused by the backend and refreshed.
 */
export function RepositoryWorkflows({ repository }: { repository: Repository }) {
  const workflows = useWorkflows();
  const admin = useIsAdmin();
  const path = useAddonPath();
  const set = useSetWorkflowRepository();
  return (
    <SectionCard title="Workflows" description="What runs on this repository. A workflow can run on several repositories.">
      <QueryState query={workflows} scope="section" errorTitle="Could not load the workflows">
        {(all) => {
          const here = all.filter((w) => w.repository_ids.includes(repository.id));
          const others = all.filter((w) => !w.repository_ids.includes(repository.id));
          return (
            <div className="oas:space-y-4">
              {here.length === 0 ? (
                <EmptyState size="sm" icon={<WorkflowIcon />} title="No workflow runs here" description="Attach one below, or create one on the Workflows page." />
              ) : (
                <ItemGroup aria-label="Workflows on this repository">
                  {here.map((w) => (
                    <Item key={w.id} size="sm">
                      <ItemContent>
                        <ItemTitle>
                          <Link to={path('workflows', w.id)} className="oas:underline-offset-2 oas:hover:underline">
                            {w.name}
                          </Link>
                          <StatusBadge tone={w.enabled ? 'success' : 'neutral'}>{w.enabled ? 'On' : 'Off'}</StatusBadge>
                        </ItemTitle>
                        <MetaList size="xs">
                          <span>Version {w.version}</span>
                        </MetaList>
                      </ItemContent>
                      {admin ? (
                        <ItemActions>
                          <Button
                            variant="outline"
                            size="sm"
                            disabled={set.isPending}
                            aria-label={`Detach ${w.name}`}
                            onClick={() => set.mutate({ id: w.id, repositoryId: repository.id, attach: false, baseVersion: w.version })}
                          >
                            Detach
                          </Button>
                        </ItemActions>
                      ) : null}
                    </Item>
                  ))}
                </ItemGroup>
              )}
              {admin && others.length > 0 ? (
                <div>
                  <p className="oas:mb-1 oas:text-sm oas:font-medium">Other workflows</p>
                  <ItemGroup aria-label="Workflows that can be attached">
                    {others.map((w) => (
                      <Item key={w.id} size="sm">
                        <ItemContent>
                          <ItemTitle>{w.name}</ItemTitle>
                        </ItemContent>
                        <ItemActions>
                          <Button
                            variant="outline"
                            size="sm"
                            disabled={set.isPending}
                            aria-label={`Attach ${w.name}`}
                            onClick={() => set.mutate({ id: w.id, repositoryId: repository.id, attach: true, baseVersion: w.version })}
                          >
                            <PlusIcon aria-hidden /> Attach
                          </Button>
                        </ItemActions>
                      </Item>
                    ))}
                  </ItemGroup>
                </div>
              ) : null}
            </div>
          );
        }}
      </QueryState>
    </SectionCard>
  );
}
