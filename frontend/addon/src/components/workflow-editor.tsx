import { Alert, AlertDescription, AlertTitle, Button, ConfirmDialog, DisabledReason, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, InlineCode, plural, Skeleton, Tabs, TabsList, TabsTrigger } from '@oakestra/ui';
import { ChevronDownIcon, CircleAlertIcon, CircleCheckIcon, Redo2Icon, SaveIcon, SparklesIcon, TriangleAlertIcon, Undo2Icon } from 'lucide-react';
import { type ComponentProps, lazy, type ReactNode, Suspense, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';

import {
  errorText,
  isConflict,
  type Problem,
  type TriggerInfo,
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
import { AssistantPanel } from '../assistant/assistant-panel';
import { type Changes, changesOf, changeSummary } from '../assistant/changes';
import { type Assistant, useAssistant } from '../assistant/use-assistant';
import { useDraft } from '../designer/draft';
import { placeProblem, whereText } from '../designer/problems';
import type { LiveState } from '../designer/live';
import { sampleRun, samplesOfRun } from '../designer/samples';
import { lookMemory, type LookMemory } from '../designer/viewport';
import { useBaseline } from '../workflows/baseline';
import { BackendErrorAlert } from './backend-error';
import { FrameGrid } from './editor-frame';
import { ProblemList, problemsOf } from './problem-list';
import { TriggerFacts } from './trigger-facts';
import { YamlEditor } from './yaml-editor';

// React Flow is most of the weight of the designer, so the other tabs and pages never load it.
const Designer = lazy(() => import('../designer/designer'));

/** The list is sorted by start time but we want the run that ended last, so fetch a few. */
const SAMPLE_RUNS = 20;

/**
 * The designer with values from the workflow's newest finished run beside its fields. Mounted only
 * while the canvas shows, so nothing is fetched for the YAML view or another tab; a failed or slow
 * answer only means no samples, never a blocked editor.
 */
function SampledDesigner({ workflowId, ...props }: { workflowId: string } & Omit<ComponentProps<typeof Designer>, 'samples'>) {
  // Filtered by state, because skipped runs alone can fill a page.
  const done = useRuns({ workflowId, state: 'done', limit: SAMPLE_RUNS }, { poll: false });
  const failed = useRuns({ workflowId, state: 'failed', limit: SAMPLE_RUNS }, { poll: false });
  const newest = done.data ? sampleRun([...done.data, ...(failed.data ?? [])]) : undefined;
  const detail = useRun(newest?.id);
  const samples = useMemo(() => (detail.data && detail.data.id === newest?.id ? samplesOfRun(detail.data) : undefined), [detail.data, newest?.id]);
  return <Designer {...props} samples={samples} />;
}

export type View = 'designer' | 'yaml' | 'assistant';

/** What a save or a check sends: the side of the draft that holds the edits. */
type DraftBody = { definition: WorkflowDefinition } | { yaml: string };

/** `off` is the person's choice to save the workflow without switching it on. */
interface SaveHow {
  off: boolean;
}

/** How long the designer waits after an edit before it asks the server what it thinks. */
const CHECK_DELAY_MS = 700;

interface EditorOptions {
  base: WorkflowDefinition;
  /** The base as the server writes it. A new workflow has none, and the first switch to YAML asks the server for it. */
  exported?: string;
  exportPending?: boolean;
  exportError?: unknown;
  admin: boolean;
  /** Kept by the caller, so loading a newer version does not throw the user back to another view. */
  view: View;
  onView: (view: View) => void;
  /** Saves the body; false when the caller refused before sending anything. A throw is shown as the save's error. */
  onSave: (body: DraftBody, how: SaveHow) => Promise<boolean>;
  /** Save stays off until something is edited, since saving the same text again would only add a version. */
  saveNeedsEdits?: boolean;
  /** A template's draft is checked before the first edit too, so what it still needs shows at once. */
  checkUnedited?: boolean;
  /** An empty draft needs no telling that it lacks a trigger and a step, unless someone tried to save it. */
  quietWhenEmpty?: boolean;
  initialWarnings?: string[];
  onDirty?: (dirty: boolean) => void;
  /** Held by a caller that outlives this editor (a save remounts a saved workflow's), so the conversation survives. */
  assistant?: Assistant;
  /** The canvas's view and selection, held by the caller like `assistant`. */
  memory?: LookMemory;
}

/**
 * The state of the workflow editor, over one draft for every view. The pages own it, so what only one
 * of them needs (a template's open choices, the page's title) reads the same draft.
 */
export function useWorkflowEditor({ base, exported, exportPending = false, exportError, admin, view, onView, onSave, saveNeedsEdits = false, checkUnedited = false, quietWhenEmpty = false, initialWarnings = [], onDirty, assistant: held, memory: heldMemory }: EditorOptions) {
  const catalog = useWorkflowCatalog();
  const validate = useValidateWorkflow();
  const check = useValidateWorkflow();
  // The server's YAML for the base of a draft that has no export.
  const [written, setWritten] = useState<string>();
  const draft = useDraft(base, exported ?? written);
  // Held here, above the views, so the conversation outlives a switch to another one.
  const own = useAssistant();
  const assistant = held ?? own;
  const [ownMemory] = useState(lookMemory);
  // What the assistant's proposal changed once it was used; kept until the draft is edited, since an edit can move every path.
  const [marks, setMarks] = useState<Changes>();
  // Counts every change of the draft, so an answer that was asked for an older draft can be told from a current one.
  const rev = useRef(0);
  const act = {
    setDefinition: (next: WorkflowDefinition, key?: string) => {
      rev.current++;
      setMarks(undefined);
      draft.setDefinition(next, key);
    },
    setYaml: (text: string) => {
      rev.current++;
      setMarks(undefined);
      draft.setYaml(text);
    },
    undo: () => {
      rev.current++;
      setMarks(undefined);
      draft.undo();
    },
    redo: () => {
      rev.current++;
      setMarks(undefined);
      draft.redo();
    },
    discard: () => {
      rev.current++;
      setMarks(undefined);
      draft.discard();
    },
  };
  const [validation, setValidation] = useState<Validation>();
  const [lastChecked, setChecked] = useState<Validation>();
  const [notice, setNotice] = useState<string>();
  const [warnings, setWarnings] = useState<string[]>(initialWarnings);
  const [switching, setSwitching] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>();
  // Counts the clicks on Save or Validate that found problems. Only those open the list and move the focus there.
  const [attention, setAttention] = useState(0);
  const { dirty } = draft;
  useEffect(() => onDirty?.(dirty), [dirty, onDirty]);

  const definition = draft.definition;
  const checkable = draft.source === 'definition' || (checkUnedited && draft.source === undefined);
  const empty = (definition.triggers ?? []).length === 0 && (definition.steps ?? []).length === 0;
  // An answer about edits that were undone or left for the YAML view says nothing about what is shown.
  const checked = admin && view !== 'yaml' && checkable && !(quietWhenEmpty && empty) ? lastChecked : undefined;
  const problems: Problem[] = saveError ? problemsOf(saveError) : (validation?.problems ?? checked?.problems ?? []);
  const count = plural(problems.length, 'problem');
  const problemsTitle = saveError ? `Not saved: ${count} to fix` : validation ? `Found ${count}` : count;
  const shownWarnings = saveError ? [] : ((validation ?? checked)?.warnings ?? warnings);

  const stale = () => {
    setValidation(undefined);
    setWarnings([]);
    setNotice(undefined);
    setSaveError(undefined);
  };
  /** An edit made through the editor's own controls. */
  const edit = (next: WorkflowDefinition, key?: string) => {
    act.setDefinition(next, key);
    stale();
  };

  // The canvas asks the server after a pause, and a slow answer for an older edit is ignored.
  const latest = useRef(0);
  useEffect(() => {
    const mine = ++latest.current;
    if (!admin || view === 'yaml' || !checkable) return;
    const timer = setTimeout(() => {
      check.mutateAsync({ definition }).then(
        (result) => mine === latest.current && setChecked(result),
        () => undefined,
      );
    }, CHECK_DELAY_MS);
    return () => clearTimeout(timer);
    // `check` is a new object every render; only the edits and the view start a check.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [admin, view, checkable, definition]);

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
    const unwritten = draft.source === undefined && exported === undefined && written === undefined && !exportPending;
    if (next === 'yaml' && ((draft.source === 'definition' && !draft.yamlCurrent) || unwritten)) {
      setSwitching(true);
      try {
        const result = await validate.mutateAsync({ definition: draft.definition });
        if (moved()) return;
        if (result.yaml === undefined) {
          setValidation(result);
          setNotice('The server could not write this workflow as YAML, so the view was not switched. Your changes are still on the canvas.');
          return;
        }
        if (draft.source === 'definition') draft.adoptYaml(result.yaml);
        else setWritten(result.yaml);
      } catch {
        setNotice('The server could not be asked to write this as YAML, so the view was not switched. Your changes are still on the canvas.');
        return;
      } finally {
        setSwitching(false);
      }
    }
    if (next !== 'yaml' && draft.source === 'yaml') {
      setSwitching(true);
      try {
        const result = await validate.mutateAsync({ yaml: draft.yaml });
        if (moved()) return;
        if (result.definition === undefined) {
          setValidation(result);
          setNotice('The YAML cannot be read yet, so the canvas cannot show it. Fix the problems beside the text, then switch.');
          return;
        }
        draft.adoptDefinition(result.definition);
        setValidation(undefined);
      } catch {
        setNotice('The server could not be asked to read this YAML, so the view was not switched. Your changes are still here.');
        return;
      } finally {
        setSwitching(false);
      }
    }
    onView(next);
  };

  const body = (): DraftBody => (draft.source === 'yaml' ? { yaml: draft.yaml } : { definition: draft.definition });

  const runValidate = () => {
    setSaveError(undefined);
    const asked = rev.current;
    validate.mutate(view === 'yaml' ? { yaml: draft.yaml } : { definition: draft.definition }, {
      onSuccess: (result) => {
        if (asked !== rev.current) return;
        setValidation(result);
        if (result.problems.length > 0) setAttention((n) => n + 1);
      },
    });
  };

  const runSave = async (how: SaveHow = { off: false }) => {
    setSaveError(undefined);
    setSaving(true);
    try {
      if (await onSave(body(), how)) {
        act.discard();
        setValidation(undefined);
      }
    } catch (error) {
      setSaveError(error);
      if (problemsOf(error).length > 0) setAttention((n) => n + 1);
    } finally {
      setSaving(false);
    }
  };

  const takeProposal = (proposal: WorkflowDefinition) => {
    const changes = changesOf(draft.definition, proposal);
    edit(proposal);
    // After `edit`, which clears the marks of an earlier proposal.
    setMarks(changes.marks.size > 0 || changes.removed.length > 0 ? changes : undefined);
    assistant.clearProposal();
    onView('designer');
  };

  return {
    admin,
    view,
    catalog,
    draft,
    act,
    edit,
    assistant,
    marks,
    dismissMarks: () => setMarks(undefined),
    takeProposal,
    stale,
    validate,
    validation,
    problems,
    problemsTitle,
    attention,
    memory: heldMemory ?? ownMemory,
    warnings: shownWarnings,
    notice,
    switching,
    switchTo,
    runValidate,
    saving,
    saveError,
    runSave,
    saveNeedsEdits,
    exportPending,
    exportError,
  };
}

type WorkflowEditor = ReturnType<typeof useWorkflowEditor>;

/** The side panel of the YAML view: what the last Validate or refused Save found. */
function CheckPanel({ problems, title, attention, action, warnings, clean }: { problems: Problem[]; title: string; attention: number; action?: ReactNode; warnings: string[]; clean: boolean }) {
  const heading = useId();
  const found = useRef<HTMLDivElement>(null);
  const focused = useRef(attention);
  useEffect(() => {
    if (focused.current === attention) return;
    focused.current = attention;
    found.current?.focus();
  }, [attention]);
  return (
    <div className="oas:min-h-0 oas:flex-1 oas:space-y-4 oas:overflow-auto oas:p-3 oas:text-sm">
      <h3 className="oas:text-sm oas:font-semibold">Check</h3>
      {problems.length > 0 ? (
        <div ref={found} role="group" aria-labelledby={heading} tabIndex={-1} className="oas:space-y-1.5 oas:rounded-sm oas:outline-none oas:focus-visible:ring-2 oas:focus-visible:ring-ring oas:focus-visible:ring-offset-4 oas:focus-visible:ring-offset-background">
          <h4 id={heading} className="oas:flex oas:items-center oas:gap-1.5 oas:font-medium oas:text-destructive">
            <CircleAlertIcon aria-hidden className="oas:size-4 oas:shrink-0" /> {title}
          </h4>
          <ul aria-label="Problems" className="oas:space-y-1.5">
            {problems.map((p, i) => (
              <li key={`${p.path}-${i}`}>
                <InlineCode>{p.path || 'workflow'}</InlineCode> {p.message}
              </li>
            ))}
          </ul>
          {action ? <div className="oas:pt-1.5">{action}</div> : null}
        </div>
      ) : clean ? (
        <p className="oas:flex oas:items-center oas:gap-1.5">
          <CircleCheckIcon aria-hidden className="oas:size-4 oas:text-success" /> No problems. Nothing was saved yet.
        </p>
      ) : warnings.length === 0 ? (
        <p className="oas:text-muted-foreground">Validate checks the text on the server without saving it.</p>
      ) : null}
      {warnings.length > 0 ? (
        <div className="oas:space-y-1.5">
          <h4 className="oas:flex oas:items-center oas:gap-1.5 oas:font-medium">
            <TriangleAlertIcon aria-hidden className="oas:size-4 oas:text-warning" /> {warnings.length === 1 ? 'Warning' : 'Warnings'}
          </h4>
          <ul aria-label="Warnings" className="oas:space-y-1.5">
            {warnings.map((w, i) => (
              <li key={`${w}-${i}`}>{w}</li>
            ))}
          </ul>
        </div>
      ) : null}
      <p className="oas:text-muted-foreground">Comments and formatting are not kept: a saved workflow is written out again in the server's own layout.</p>
    </div>
  );
}

const marksText = (changes: Changes) => `${changeSummary(changes)} by the assistant`;

const PROPOSAL_PENDING = 'The canvas shows the assistant\'s proposal. Use it or discard it first.';

/**
 * The workflow editor, the same for a saved workflow and a new one: one row of controls, then
 * every notice right under the buttons that cause them, then the canvas or the
 * text beside its panel. The boxes take the height that is left, so a notice makes them shorter instead of
 * pushing anything below the fold, and a switch of view changes what is inside the boxes and never where they are.
 */
export function EditorFrame({
  editor,
  saveLabel,
  visible = true,
  workflowId,
  notices,
  onLoadLatest,
  live,
  triggerExtra,
  saveBlocked,
  saveOff,
}: {
  editor: WorkflowEditor;
  saveLabel: string;
  /**
   * Offers to save the workflow switched off, where Save would switch it on. `helps` picks the problems of a
   * refused save that this avoids; the offer then also shows below them.
   */
  saveOff?: { label: string; description: string; helps: (problem: Problem) => boolean };
  /** Why the page cannot save this draft at all (a newer version exists); the page explains it in its notices. */
  saveBlocked?: string;
  /** React Flow needs a box with a size, so the canvas is only mounted while the editor shows. */
  visible?: boolean;
  /** A saved workflow's id, for the samples of its newest run. */
  workflowId?: string;
  /** What the page has to say about the editor, shown with the editor's own notices. */
  notices?: ReactNode;
  /** Offered when a save found a newer version; only a saved workflow has one. */
  onLoadLatest?: () => Promise<void>;
  /** What the server knows of a saved workflow, so its triggers can say whether they are live. */
  live?: LiveState;
  triggerExtra?: ComponentProps<typeof Designer>['triggerExtra'];
}) {
  const { admin, view, catalog, draft, act, assistant, problems, warnings, validation, saveError, switching } = editor;
  const [loading, setLoading] = useState(false);
  const [discarding, setDiscarding] = useState(false);
  const [shown, setShown] = useState<string>();
  const frame = useRef<HTMLDivElement>(null);
  const proposal = view === 'assistant' ? assistant.proposal : undefined;
  const changes = useMemo(() => (assistant.proposal ? changesOf(draft.definition, assistant.proposal.definition) : undefined), [assistant.proposal, draft.definition]);
  const conflict = isConflict(saveError) && onLoadLatest !== undefined && saveBlocked === undefined;
  const clean = validation !== undefined && problems.length === 0 && !saveError;
  const history = view !== 'yaml' && !proposal && admin;
  const saveReason = proposal ? PROPOSAL_PENDING : saveBlocked ?? (editor.saveNeedsEdits && !draft.dirty ? 'Nothing is changed yet.' : undefined);

  const saveSwitchedOff = () => void editor.runSave({ off: true });
  const wayOut =
    saveOff && saveError !== undefined && problems.some(saveOff.helps) ? (
      <Button type="button" variant="outline" size="sm" loading={editor.saving} onClick={saveSwitchedOff}>
        {saveOff.label}
      </Button>
    ) : undefined;

  // "Use this" moves to the designer; its region takes the focus, so the shortcuts work at once and the marks are next.
  const focusDesigner = useRef(false);
  useEffect(() => {
    if (view !== 'designer' || !focusDesigner.current) return;
    focusDesigner.current = false;
    const timer = setTimeout(() => frame.current?.querySelector<HTMLElement>('[role="region"][aria-label="Workflow designer"]')?.focus());
    return () => clearTimeout(timer);
  }, [view]);

  const box = (content: ReactNode, side = 'Details') => <FrameGrid main={content} side={null} sideLabel={side} />;
  const skeleton = box(<Skeleton className="oas:size-full oas:rounded-none" />);

  let main: ReactNode;
  if (view === 'yaml') {
    main = (
      <FrameGrid
        main={
          editor.exportPending && !draft.dirty ? (
            <Skeleton className="oas:size-full oas:rounded-none" />
          ) : editor.exportError !== undefined && !draft.dirty ? (
            <div className="oas:p-3">
              <BackendErrorAlert title="Could not load the workflow as YAML" error={editor.exportError} />
            </div>
          ) : (
            <YamlEditor
              label="Workflow definition (YAML)"
              value={draft.yaml}
              onChange={(text) => {
                act.setYaml(text);
                editor.stale();
              }}
              readOnly={!admin || switching}
              className="oas:size-full oas:min-h-0"
            />
          )
        }
        sideLabel="Check"
        side={<CheckPanel problems={problems} title={editor.problemsTitle} attention={editor.attention} action={wayOut} warnings={warnings} clean={clean} />}
        narrowSide={problems.length === 0 && warnings.length === 0}
      />
    );
  } else if (!visible) {
    main = skeleton;
  } else if (catalog.isError) {
    main = box(
      <div className="oas:p-3">
        <BackendErrorAlert title="Could not load the list of blocks" error={catalog.error} />
      </div>,
    );
  } else if (!catalog.data) {
    main = skeleton;
  } else {
    const props: ComponentProps<typeof Designer> = {
      definition: proposal?.definition ?? draft.definition,
      catalog: catalog.data,
      problems: proposal ? proposal.problems : problems,
      problemsTitle: proposal ? undefined : editor.problemsTitle,
      attention: editor.attention,
      problemsAction: proposal ? undefined : wayOut,
      memory: editor.memory,
      readOnly: !admin || switching || editor.saving,
      onUndo: () => history && act.undo(),
      onRedo: () => history && act.redo(),
      onChange: editor.edit,
      marks: view === 'assistant' ? changes?.marks : editor.marks?.marks,
      marksNote: editor.marks ? { text: marksText(editor.marks), onDismiss: editor.dismissMarks } : undefined,
      // Only the designer proper shows the live state; the assistant's preview is of a proposal, not of what is saved.
      live: view === 'designer' ? live : undefined,
      triggerExtra,
      review:
        view === 'assistant'
          ? {
              label: 'Assistant',
              selected: shown,
              onSelect: setShown,
              panel: (
                <AssistantPanel
                  assistant={assistant}
                  draft={draft.definition}
                  changes={changes}
                  onShow={setShown}
                  onUse={(definition) => {
                    focusDesigner.current = true;
                    setShown(undefined);
                    editor.takeProposal(definition);
                  }}
                />
              ),
            }
          : undefined,
    };
    main = (
      <Suspense fallback={view === 'assistant' ? box(<Skeleton className="oas:size-full oas:rounded-none" />, 'Assistant') : skeleton}>
        {workflowId ? <SampledDesigner workflowId={workflowId} {...props} /> : <Designer {...props} />}
      </Suspense>
    );
  }

  return (
    <div ref={frame} className="oas:flex oas:min-h-0 oas:flex-1 oas:flex-col oas:gap-3">
      <div className="oas:flex oas:shrink-0 oas:flex-wrap oas:items-center oas:gap-x-3 oas:gap-y-2">
        <div role="group" aria-label="History" className="oas:flex oas:items-center oas:gap-1.5">
          <Button type="button" variant="outline" size="sm" disabled={!history || !draft.canUndo} onClick={act.undo} aria-keyshortcuts="Control+Z Meta+Z">
            <Undo2Icon aria-hidden /> Undo
          </Button>
          <Button type="button" variant="outline" size="sm" disabled={!history || !draft.canRedo} onClick={act.redo} aria-keyshortcuts="Control+Y Meta+Shift+Z">
            <Redo2Icon aria-hidden /> Redo
          </Button>
        </div>
        <Tabs value={view} onValueChange={(v) => void editor.switchTo(v as View)}>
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
        {admin ? (
          <div className="oas:ml-auto oas:flex oas:items-center oas:gap-2">
            <DisabledReason reason={proposal ? PROPOSAL_PENDING : undefined}>
              <Button type="button" variant="outline" size="sm" disabled={proposal !== undefined} loading={editor.validate.isPending && !switching} onClick={editor.runValidate}>
                Validate
              </Button>
            </DisabledReason>
            <DisabledReason reason={saveReason}>
              <span className="oas:inline-flex">
                {/* Inline, because a class of ours has the same specificity as the kit's rounding. */}
                <Button type="button" size="sm" disabled={saveReason !== undefined} loading={editor.saving} onClick={() => void editor.runSave()} style={saveOff ? { borderTopRightRadius: 0, borderBottomRightRadius: 0 } : undefined}>
                  <SaveIcon aria-hidden /> {saveLabel}
                </Button>
                {saveOff ? (
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <Button type="button" size="icon-sm" aria-label="More ways to save" disabled={saveReason !== undefined || editor.saving} style={{ borderTopLeftRadius: 0, borderBottomLeftRadius: 0, marginLeft: 1 }}>
                        <ChevronDownIcon aria-hidden />
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem onSelect={saveSwitchedOff}>
                        <span>
                          <span className="oas:block">{saveOff.label}</span>
                          <span className="oas:block oas:text-xs oas:text-muted-foreground">{saveOff.description}</span>
                        </span>
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                ) : null}
              </span>
            </DisabledReason>
            <Button type="button" variant="ghost" size="sm" disabled={!draft.dirty} onClick={() => setDiscarding(true)}>
              Discard changes
            </Button>
          </div>
        ) : null}
      </div>
      <ConfirmDialog
        open={discarding}
        onOpenChange={setDiscarding}
        title="Discard your changes?"
        description="The draft goes back to what was loaded, and undo cannot bring the changes back."
        confirmLabel="Discard"
        cancelLabel="Keep editing"
        destructive
        onConfirm={() => {
          act.discard();
          editor.stale();
          setDiscarding(false);
        }}
      />
      {/* Capped, so a long list of problems cannot take the canvas; beyond it the stack scrolls. */}
      <div className="oas:max-h-[min(14rem,30dvh)] oas:shrink-0 oas:space-y-2 oas:overflow-auto oas:empty:hidden">
        {editor.notice ? (
          <Alert variant="warning">
            <CircleAlertIcon aria-hidden />
            <AlertDescription>{editor.notice}</AlertDescription>
          </Alert>
        ) : null}
        {notices}
        {conflict ? (
          <Alert variant="warning">
            <CircleAlertIcon aria-hidden />
            <AlertTitle>Someone saved a newer version</AlertTitle>
            <AlertDescription>
              <p>{errorText(saveError)} Your changes are still here.</p>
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
                  Load the newer version and discard your changes
                </Button>
              </div>
            </AlertDescription>
          </Alert>
        ) : saveError && problemsOf(saveError).length === 0 ? (
          <BackendErrorAlert title="Could not save the workflow" error={saveError} />
        ) : null}
        {view !== 'yaml' ? (
          <>
            {/* The canvas places the draft's problems on its nodes; one about a draft it does not show is listed here. */}
            <ProblemList
              problems={proposal ? (validation?.problems ?? []) : []}
              warnings={warnings}
              title="The draft has problems"
              where={catalog.data ? (p) => whereText(draft.definition, catalog.data, placeProblem(draft.definition, p)) : undefined}
            />
            {clean ? (
              <Alert variant="success">
                <CircleCheckIcon aria-hidden />
                <AlertTitle>No problems</AlertTitle>
                <AlertDescription>The server accepts this draft{warnings.length > 0 ? ', with the warnings above' : ''}. Nothing was saved yet.</AlertDescription>
              </Alert>
            ) : null}
          </>
        ) : null}
        {/* A failed switch already says so in its notice. */}
        {editor.notice ? null : <BackendErrorAlert title="Could not check the workflow" error={editor.validate.error} />}
      </div>
      {main}
    </div>
  );
}

/**
 * A saved workflow's editor. The draft and the version it was read at stay together: saving sends that
 * version as `base_version`, so a version someone else saved meanwhile is a conflict that keeps this
 * text, never a silent overwrite.
 */
function EditorBody({
  workflow,
  admin,
  visible,
  view,
  onView,
  onDirty,
  onLoadLatest,
  onSaved,
  initialWarnings,
  notices,
  latest,
  assistant,
  memory,
  saveBlocked,
}: {
  /** The version this text was read at; saving is only allowed on top of it. */
  workflow: Workflow;
  /** The workflow as the server has it now: it may be on or off since, or have a secret set since, while this text was being edited. */
  latest: Workflow;
  admin: boolean;
  visible: boolean;
  view: View;
  onView: (view: View) => void;
  onDirty: (dirty: boolean) => void;
  onLoadLatest: () => Promise<void>;
  onSaved: (saved: WorkflowSaved) => void;
  initialWarnings: string[];
  notices?: ReactNode;
  assistant: Assistant;
  memory: LookMemory;
  saveBlocked?: string;
}) {
  useState(() => memory.open(workflow.version));
  const exported = useWorkflowExport(workflow.id, workflow.version);
  const save = useSaveWorkflow();
  const editor = useWorkflowEditor({
    base: workflow.definition,
    exported: exported.data,
    exportPending: exported.isPending,
    exportError: exported.isError ? exported.error : undefined,
    admin,
    view,
    onView,
    onDirty,
    initialWarnings,
    assistant,
    memory,
    saveNeedsEdits: true,
    // The server says what it warns about only when asked, so the saved version is checked once on load.
    checkUnedited: true,
    onSave: async (body) => {
      onSaved(await save.mutateAsync({ id: workflow.id, ...body, base_version: workflow.version }));
      return true;
    },
  });
  // A trigger's address and secret belong to the version it was saved in, so a newer version's facts do not describe this text.
  const facts = latest.version === workflow.version ? latest : workflow;
  const live = useMemo(() => ({ enabled: latest.enabled, triggers: facts.triggers ?? [] }), [latest.enabled, facts.triggers]);
  const triggerExtra = useCallback((info: TriggerInfo) => <TriggerFacts workflow={facts} trigger={info} admin={admin} />, [facts, admin]);
  return (
    <EditorFrame
      editor={editor}
      visible={visible}
      workflowId={workflow.id}
      live={live}
      triggerExtra={triggerExtra}
      saveLabel="Save as a new version"
      saveBlocked={saveBlocked}
      notices={notices}
      onLoadLatest={onLoadLatest}
    />
  );
}

/**
 * The definition of a saved workflow. A newer version does not replace text being edited: the editor
 * says one exists and offers to load it.
 */
export function DefinitionEditor({ workflow, admin, visible = true, onDirty }: { workflow: Workflow; admin: boolean; visible?: boolean; onDirty: (dirty: boolean) => void }) {
  const [dirty, setDirty] = useState(false);
  const [view, setView] = useState<View>('designer');
  const [notes, setNotes] = useState<string[]>([]);
  const latest = useWorkflow(workflow.id);
  const { base, stale, adopt } = useBaseline(workflow, dirty);
  // Above the editor, which a save remounts, so the conversation is still there after it.
  const assistant = useAssistant();
  const [memory] = useState(lookMemory);
  const report = useCallback(
    (next: boolean) => {
      setDirty(next);
      onDirty(next);
    },
    [onDirty],
  );
  return (
    <EditorBody
      // A new base is a new text: the old draft belongs to the old version.
      key={base.version}
      workflow={base}
      latest={workflow}
      admin={admin}
      visible={visible}
      view={view}
      onView={setView}
      onDirty={report}
      initialWarnings={notes}
      assistant={assistant}
      memory={memory}
      saveBlocked={stale ? `Version ${workflow.version} was saved after the one you are editing.` : undefined}
      onSaved={(saved) => {
        setNotes(saved.warnings);
        memory.carryTo(saved.version);
        adopt(saved);
      }}
      onLoadLatest={async () => {
        const fresh = await latest.refetch();
        if (fresh.data) {
          setDirty(false);
          adopt(fresh.data);
        }
      }}
      notices={
        stale ? (
          <Alert variant="warning">
            <CircleAlertIcon aria-hidden />
            <AlertTitle>A newer version exists</AlertTitle>
            <AlertDescription>
              Version {workflow.version} was saved after the one you are editing (version {base.version}), so this draft cannot be saved. Copy what you want to keep, then load the newer version.
              <div className="oas:mt-2">
                <Button variant="outline" size="sm" onClick={() => adopt()}>
                  Load version {workflow.version} and discard your changes
                </Button>
              </div>
            </AlertDescription>
          </Alert>
        ) : null
      }
    />
  );
}
