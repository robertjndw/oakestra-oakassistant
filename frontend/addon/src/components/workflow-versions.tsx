import { Button, ConfirmDialog, Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, EmptyState, Item, ItemActions, ItemContent, ItemGroup, ItemTitle, MetaList, QueryState, RelativeTime, Skeleton } from '@oakestra/ui';
import { HistoryIcon, RotateCcwIcon } from 'lucide-react';
import { useState } from 'react';

import { errorText, useSaveWorkflow, useWorkflowExport, useWorkflowVersions, type Workflow, type WorkflowVersion } from '../api';
import { BackendErrorAlert } from './backend-error';

function VersionText({ workflow, version }: { workflow: Workflow; version: number }) {
  const exported = useWorkflowExport(workflow.id, version);
  if (exported.isPending) return <Skeleton className="oas:h-64 oas:w-full" />;
  if (exported.isError) return <BackendErrorAlert title="Could not load this version" error={exported.error} />;
  return (
    <pre aria-label={`Version ${version} as YAML`} className="oas:max-h-[28rem] oas:overflow-auto oas:rounded-md oas:border oas:bg-muted/40 oas:p-3 oas:font-mono oas:text-xs">
      {exported.data}
    </pre>
  );
}

/**
 * Every saved version, newest first. A version is never edited: restoring one saves its definition as
 * the next version, on top of the current one.
 */
export function WorkflowVersions({ workflow, admin, unsaved = false }: { workflow: Workflow; admin: boolean; /** The editor tab holds changes that a restore leaves behind on an older version. */ unsaved?: boolean }) {
  const versions = useWorkflowVersions(workflow.id);
  const save = useSaveWorkflow();
  const [viewing, setViewing] = useState<WorkflowVersion>();
  const [restoring, setRestoring] = useState<WorkflowVersion>();

  return (
    <>
      <QueryState query={versions} skeleton="list" errorTitle="Could not load the versions">
        {(list) =>
          list.length === 0 ? (
            <EmptyState icon={<HistoryIcon />} title="No versions" description="A workflow has a version as soon as it is saved." />
          ) : (
            <ItemGroup aria-label="Versions">
              {list.map((v) => (
                <Item key={v.version} size="sm">
                  <ItemContent>
                    <ItemTitle>
                      Version {v.version}
                      {v.version === workflow.version ? <span className="oas:text-xs oas:font-normal oas:text-muted-foreground">current</span> : null}
                    </ItemTitle>
                    <MetaList size="xs">
                      <span>{v.created_by ? `Saved by ${v.created_by}` : 'Saved'}</span>
                      <RelativeTime value={v.created_at} />
                    </MetaList>
                  </ItemContent>
                  <ItemActions>
                    <Button variant="ghost" size="sm" onClick={() => setViewing(v)} aria-label={`View version ${v.version}`}>
                      View
                    </Button>
                    {admin && v.version !== workflow.version ? (
                      <Button variant="outline" size="sm" onClick={() => { save.reset(); setRestoring(v); }} aria-label={`Restore version ${v.version}`}>
                        <RotateCcwIcon aria-hidden /> Restore
                      </Button>
                    ) : null}
                  </ItemActions>
                </Item>
              ))}
            </ItemGroup>
          )
        }
      </QueryState>

      <Dialog open={!!viewing} onOpenChange={(open) => !open && setViewing(undefined)}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>Version {viewing?.version}</DialogTitle>
            <DialogDescription>Read only. The version is shown as the server would export it.</DialogDescription>
          </DialogHeader>
          <DialogBody>{viewing ? <VersionText workflow={workflow} version={viewing.version} /> : null}</DialogBody>
          <DialogFooter>
            <Button variant="outline" onClick={() => setViewing(undefined)}>
              Close
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!restoring}
        onOpenChange={(open) => !open && setRestoring(undefined)}
        title={`Restore version ${restoring?.version}?`}
        description={`Its workflow, with the repositories it listed, is saved as version ${workflow.version + 1}. The current version stays in the list.${unsaved ? ' Your unsaved changes in the Workflow tab are based on the current version and can no longer be saved after this.' : ''}`}
        confirmLabel="Restore"
        pendingLabel="Restoring..."
        pending={save.isPending}
        error={save.error ? errorText(save.error) : undefined}
        onConfirm={() => {
          if (!restoring) return;
          save.mutate(
            { id: workflow.id, definition: restoring.definition, base_version: workflow.version },
            { onSuccess: () => setRestoring(undefined) },
          );
        }}
      />
    </>
  );
}
