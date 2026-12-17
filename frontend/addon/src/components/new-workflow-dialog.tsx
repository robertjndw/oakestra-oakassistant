import { Button, Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, FieldLegend, FieldSet, RadioGroup, RadioGroupItem, Skeleton } from '@oakestra/ui';
import { useState } from 'react';

import { useWorkflowTemplates, type WorkflowTemplate } from '../api';
import { BackendErrorAlert } from './backend-error';

/** What `workflows/new?template=` says for a workflow that starts empty. */
export const BLANK_TEMPLATE = 'blank';

function Choice({ templates, onChoose, onCancel }: { templates: WorkflowTemplate[]; onChoose: (template: string) => void; onCancel: () => void }) {
  const [source, setSource] = useState<string>();
  const chosen = source ?? templates[0]?.id ?? BLANK_TEMPLATE;
  const option = (id: string, name: string, description: string) => (
    <div key={id} className="oas:flex oas:items-start oas:gap-2 oas:rounded-lg oas:border oas:px-3 oas:py-2">
      <RadioGroupItem value={id} id={`new-workflow-${id}`} className="oas:mt-0.5" />
      <label htmlFor={`new-workflow-${id}`} className="oas:flex-1 oas:text-sm">
        <span className="oas:block oas:font-medium">{name}</span>
        {chosen === id ? <span className="oas:block oas:text-muted-foreground">{description}</span> : null}
      </label>
    </div>
  );
  return (
    <form
      className="oas:contents"
      onSubmit={(e) => {
        e.preventDefault();
        onChoose(chosen);
      }}
    >
      <DialogBody>
        <FieldSet className="oas:gap-3">
          <FieldLegend variant="label">Start from</FieldLegend>
          <RadioGroup value={chosen} onValueChange={setSource} aria-label="Start from" className="oas:gap-1.5">
            {templates.map((t) => option(t.id, t.name, t.description))}
            {option(BLANK_TEMPLATE, 'Blank', 'No trigger and no steps: build it yourself in the designer.')}
          </RadioGroup>
        </FieldSet>
      </DialogBody>
      <DialogFooter>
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
  return <Choice templates={templates.data} onChoose={onChoose} onCancel={onCancel} />;
}

/** Only the choice of a template: the workflow is shaped and named in the designer, and nothing exists until it is saved there. */
export function NewWorkflowDialog({ open, onOpenChange, onChoose }: { open: boolean; onOpenChange: (open: boolean) => void; onChoose: (template: string) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>New workflow</DialogTitle>
          <DialogDescription>Start from a template or from a blank one. It opens in the designer, and nothing is saved until you save it there.</DialogDescription>
        </DialogHeader>
        <Body onChoose={onChoose} onCancel={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}
