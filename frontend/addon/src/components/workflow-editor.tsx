import { Alert, AlertDescription, AlertTitle, Button, Skeleton, Tabs, TabsList, TabsTrigger, Textarea } from '@oakestra/ui';
import { CircleAlertIcon, CircleCheckIcon, PlayIcon, SparklesIcon } from 'lucide-react';
import { type ComponentProps, lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';

import {
  errorText,
  type Problem,
  useSaveWorkflow,
  useValidateWorkflow,
  useWorkflow,
  useWorkflowCatalog,
  useRun,
  useRuns,
  useWorkflowExport,
  type Validation,
  type Workflow,
  type WorkflowSaved,
} from '../api';
import type { WorkflowDefinition } from '../api/types';
import { AssistantView } from '../assistant/assistant-view';
import { useAssistant } from '../assistant/use-assistant';
import { useDraft } from '../designer/draft';
import { newestDoneRun, samplesOfRun } from '../designer/samples';
import { Tool } from '../designer/toolbar';
import { useBaseline } from '../workflows/baseline';
import { BackendErrorAlert } from './backend-error';
import { ProblemList, problemsOf } from './problem-list';

// React Flow is most of the weight of the designer, so the other tabs and pages never load it.
const Designer = lazy(() => import('../designer/designer'));

/**
 * The designer with values from the workflow's newest finished run beside its fields. Mounted only
 * while the designer shows, so nothing is fetched for the YAML view or another tab; a failed or slow
 * answer only means no samples, never a blocked editor.
 */
function SampledDesigner({ workflowId, ...props }: { workflowId: string } & Omit<ComponentProps<typeof Designer>, 'samples'>) {
  const runs = useRuns({ workflowId, state: 'done' });
  const newest = newestDoneRun(runs.data);
  const detail = useRun(newest?.id);
  const samples = useMemo(() => (detail.data && detail.data.id === newest?.id ? samplesOfRun(detail.data) : undefined), [detail.data, newest?.id]);
  return <Designer {...props} samples={samples} />;
}

const isConflict = (error: unknown) => (error as { status?: number } | null)?.status === 409;

type View = 'designer' | 'yaml' | 'assistant';

/** How long the designer waits after an edit before it asks the server what it thinks. */
const CHECK_DELAY_MS = 700;

function EditorBody({
  workflow,
  admin,
  visible,
  view,
  onView,
  onDirty,
  onLoadLatest,
  onSaved,
  onRun,
  initialWarnings,
}: {
  /** The version this text was read at; saving is only allowed on top of it. */
  workflow: Workflow;
  admin: boolean;
  /** React Flow needs a box with a size, so the canvas is only mounted while the tab shows. */
  visible: boolean;
  /** Kept by the parent, so loading a newer version does not throw the user back to the other view. */
  view: View;
  onView: (view: View) => void;
  onDirty: (dirty: boolean) => void;
  onLoadLatest: () => Promise<void>;
  onSaved: (saved: WorkflowSaved) => void;
  /** Opens the page's Run now dialog. Left out where a run cannot be started. */
  onRun?: () => void;
  initialWarnings: string[];
}) {
  const exported = useWorkflowExport(workflow.id, workflow.version);
  const catalog = useWorkflowCatalog();
  const validate = useValidateWorkflow();
  const check = useValidateWorkflow();
  const save = useSaveWorkflow();
  const draft = useDraft(workflow.definition, exported.data);
  // Held here, above the views, so the conversation outlives a switch to another one.
  const assistant = useAssistant();
  // Counts every change of the draft, so an answer that was asked for an older draft can be told from a current one.
  const rev = useRef(0);
  const act = {
    setDefinition: (next: WorkflowDefinition, key?: string) => {
      rev.current++;
      draft.setDefinition(next, key);
    },
    setYaml: (text: string) => {
      rev.current++;
      draft.setYaml(text);
    },
    undo: () => {
      rev.current++;
      draft.undo();
    },
    redo: () => {
      rev.current++;
      draft.redo();
    },
    discard: () => {
      rev.current++;
      draft.discard();
    },
  };
  const [validation, setValidation] = useState<Validation>();
  const [lastChecked, setChecked] = useState<Validation>();
  const [notice, setNotice] = useState<string>();
  const [warnings, setWarnings] = useState<string[]>(initialWarnings);
  const [loading, setLoading] = useState(false);
  const [switching, setSwitching] = useState(false);
  const { dirty } = draft;
  useEffect(() => onDirty(dirty), [dirty, onDirty]);

  // An answer about edits that were undone or left for the YAML view says nothing about what is shown.
  const checked = admin && view === 'designer' && draft.source === 'definition' ? lastChecked : undefined;
  const conflict = isConflict(save.error);
  const problems: Problem[] = save.error ? problemsOf(save.error) : (validation?.problems ?? checked?.problems ?? []);
  const shownWarnings = save.error ? [] : (validation ?? checked)?.warnings ?? warnings;

  const stale = () => {
    setValidation(undefined);
    setWarnings([]);
    setNotice(undefined);
    save.reset();
  };

  // The designer asks the server after a pause, and a slow answer for an older edit is ignored.
  const latest = useRef(0);
  const definition = draft.definition;
  const designerEdits = draft.source === 'definition';
  useEffect(() => {
    const mine = ++latest.current;
    if (!admin || view !== 'designer' || !designerEdits) return;
    const timer = setTimeout(() => {
      check.mutateAsync({ definition }).then(
        (result) => mine === latest.current && setChecked(result),
        () => undefined,
      );
    }, CHECK_DELAY_MS);
    return () => clearTimeout(timer);
    // `check` is a new object every render; only the edits and the view start a check.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [admin, view, designerEdits, definition]);

  const switchTo = async (next: View) => {
    if (next === view || switching) return;
    setNotice(undefined);
    const asked = rev.current;
    // Edits made while the server answers would be lost by adopting its answer, so the answer is dropped instead.
    const moved = () => {
      if (rev.current === asked) return false;
      setNotice('The draft changed while the server was answering, so the view was not switched. Switch again to use your latest edits.');
      return true;
    };
    if (next === 'yaml' && draft.source === 'definition') {
      setSwitching(true);
      try {
        const result = await validate.mutateAsync({ definition: draft.definition });
        if (moved()) return;
        if (result.yaml === undefined) {
          setValidation(result);
          setNotice('The server could not write this definition as YAML, so the view was not switched. Your edits are still in the designer.');
          return;
        }
        draft.adoptYaml(result.yaml);
      } catch {
        setNotice('The server could not be asked to write this as YAML, so the view was not switched. Your edits are still in the designer.');
        return;
      } finally {
        setSwitching(false);
      }
    }
    if ((next === 'designer' || next === 'assistant') && draft.source === 'yaml') {
      setSwitching(true);
      try {
        const result = await validate.mutateAsync({ yaml: draft.yaml });
        if (moved()) return;
        if (result.definition === undefined) {
          setValidation(result);
          setNotice('The YAML cannot be read yet, so the designer cannot show it. Fix the problems below, then switch.');
          return;
        }
        draft.adoptDefinition(result.definition);
        setValidation(undefined);
      } catch {
        setNotice('The server could not be asked to read this YAML, so the view was not switched. Your text is still here.');
        return;
      } finally {
        setSwitching(false);
      }
    }
    onView(next);
  };

  const body = () => (view === 'yaml' ? { yaml: draft.yaml } : { definition: draft.definition });

  // The same buttons sit above the canvas in the designer and under the text in the YAML view.
  const size = view === 'designer' ? 'sm' : 'default';
  const buttons = admin ? (
    <>
      <Button
        variant="outline"
        size={size}
        loading={validate.isPending && !switching}
        onClick={() => {
          save.reset();
          const asked = rev.current;
          validate.mutate(body(), { onSuccess: (result) => asked === rev.current && setValidation(result) });
        }}
      >
        Validate
      </Button>
      <Button
        size={size}
        disabled={!dirty}
        loading={save.isPending}
        onClick={() =>
          save.mutate(
            { id: workflow.id, ...(draft.source === 'yaml' ? { yaml: draft.yaml } : { definition: draft.definition }), base_version: workflow.version },
            {
              onSuccess: (saved) => {
                act.discard();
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
        <Button
          variant="ghost"
          size={size}
          onClick={() => {
            act.discard();
            stale();
          }}
        >
          Discard my changes
        </Button>
      ) : null}
    </>
  ) : null;

  if (view === 'yaml' && exported.isPending) return <Skeleton className="oas:h-96 oas:w-full" />;
  if (exported.isError && view === 'yaml') return <BackendErrorAlert title="Could not load the definition" error={exported.error} />;

  return (
    <div className="oas:space-y-4">
      <div className="oas:flex oas:flex-wrap oas:items-center oas:justify-between oas:gap-2">
        <p className="oas:text-sm oas:text-muted-foreground">
          This is version {workflow.version} as the server keeps it. Comments and formatting are not kept: a saved definition is written out again in the server&apos;s own layout.
        </p>
        <Tabs value={view} onValueChange={(v) => void switchTo(v as View)}>
          <TabsList aria-label="Editor view">
            <TabsTrigger value="designer" disabled={switching}>
              Designer
            </TabsTrigger>
            <TabsTrigger value="yaml" disabled={switching}>
              YAML
            </TabsTrigger>
            {admin ? (
              <TabsTrigger value="assistant" disabled={switching}>
                <SparklesIcon aria-hidden /> Assistant
              </TabsTrigger>
            ) : null}
          </TabsList>
        </Tabs>
      </div>
      {notice ? (
        <Alert variant="warning">
          <CircleAlertIcon aria-hidden />
          <AlertDescription>{notice}</AlertDescription>
        </Alert>
      ) : null}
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
      {view === 'yaml' ? (
        <>
          <Textarea
            aria-label="Workflow definition (YAML)"
            value={draft.yaml}
            onChange={(e) => {
              act.setYaml(e.target.value);
              stale();
            }}
            readOnly={!admin || switching}
            rows={28}
            spellCheck={false}
            autoCapitalize="off"
            autoComplete="off"
            className="oas:min-h-96 oas:font-mono oas:text-xs"
          />
          <ProblemList problems={problems} warnings={shownWarnings} />
        </>
      ) : view === 'assistant' ? (
        visible && catalog.data ? (
          <AssistantView
            assistant={assistant}
            draft={draft.definition}
            catalog={catalog.data}
            onUse={(proposal) => {
              act.setDefinition(proposal);
              stale();
              assistant.clearProposal();
              onView('designer');
            }}
          />
        ) : catalog.isError ? (
          <BackendErrorAlert title="Could not load the list of blocks" error={catalog.error} />
        ) : (
          <Skeleton className="oas:h-[42rem] oas:w-full" />
        )
      ) : visible ? (
        catalog.isError ? (
          <BackendErrorAlert title="Could not load the list of blocks" error={catalog.error} />
        ) : catalog.data ? (
          <Suspense fallback={<Skeleton className="oas:h-[42rem] oas:w-full" />}>
            <SampledDesigner
              workflowId={workflow.id}
              definition={draft.definition}
              catalog={catalog.data}
              problems={problems}
              readOnly={!admin || switching}
              actions={buttons}
              tools={
                onRun ? (
                  <Tool
                    label="Test run"
                    onClick={() => {
                      // A run pins a saved version, so one started now would not show these edits.
                      if (dirty) setNotice('Save your changes first: a run uses the saved version, not what is on the canvas.');
                      else onRun();
                    }}
                  >
                    <PlayIcon aria-hidden />
                  </Tool>
                ) : undefined
              }
              canUndo={draft.canUndo}
              canRedo={draft.canRedo}
              onUndo={act.undo}
              onRedo={act.redo}
              onChange={(next, key) => {
                act.setDefinition(next, key);
                stale();
              }}
            />
          </Suspense>
        ) : (
          <Skeleton className="oas:h-[42rem] oas:w-full" />
        )
      ) : null}
      {view === 'designer' ? <ProblemList problems={[]} warnings={shownWarnings} /> : null}
      {validation && problems.length === 0 && !save.error ? (
        <Alert variant="success">
          <CircleCheckIcon aria-hidden />
          <AlertTitle>No problems</AlertTitle>
          <AlertDescription>The server accepts this definition{validation.warnings.length > 0 ? ', with the warnings above' : ''}. Nothing was saved yet.</AlertDescription>
        </Alert>
      ) : null}
      {admin && view === 'yaml' ? <div className="oas:flex oas:flex-wrap oas:gap-2">{buttons}</div> : null}
      <BackendErrorAlert title="Could not check the definition" error={validate.error} />
    </div>
  );
}

/**
 * The definition, in a designer or as YAML over one draft. The draft and the version it was read at stay together: saving sends that
 * version as `base_version`, so a version someone else saved meanwhile is a conflict that keeps
 * this text, never a silent overwrite. A newer version does not replace text being edited.
 */
export function DefinitionEditor({ workflow, admin, visible = true, onDirty, onRun }: { workflow: Workflow; admin: boolean; visible?: boolean; onDirty: (dirty: boolean) => void; onRun?: () => void }) {
  const [dirty, setDirty] = useState(false);
  const [view, setView] = useState<View>('designer');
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
        visible={visible}
        view={view}
        onView={setView}
        onDirty={report}
        onRun={onRun}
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
