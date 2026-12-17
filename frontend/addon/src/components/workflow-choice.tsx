import { Checkbox, FieldDescription } from '@oakestra/ui';

import type { Workflow, WorkflowTemplate } from '../api';

function toggle(set: ReadonlySet<string>, id: string, on: boolean): ReadonlySet<string> {
  const next = new Set(set);
  if (on) next.add(id);
  else next.delete(id);
  return next;
}

function Row({ id, label, description, checked, onChange }: { id: string; label: string; description?: string; checked: boolean; onChange: (on: boolean) => void }) {
  return (
    <div className="oas:flex oas:items-start oas:gap-2 oas:text-sm">
      <Checkbox id={id} checked={checked} onCheckedChange={(on) => onChange(on === true)} className="oas:mt-0.5" />
      <label htmlFor={id} className="oas:flex-1">
        <span className="oas:block oas:font-medium">{label}</span>
        {description ? <span className="oas:block oas:text-muted-foreground">{description}</span> : null}
      </label>
    </div>
  );
}

/**
 * What a new repository gets. With workflows already there they are offered to attach; with none the
 * built-in ones are offered and created with the repository, with the settings they come with.
 */
export function WorkflowChoice({
  idPrefix,
  workflows,
  attached,
  onAttachedChange,
  templates,
  fromTemplates,
  onFromTemplatesChange,
}: {
  idPrefix: string;
  workflows: Workflow[];
  attached: ReadonlySet<string>;
  onAttachedChange: (next: ReadonlySet<string>) => void;
  templates: WorkflowTemplate[];
  fromTemplates: ReadonlySet<string>;
  onFromTemplatesChange: (next: ReadonlySet<string>) => void;
}) {
  if (workflows.length > 0) {
    return (
      <div className="oas:space-y-2" role="group" aria-label="Workflows to run on this repository">
        <FieldDescription>Workflows that will run on this repository. You can change this later.</FieldDescription>
        {workflows.map((w) => (
          <Row
            key={w.id}
            id={`${idPrefix}-${w.id}`}
            label={w.name}
            description={w.enabled ? w.description : `${w.description ? `${w.description} ` : ''}(switched off)`}
            checked={attached.has(w.id)}
            onChange={(on) => onAttachedChange(toggle(attached, w.id, on))}
          />
        ))}
      </div>
    );
  }
  return (
    <div className="oas:space-y-2" role="group" aria-label="Workflows to create for this repository">
      <FieldDescription>There is no workflow yet. These are created for this repository. Their settings only comment: they change no labels and write no code. You can change the settings later.</FieldDescription>
      {templates.map((t) => (
        <Row
          key={t.id}
          id={`${idPrefix}-${t.id}`}
          label={t.name}
          description={t.description}
          checked={fromTemplates.has(t.id)}
          onChange={(on) => onFromTemplatesChange(toggle(fromTemplates, t.id, on))}
        />
      ))}
    </div>
  );
}
