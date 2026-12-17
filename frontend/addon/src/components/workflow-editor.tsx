import { Alert, AlertDescription, AlertTitle, Button, Skeleton, Textarea } from '@oakestra/ui';
import { CircleCheckIcon, CircleAlertIcon } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';

import { errorText, type Problem, useSaveWorkflow, useValidateWorkflow, useWorkflow, useWorkflowExport, type Validation, type Workflow, type WorkflowSaved } from '../api';
import { useBaseline } from '../workflows/baseline';
import { BackendErrorAlert } from './backend-error';
import { ProblemList, problemsOf } from './problem-list';

const isConflict = (error: unknown) => (error as { status?: number } | null)?.status === 409;

function EditorBody({
  workflow,
  admin,
  onDirty,
  onLoadLatest,
  onSaved,
  initialWarnings,
}: {
  /** The version this text was read at; saving is only allowed on top of it. */
  workflow: Workflow;
  admin: boolean;
  onDirty: (dirty: boolean) => void;
  onLoadLatest: () => Promise<void>;
  onSaved: (saved: WorkflowSaved) => void;
  initialWarnings: string[];
}) {
  const exported = useWorkflowExport(workflow.id, workflow.version);
  const validate = useValidateWorkflow();
  const save = useSaveWorkflow();
  const [draft, setDraft] = useState<string>();
  const [validation, setValidation] = useState<Validation>();
  const [warnings, setWarnings] = useState<string[]>(initialWarnings);
  const [loading, setLoading] = useState(false);
  const text = draft ?? exported.data ?? '';
  const dirty = draft !== undefined;
  useEffect(() => onDirty(dirty), [dirty, onDirty]);

  const conflict = isConflict(save.error);
  const problems: Problem[] = save.error ? problemsOf(save.error) : (validation?.problems ?? []);
  const shownWarnings = save.error ? [] : validation ? validation.warnings : warnings;

  const edit = (next: string) => {
    setDraft(next === exported.data ? undefined : next);
    setValidation(undefined);
    setWarnings([]);
    save.reset();
  };

  if (exported.isPending) return <Skeleton className="oas:h-96 oas:w-full" />;
  if (exported.isError) return <BackendErrorAlert title="Could not load the definition" error={exported.error} />;

  return (
    <div className="oas:space-y-4">
      <p className="oas:text-sm oas:text-muted-foreground">
        This is version {workflow.version} as the server keeps it. Comments and formatting are not kept: a saved definition is written out again in the server&apos;s own layout.
      </p>
      {conflict ? (
        <Alert variant="warning">
          <CircleAlertIcon aria-hidden />
          <AlertTitle>Someone saved a newer version</AlertTitle>
          <AlertDescription>
            <p>{errorText(save.error)} Your text is still here.</p>
            <div className="oas:mt-2">
              <Button
                variant="outline"
                size="sm"
                loading={loading}
                onClick={() => {
                  setLoading(true);
                  void onLoadLatest().finally(() => setLoading(false));
                }}
              >
                Load the newer version and drop my text
              </Button>
            </div>
          </AlertDescription>
        </Alert>
      ) : save.error && problems.length === 0 ? (
        <BackendErrorAlert title="Could not save the workflow" error={save.error} />
      ) : null}
      <Textarea
        aria-label="Workflow definition (YAML)"
        value={text}
        onChange={(e) => edit(e.target.value)}
        readOnly={!admin}
        rows={28}
        spellCheck={false}
        autoCapitalize="off"
        autoComplete="off"
        className="oas:min-h-96 oas:font-mono oas:text-xs"
      />
      <ProblemList problems={problems} warnings={shownWarnings} />
      {validation && problems.length === 0 && !save.error ? (
        <Alert variant="success">
          <CircleCheckIcon aria-hidden />
          <AlertTitle>No problems</AlertTitle>
          <AlertDescription>The server accepts this definition{validation.warnings.length > 0 ? ', with the warnings above' : ''}. Nothing was saved yet.</AlertDescription>
        </Alert>
      ) : null}
      {admin ? (
        <div className="oas:flex oas:flex-wrap oas:gap-2">
          <Button
            variant="outline"
            loading={validate.isPending}
            onClick={() => {
              save.reset();
              validate.mutate({ yaml: text }, { onSuccess: setValidation });
            }}
          >
            Validate
          </Button>
          <Button
            disabled={!dirty}
            loading={save.isPending}
            onClick={() =>
              save.mutate(
                { id: workflow.id, yaml: text, base_version: workflow.version },
                {
                  onSuccess: (saved) => {
                    setDraft(undefined);
                    setValidation(undefined);
                    onSaved(saved);
                  },
                },
              )
            }
          >
            Save as a new version
          </Button>
          {dirty ? (
            <Button variant="ghost" onClick={() => edit(exported.data ?? '')}>
              Discard my changes
            </Button>
          ) : null}
        </div>
      ) : null}
      <BackendErrorAlert title="Could not check the definition" error={validate.error} />
    </div>
  );
}

/**
 * The definition as YAML. The text and the version it was read at stay together: saving sends that
 * version as `base_version`, so a version someone else saved meanwhile is a conflict that keeps
 * this text, never a silent overwrite. A newer version does not replace text being edited.
 */
export function DefinitionEditor({ workflow, admin, onDirty }: { workflow: Workflow; admin: boolean; onDirty: (dirty: boolean) => void }) {
  const [dirty, setDirty] = useState(false);
  const [notes, setNotes] = useState<string[]>([]);
  const latest = useWorkflow(workflow.id);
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
          <CircleAlertIcon aria-hidden />
          <AlertTitle>A newer version exists</AlertTitle>
          <AlertDescription>
            Version {workflow.version} was saved after the one you are editing (version {base.version}). Saving now is refused; copy what you need, then load the newer version.
            <div className="oas:mt-2">
              <Button variant="outline" size="sm" onClick={() => adopt()}>
                Load version {workflow.version} and drop my text
              </Button>
            </div>
          </AlertDescription>
        </Alert>
      ) : null}
      <EditorBody
        // A new base is a new text: the old draft belongs to the old version.
        key={base.version}
        workflow={base}
        admin={admin}
        onDirty={report}
        initialWarnings={notes}
        onSaved={(saved) => {
          setNotes(saved.warnings);
          adopt(saved);
        }}
        onLoadLatest={async () => {
          const fresh = await latest.refetch();
          if (fresh.data) {
            setDirty(false);
            adopt(fresh.data);
          }
        }}
      />
    </div>
  );
}
