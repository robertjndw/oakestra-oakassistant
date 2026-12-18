import { Button, Dialog, DialogContent, DialogDescription, DialogTitle, Skeleton } from '@oakestra/ui';
import { CircleDotIcon, ContainerIcon, FolderGit2Icon, LayoutGridIcon, type LucideIcon, PenLineIcon, SendIcon, ShapesIcon, SparklesIcon, SquareDashedIcon } from 'lucide-react';
import { type KeyboardEvent, type ReactNode, type RefObject, useEffect, useId, useRef, useState } from 'react';

import { useWorkflowCatalog, useWorkflowTemplates, type Catalog, type WorkflowTemplate } from '../api';
import { catalogTriggers, eventOf, isFilter, matches, matchWords, runsInContainer, stepType, titleOf, triggerTitle } from '../designer/catalog';
import { NamedIcon } from '../designer/icons';
import { listSteps, repositoryOf, stepKind } from '../designer/model';
import { plural } from '../lib';
import { modeOf } from '../workflows/mode';
import { kindsOf, needKey, needsOf } from '../workflows/needs';
import { readSettings } from '../workflows/settings';
import { listensToRepositories } from '../workflows/templates';
import { BackendErrorAlert } from './backend-error';
import { IconTile, KeyHint, PickerRail, PickerSearch, type RailGroup } from './picker-parts';

/** What `workflows/new?template=` says for a workflow that starts empty. */
export const BLANK_TEMPLATE = 'blank';

/** Not a template: the choice to open a blank draft in the assistant. */
export const ASSISTANT_CHOICE = 'assistant';

/** Where a choice of the dialog leads, below the addon's `workflows/new`. */
export const newWorkflowQuery = (choice: string) => (choice === ASSISTANT_CHOICE ? `template=${BLANK_TEMPLATE}&view=assistant` : `template=${encodeURIComponent(choice)}`);

const OTHER = 'Other';
// The domains people look for first; anything else follows alphabetically and "Other" is last.
const CATEGORY_ORDER = ['Code', 'Issues', 'Messages and alerts'];

/** Templates by category in the order the dialog shows them. */
export function templateTabs(templates: readonly WorkflowTemplate[]): [string, WorkflowTemplate[]][] {
  const groups = new Map<string, WorkflowTemplate[]>();
  for (const t of templates) {
    const c = t.category?.trim() || OTHER;
    groups.set(c, [...(groups.get(c) ?? []), t]);
  }
  const rank = (c: string) => (c === OTHER ? CATEGORY_ORDER.length + 1 : CATEGORY_ORDER.includes(c) ? CATEGORY_ORDER.indexOf(c) : CATEGORY_ORDER.length);
  return [...groups].sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b));
}

const ALL = 'all';
const START = 'Start from scratch';
const CONTAINER = 'Runs in a container';
const CATEGORY_ICONS: Record<string, LucideIcon> = { Code: FolderGit2Icon, Issues: CircleDotIcon, 'Messages and alerts': SendIcon };
/** The steps the details list before it sums up the rest, so a long template does not push the other facts out of sight. */
const STEP_LINES = 10;

interface Choice {
  id: string;
  name: string;
  description: string;
  /** The section it is listed under: its template category, or the start choices'. */
  section: string;
  icon: ReactNode;
  tags: string[];
  keywords: string[];
  template?: WorkflowTemplate;
}

const ITEMLESS_WORDS: Record<string, string> = { 'webhook.received': 'Webhook', 'schedule.due': 'Schedule', 'manual.started': 'Manual' };

/** What starts a template, in a word per kind of trigger, for the row's tag. Needs no catalog. */
function startWord(template: WorkflowTemplate, catalog: Catalog | undefined): string | undefined {
  const words = (template.definition.triggers ?? []).map((t) => (repositoryOf(t) ? 'Repository' : (ITEMLESS_WORDS[t.event ?? ''] ?? (catalog ? triggerTitle(catalog, t) : 'Trigger'))));
  const unique = [...new Set(words)];
  return unique.length > 0 ? unique.join(', ') : undefined;
}

/**
 * The icon of a template: its main agent step says best what it is about (review, triage, a fix), then a
 * trigger without an item (a webhook, a schedule), then its first step. The generic agent is skipped,
 * since every custom template has one and the icon would tell them apart by nothing.
 */
function iconOf(template: WorkflowTemplate, catalog: Catalog | undefined): string {
  if (!catalog) return 'workflow';
  const types = listSteps(template.definition).flatMap(({ step }) => stepType(catalog, step) ?? []);
  const main = types.find((t) => t.kind === 'agent' && t.id !== 'agent');
  if (main?.icon) return main.icon;
  const itemless = (template.definition.triggers ?? []).find((t) => !repositoryOf(t));
  return eventOf(catalog, itemless?.event)?.icon ?? types[0]?.icon ?? 'workflow';
}

/**
 * The steps worth naming, in document order: plain ends are left out, since they only say where a run stops and a
 * long template has many, which would bury what it does. Filters and containers stay, they explain the shape.
 */
const namedSteps = (template: WorkflowTemplate) => listSteps(template.definition).filter(({ step }) => stepKind(step) !== 'end' || isFilter(step));

/** The steps that do something, for the row's count. */
const workCount = (template: WorkflowTemplate) => listSteps(template.definition).filter(({ step }) => step.uses).length;

function templateChoice(template: WorkflowTemplate, catalog: Catalog | undefined): Choice {
  const steps = listSteps(template.definition);
  const start = startWord(template, catalog);
  return {
    id: template.id,
    name: template.name,
    description: template.description,
    section: template.category?.trim() || OTHER,
    icon: <NamedIcon name={iconOf(template, catalog)} className="oas:size-4" />,
    tags: [...(start ? [start] : []), plural(workCount(template), 'step')],
    // A search for what a template does ("label", "pull request") finds it by the steps it holds.
    keywords: steps.map(({ step }) => (catalog ? titleOf(catalog, step).title : (step.uses ?? ''))).filter(Boolean),
    template,
  };
}

const START_CHOICES: Choice[] = [
  {
    id: BLANK_TEMPLATE,
    name: 'Blank workflow',
    description: 'No trigger and no steps: build it yourself in the designer.',
    section: START,
    icon: <SquareDashedIcon aria-hidden className="oas:size-4" />,
    tags: [],
    keywords: ['empty', 'scratch'],
  },
  {
    id: ASSISTANT_CHOICE,
    name: 'Describe it to the assistant',
    description: 'Say in plain words what it should do. You review the proposal before anything is saved.',
    section: START,
    icon: <SparklesIcon aria-hidden className="oas:size-4" />,
    tags: [],
    keywords: ['assistant', 'ai', 'scratch'],
  },
];

/** Lowest first: a name that starts with the query beats one that only mentions it in its steps. */
function rank(c: Choice, query: string): number {
  const q = query.trim().toLowerCase();
  const name = c.name.toLowerCase();
  if (name.startsWith(q)) return 0;
  if (name.split(/\W+/).some((w) => w.startsWith(q))) return 1;
  if (name.includes(q)) return 2;
  return 3;
}

const rowId = (base: string, id: string) => `${base}-${id.replace(/[^\w-]/g, '_')}`;

function Row({ choice, base, highlighted, onSelect, onOpen }: { choice: Choice; base: string; highlighted: boolean; onSelect: (id: string) => void; onOpen: (id: string) => void }) {
  return (
    <div
      id={rowId(base, choice.id)}
      role="option"
      aria-selected={highlighted}
      aria-label={choice.name}
      // Focus stays in the search field, which drives the list from the keyboard; a click only moves the highlight.
      tabIndex={-1}
      onMouseDown={(e) => e.preventDefault()}
      onClick={() => onSelect(choice.id)}
      onDoubleClick={() => onOpen(choice.id)}
      onKeyDown={(e) => {
        if (e.key === 'Enter') onOpen(choice.id);
      }}
      className={`oas:flex oas:cursor-default oas:items-center oas:gap-3 oas:rounded-md oas:px-2 oas:py-1.5 oas:outline-none ${highlighted ? 'oas:bg-accent' : 'oas:hover:bg-accent/50'}`}
    >
      <IconTile>{choice.icon}</IconTile>
      <span className="oas:flex oas:min-w-0 oas:flex-1 oas:flex-col">
        <span className="oas:truncate oas:text-sm oas:font-medium">{choice.name}</span>
        <span className="oas:truncate oas:text-xs oas:text-muted-foreground">{choice.description}</span>
      </span>
      {choice.tags.length > 0 ? (
        <span className="oas:flex oas:shrink-0 oas:items-center oas:gap-3 oas:text-xs oas:text-muted-foreground">
          {choice.tags.map((t) => (
            <span key={t}>{t}</span>
          ))}
        </span>
      ) : null}
    </div>
  );
}

function Fact({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="oas:flex oas:flex-col oas:gap-1.5">
      <h3 className="oas:text-xs oas:font-medium oas:text-muted-foreground">{title}</h3>
      {children}
    </section>
  );
}

/** The steps in the order they run, containers before what is inside them, nested ones indented. */
function StepList({ template, catalog }: { template: WorkflowTemplate; catalog: Catalog }) {
  const steps = namedSteps(template);
  const shown = steps.slice(0, STEP_LINES);
  const firstFinally = shown.findIndex(({ path }) => path.startsWith('finally'));
  return (
    <ol className="oas:flex oas:flex-col oas:gap-1">
      {shown.map(({ step, path }, i) => {
        const { title, icon } = titleOf(catalog, step);
        // One level per list the step sits in below the top: `steps[0].branch.cases[1].steps[0]` is one deep.
        const depth = Math.min(2, (path.match(/(?:steps|else|finally)\[/g)?.length ?? 1) - 1);
        return (
          <li key={path} className="oas:flex oas:flex-col oas:gap-1">
            {i === firstFinally ? <span className="oas:pt-1 oas:text-xs oas:text-muted-foreground">Finally, whatever happened</span> : null}
            <span className="oas:flex oas:min-w-0 oas:items-center oas:gap-2 oas:text-sm" style={depth > 0 ? { paddingLeft: `${depth * 1.25}rem` } : undefined}>
              <NamedIcon name={icon} className="oas:size-3.5 oas:shrink-0 oas:text-muted-foreground" />
              <span className="oas:min-w-0 oas:flex-1 oas:truncate">{title}</span>
              {runsInContainer(catalog, step) ? <ContainerIcon role="img" aria-label={CONTAINER} className="oas:size-3.5 oas:shrink-0 oas:text-muted-foreground" /> : null}
            </span>
          </li>
        );
      })}
      {steps.length > shown.length ? <li className="oas:text-xs oas:text-muted-foreground">and {steps.length - shown.length} more</li> : null}
    </ol>
  );
}

/** What a template leaves to the person creating the workflow, by the setting's label where it has one. */
function choicesLeft(template: WorkflowTemplate, catalog: Catalog): string[] {
  const def = template.definition;
  const labels = new Map(readSettings(def).map((s) => [s.name, s.label]));
  const seen = new Set<string>();
  const out = listensToRepositories(def) ? ['Which repositories to watch'] : [];
  for (const n of needsOf(def)) {
    if (seen.has(needKey(n))) continue;
    seen.add(needKey(n));
    const label = n.setting ? labels.get(n.setting) : undefined;
    const what = n.input === 'repository' ? 'Repository' : kindsOf(n.uses).includes('http') ? 'HTTP integration' : 'Chat integration';
    const step = catalog.steps.find((s) => s.id === n.uses)?.title ?? n.uses;
    out.push(label ?? `${what} for ${step}`);
  }
  return out;
}

function Starts({ template, catalog }: { template: WorkflowTemplate; catalog: Catalog }) {
  const icons = new Map(catalogTriggers(catalog).map((t) => [t.id, t.icon]));
  return (
    <ul className="oas:flex oas:flex-col oas:gap-1.5">
      {(template.definition.triggers ?? []).map((t, i) => {
        const repo = repositoryOf(t);
        const icon = repo ? icons.get('repository') : eventOf(catalog, t.event)?.icon;
        return (
          <li key={i} className="oas:flex oas:items-start oas:gap-2 oas:text-sm">
            <NamedIcon name={icon} className="oas:mt-0.5 oas:size-3.5 oas:shrink-0 oas:text-muted-foreground" />
            <span className="oas:flex oas:min-w-0 oas:flex-col">
              <span>{triggerTitle(catalog, t)}</span>
              {repo && repo.events.length > 0 ? <span className="oas:text-xs oas:text-muted-foreground">{repo.events.map((m) => matchWords(catalog, m)).join(', ')}</span> : null}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

/** The highlighted choice in full: what starts it, its steps and what it leaves to you. Without the catalog only its description. */
function Details({ choice, catalog }: { choice: Choice | undefined; catalog: Catalog | undefined }) {
  if (!choice) return null;
  const template = choice.template;
  const mode = template && catalog ? modeOf(template.definition, catalog) : undefined;
  const left = template && catalog ? choicesLeft(template, catalog) : [];
  return (
    <div aria-live="polite" aria-label="Details" className="oas:flex oas:flex-col oas:gap-4">
      <div className="oas:flex oas:items-start oas:gap-3">
        <IconTile>{choice.icon}</IconTile>
        <div className="oas:flex oas:min-w-0 oas:flex-col">
          <span className="oas:text-sm oas:font-medium">{choice.name}</span>
          <span className="oas:text-xs oas:text-muted-foreground">{template ? choice.section : 'Start from scratch'}</span>
        </div>
      </div>
      {choice.id === ASSISTANT_CHOICE ? (
        <p className="oas:text-sm oas:text-muted-foreground">Say in plain words what the workflow should do, and the assistant asks about anything unclear. It builds the workflow on the canvas as you talk, and you review it before you save.</p>
      ) : (
        <p className="oas:text-sm oas:text-muted-foreground">{choice.id === BLANK_TEMPLATE ? 'An empty canvas: add a trigger and the steps yourself.' : choice.description}</p>
      )}
      {template && catalog ? (
        <>
          {(template.definition.triggers ?? []).length > 0 ? (
            <Fact title="Starts on">
              <Starts template={template} catalog={catalog} />
            </Fact>
          ) : null}
          {left.length > 0 ? (
            <Fact title="You choose">
              <ul className="oas:flex oas:flex-col oas:gap-1 oas:text-sm">
                {left.map((l) => (
                  <li key={l}>{l}</li>
                ))}
              </ul>
            </Fact>
          ) : null}
          {mode ? (
            <Fact title="Writes">
              <p className="oas:flex oas:items-start oas:gap-2 oas:text-sm">
                {mode.changes ? <PenLineIcon aria-hidden className="oas:mt-0.5 oas:size-3.5 oas:shrink-0 oas:text-muted-foreground" /> : null}
                <span>{mode.text}</span>
              </p>
            </Fact>
          ) : null}
          {namedSteps(template).length > 0 ? (
            <Fact title="Steps">
              <StepList template={template} catalog={catalog} />
            </Fact>
          ) : null}
        </>
      ) : null}
    </div>
  );
}

function Chooser({ search, onChoose, onCancel }: { search: RefObject<HTMLInputElement | null>; onChoose: (template: string) => void; onCancel: () => void }) {
  const base = useId();
  const rail = useRef<HTMLDivElement>(null);
  const templates = useWorkflowTemplates();
  // Only the details and the icons need it, so the dialog never waits for it.
  const catalog = useWorkflowCatalog().data;
  const [query, setQuery] = useState('');
  const [chosen, setChosen] = useState<string | undefined>(undefined);
  const [highlight, setHighlight] = useState<string | undefined>(undefined);

  const tabs = templateTabs(templates.data ?? []);
  const all = [...START_CHOICES, ...tabs.flatMap(([, list]) => list.map((t) => templateChoice(t, catalog)))];
  const searching = query.trim() !== '';
  const found = all.filter((c) => matches({ title: c.name, description: c.description, category: c.section, keywords: c.keywords }, query));
  // One category says nothing a rail could sort by, so the list takes its room.
  const railed = tabs.length > 1;
  const groups: RailGroup[] = railed
    ? [{ id: ALL, title: 'All', icon: LayoutGridIcon, count: found.length }, ...tabs.map(([c]) => ({ id: c, title: c, icon: CATEGORY_ICONS[c] ?? ShapesIcon, count: found.filter((x) => x.section === c).length }))]
    : [];
  const group = chosen !== undefined && groups.some((g) => g.id === chosen) ? chosen : ALL;
  const listed = group === ALL ? found : found.filter((c) => c.section === group);
  const sections: [string, Choice[]][] = searching
    ? [['Results', [...listed].sort((a, b) => rank(a, query) - rank(b, query))]]
    : [...new Map(listed.map((c) => [c.section, listed.filter((x) => x.section === c.section)]))];
  const order = sections.flatMap(([, list]) => list);
  // Templates are the quickest way to something that works, so the first one is highlighted rather than Blank above it.
  const active = order.find((c) => c.id === highlight) ?? (searching ? order[0] : (order.find((c) => c.template) ?? order[0]));

  useEffect(() => {
    if (active) document.getElementById(rowId(base, active.id))?.scrollIntoView?.({ block: 'nearest' });
  }, [active, base]);

  const open = (id: string | undefined) => {
    if (id) onChoose(id);
  };
  const move = (by: number) => {
    if (order.length === 0) return;
    const at = active ? order.indexOf(active) : -1;
    setHighlight(order[Math.min(order.length - 1, Math.max(0, at + by))]?.id);
  };
  const selectGroup = (id: string) => {
    setChosen(id);
    setHighlight(undefined);
  };
  const onSearchKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      move(e.key === 'ArrowDown' ? 1 : -1);
    } else if (e.key === 'PageDown' || e.key === 'PageUp') {
      e.preventDefault();
      move(e.key === 'PageDown' ? 8 : -8);
    } else if (e.key === 'Enter') {
      e.preventDefault();
      open(active?.id);
    } else if (e.key === 'ArrowLeft' && railed && query === '') {
      e.preventDefault();
      rail.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus();
    }
  };

  const listId = `${base}-list`;
  const loading = !templates.data && !templates.isError;
  const list = (
    <div className="oas:flex oas:flex-col oas:pb-2">
      {order.length === 0 && !loading ? (
        <div className="oas:flex oas:flex-col oas:items-center oas:gap-3 oas:px-4 oas:py-12 oas:text-center">
          <p className="oas:text-sm oas:text-muted-foreground">{searching ? `No template matches "${query.trim()}".` : 'No templates here.'}</p>
          {searching ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                setQuery('');
                search.current?.focus();
              }}
            >
              Clear search
            </Button>
          ) : null}
        </div>
      ) : (
        <div id={listId} role="listbox" aria-label={railed ? (groups.find((g) => g.id === group)?.title ?? 'Templates') : 'Templates'}>
          {sections.map(([section, rows]) => (
            <div key={section} role="group" aria-label={section}>
              <h3 aria-hidden className="oas:sticky oas:top-0 oas:z-10 oas:bg-popover oas:px-4 oas:pt-3 oas:pb-1 oas:text-xs oas:font-medium oas:text-muted-foreground">
                {section}
              </h3>
              <div className="oas:flex oas:flex-col oas:px-2">
                {rows.map((c) => (
                  <Row key={c.id} choice={c} base={base} highlighted={c.id === active?.id} onSelect={setHighlight} onOpen={open} />
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
      {loading ? (
        <div aria-label="Loading templates" className="oas:flex oas:flex-col oas:gap-1 oas:px-2 oas:pt-3">
          <Skeleton className="oas:mx-2 oas:mb-1 oas:h-3 oas:w-20" />
          {[0, 1, 2, 3, 4].map((i) => (
            <div key={i} className="oas:flex oas:items-center oas:gap-3 oas:px-2 oas:py-1.5">
              <Skeleton className="oas:size-8 oas:rounded-md" />
              <div className="oas:flex oas:flex-1 oas:flex-col oas:gap-1.5">
                <Skeleton className="oas:h-3.5 oas:w-40" />
                <Skeleton className="oas:h-3 oas:w-72" />
              </div>
            </div>
          ))}
        </div>
      ) : null}
      {templates.isError ? (
        <div className="oas:px-4 oas:pt-3">
          <BackendErrorAlert title="Could not load the templates" error={templates.error} />
        </div>
      ) : null}
    </div>
  );

  return (
    <>
      <div className="oas:flex oas:shrink-0 oas:flex-col oas:gap-3 oas:px-4 oas:pt-4 oas:pb-3">
        <DialogTitle className="oas:pr-8">New workflow</DialogTitle>
        <DialogDescription className="oas:sr-only">Pick a template or a way to start. The arrow keys move through the list and Enter opens the highlighted one.</DialogDescription>
        <PickerSearch
          ref={search}
          aria-label="Search templates"
          placeholder="Search templates"
          value={query}
          onChange={(e) => {
            if (!searching && e.target.value.trim() !== '') setChosen(undefined);
            setQuery(e.target.value);
            setHighlight(undefined);
          }}
          onKeyDown={onSearchKey}
          aria-controls={listId}
          aria-activedescendant={active ? rowId(base, active.id) : undefined}
        />
      </div>
      <div className="oas:flex oas:min-h-0 oas:flex-1 oas:border-t">
        {railed ? (
          <PickerRail groups={groups} selected={group} controls={listId} railRef={rail} onSelect={selectGroup} onLeave={() => search.current?.focus()} />
        ) : loading ? (
          // Holds the rail's place, so the list does not shift sideways when the categories arrive.
          <div aria-hidden className="oas:flex oas:w-56 oas:shrink-0 oas:flex-col oas:gap-2 oas:border-r oas:p-3">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} className="oas:h-5 oas:w-full" />
            ))}
          </div>
        ) : null}
        <div className="oas:min-w-0 oas:flex-1 oas:overflow-y-auto">{list}</div>
        <div className="oas:w-80 oas:shrink-0 oas:overflow-y-auto oas:border-l oas:p-4">
          <Details choice={active} catalog={catalog} />
        </div>
      </div>
      <div className="oas:flex oas:h-14 oas:shrink-0 oas:items-center oas:gap-4 oas:border-t oas:bg-muted/40 oas:px-4">
        <p className="oas:min-w-0 oas:truncate oas:text-xs oas:text-muted-foreground">Nothing is saved until you save it in the designer.</p>
        <div aria-hidden className="oas:ml-auto oas:flex oas:items-center oas:gap-4 oas:text-xs oas:text-muted-foreground oas:max-lg:hidden">
          <KeyHint keys={['↑', '↓']}>to move</KeyHint>
          <KeyHint keys={['Enter']}>to open</KeyHint>
        </div>
        <div className="oas:flex oas:shrink-0 oas:items-center oas:gap-2 oas:max-lg:ml-auto">
          <Button type="button" variant="outline" onClick={onCancel}>
            Cancel
          </Button>
          <Button type="button" disabled={!active} onClick={() => open(active?.id)}>
            {active?.id === ASSISTANT_CHOICE ? 'Open the assistant' : 'Open the designer'}
          </Button>
        </div>
      </div>
    </>
  );
}

/** Only the choice of a template: the workflow is shaped and named in the designer, and nothing exists until it is saved there. */
export function NewWorkflowDialog({ open, onOpenChange, onChoose }: { open: boolean; onOpenChange: (open: boolean) => void; onChoose: (template: string) => void }) {
  const search = useRef<HTMLInputElement>(null);
  // Typing anywhere in the dialog searches: the field takes focus before the key lands, so the character goes into it.
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key.length !== 1 || e.ctrlKey || e.metaKey || e.altKey || e.target === search.current) return;
    if (e.key === ' ' && e.target instanceof HTMLButtonElement) return;
    search.current?.focus();
  };
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        size="xl"
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          search.current?.focus();
        }}
        onKeyDown={onKey}
        // Same frame as the step picker: a fixed height so the dialog does not jump while the templates load, between
        // groups or while searching, and a width set inline because the kit's width class weighs the same as ours.
        style={{ maxWidth: 'min(72rem, calc(100vw - 4rem))' }}
        className="oas:flex oas:h-[min(42rem,calc(100dvh-4rem))] oas:flex-col oas:gap-0 oas:overflow-hidden oas:p-0"
      >
        {/* Inside the content, so its state starts over each time the dialog opens. */}
        <Chooser search={search} onChoose={onChoose} onCancel={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}
