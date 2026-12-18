import { Button, Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, FieldLegend, FieldSet, RadioGroup, RadioGroupItem, Skeleton, Tabs, TabsContent, TabsList, TabsTrigger } from '@oakestra/ui';
import { useState } from 'react';

import { useWorkflowCatalog, useWorkflowTemplates, type Catalog, type WorkflowTemplate } from '../api';
import { matchWords, triggerTitle } from '../designer/catalog';
import { repositoryOf } from '../designer/model';
import { BackendErrorAlert } from './backend-error';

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

/** What starts a template, in a few words: its trigger nodes, a repository trigger with its first events. */
function startsOn(template: WorkflowTemplate, catalog: Catalog | undefined): string | undefined {
  if (!catalog) return undefined;
  const parts = (template.definition.triggers ?? []).map((t) => {
    const repo = repositoryOf(t);
    if (!repo) return triggerTitle(catalog, t);
    const events = repo.events.map((m) => matchWords(catalog, m));
    const shown = events.slice(0, 3).join(', ');
    return events.length === 0 ? 'Repository' : `Repository: ${shown}${events.length > 3 ? ` and ${events.length - 3} more` : ''}`;
  });
  return parts.length > 0 ? `Starts on ${parts.join('; ')}` : undefined;
}

function Choice({ templates, catalog, onChoose, onCancel }: { templates: WorkflowTemplate[]; catalog: Catalog | undefined; onChoose: (template: string) => void; onCancel: () => void }) {
  const tabs = templateTabs(templates);
  const first = tabs[0]?.[1][0]?.id;
  const [source, setSource] = useState<string>();
  const [tab, setTab] = useState<string>();
  const chosen = source ?? first ?? BLANK_TEMPLATE;
  const chosenName = chosen === BLANK_TEMPLATE ? 'Blank workflow' : chosen === ASSISTANT_CHOICE ? 'Describe it to the assistant' : (templates.find((t) => t.id === chosen)?.name ?? chosen);
  const activeTab = tabs.some(([c]) => c === tab) ? tab : tabs[0]?.[0];
  const option = (id: string, name: string, description: string, starts?: string) => (
    <div key={id} className="oas:flex oas:items-start oas:gap-2 oas:rounded-lg oas:border oas:px-3 oas:py-2 oas:has-[[data-state=checked]]:border-primary">
      <RadioGroupItem value={id} id={`new-workflow-${id}`} className="oas:mt-0.5" />
      <label htmlFor={`new-workflow-${id}`} className="oas:min-w-0 oas:flex-1 oas:text-sm">
        <span className="oas:block oas:font-medium">{name}</span>
        <span className="oas:block oas:text-muted-foreground">{description}</span>
        {starts ? <span className="oas:mt-0.5 oas:block oas:text-xs oas:text-muted-foreground">{starts}</span> : null}
      </label>
    </div>
  );
  // One value for every group: the choice is shared by Blank and all tabs, and a group that does not hold it shows none checked.
  const list = (items: WorkflowTemplate[], label: string) => (
    <RadioGroup value={chosen} onValueChange={setSource} aria-label={label} className="oas:gap-1.5">
      {items.map((t) => option(t.id, t.name, t.description, startsOn(t, catalog)))}
    </RadioGroup>
  );
  return (
    <form
      className="oas:contents"
      onSubmit={(e) => {
        e.preventDefault();
        onChoose(chosen);
      }}
    >
      <DialogBody className="oas:flex oas:flex-col oas:gap-4">
        <FieldSet className="oas:gap-2">
          <FieldLegend variant="label">Start from scratch</FieldLegend>
          <RadioGroup value={chosen} onValueChange={setSource} aria-label="Start from scratch">
            {option(BLANK_TEMPLATE, 'Blank workflow', 'No trigger and no steps: build it yourself in the designer.')}
            {option(ASSISTANT_CHOICE, 'Describe it to the assistant', 'Say in plain words what it should do. You review the proposal before anything is saved.')}
          </RadioGroup>
        </FieldSet>
        {tabs.length > 0 ? (
          <FieldSet className="oas:gap-2">
            <FieldLegend variant="label">Or start from a template</FieldLegend>
            {tabs.length === 1 ? (
              list(tabs[0]![1], 'Templates')
            ) : (
              <Tabs value={activeTab} onValueChange={setTab}>
                <TabsList className="oas:h-auto oas:w-full oas:flex-wrap oas:justify-start">
                  {tabs.map(([category]) => (
                    <TabsTrigger key={category} value={category}>
                      {category}
                    </TabsTrigger>
                  ))}
                </TabsList>
                {/* A fixed height, so the dialog does not jump between a short tab and a long one. */}
                <TabsContent value={activeTab ?? ''} className="oas:h-72 oas:overflow-y-auto oas:pr-1">
                  {list(tabs.find(([c]) => c === activeTab)?.[1] ?? [], `${activeTab} templates`)}
                </TabsContent>
              </Tabs>
            )}
          </FieldSet>
        ) : null}
      </DialogBody>
      <DialogFooter>
        {/* The choice can sit in a tab that is not showing, so the footer always names it. */}
        <p className="oas:mr-auto oas:min-w-0 oas:truncate oas:text-sm oas:text-muted-foreground" aria-live="polite">
          Selected: <span className="oas:font-medium oas:text-foreground">{chosenName}</span>
        </p>
        <Button type="button" variant="outline" onClick={onCancel}>
          Cancel
        </Button>
        <Button type="submit">Continue</Button>
      </DialogFooter>
    </form>
  );
}

function Body({ onChoose, onCancel }: { onChoose: (template: string) => void; onCancel: () => void }) {
  const templates = useWorkflowTemplates();
  // Only the line saying what starts a template needs it, so the dialog does not wait for it.
  const catalog = useWorkflowCatalog();
  if (templates.isError) {
    return (
      <DialogBody>
        <BackendErrorAlert title="Could not load the templates" error={templates.error} />
      </DialogBody>
    );
  }
  if (!templates.data) {
    return (
      <DialogBody>
        <Skeleton className="oas:h-40 oas:w-full" />
      </DialogBody>
    );
  }
  return <Choice templates={templates.data} catalog={catalog.data} onChoose={onChoose} onCancel={onCancel} />;
}

/** Only the choice of a template: the workflow is shaped and named in the designer, and nothing exists until it is saved there. */
export function NewWorkflowDialog({ open, onOpenChange, onChoose }: { open: boolean; onOpenChange: (open: boolean) => void; onChoose: (template: string) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>New workflow</DialogTitle>
          <DialogDescription>Start from a template, a blank one or a description. It opens in the designer or the assistant, and nothing is saved until you save it there.</DialogDescription>
        </DialogHeader>
        <Body onChoose={onChoose} onCancel={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}
