import { Collapsible, CollapsibleContent, CollapsibleTrigger, SectionCard } from '@oakestra/ui';
import { ChevronRightIcon } from 'lucide-react';

import type { RunEvent } from '../api';
import { TRIGGER_EVENTS } from '../designer/catalog';
import { ValueFields } from '../designer/value-view';
import { isRecord } from '../values';

const isEmpty = (v: unknown) => v === null || v === undefined || v === '' || (typeof v === 'object' && Object.keys(v).length === 0);

/** Already shown elsewhere on the run's page. */
const ON_THE_PAGE = new Set(['item', 'author', 'by']);

/**
 * The event a run was started by. A form's few values are shown open; anything else starts folded, since
 * a webhook's body can be long.
 */
export function StartedWith({ event }: { event?: RunEvent }) {
  if (!event) return null;
  const form = event.name === TRIGGER_EVENTS.manual;
  const data = form && isRecord(event.data.inputs) ? event.data.inputs : event.data;
  const values = Object.fromEntries(Object.entries(data).filter(([name, v]) => !isEmpty(v) && (form || !ON_THE_PAGE.has(name))));
  if (Object.keys(values).length === 0 && !event.truncated) return null;
  const note = event.truncated ? <p className="oas:text-xs oas:text-muted-foreground">Some of it is too large to show here and was cut or left out.</p> : null;
  const fields = <ValueFields values={values} label="event" />;
  return (
    <SectionCard title={form ? 'Started with' : 'What started it'}>
      {form ? (
        <div className="oas:space-y-2">
          {fields}
          {note}
        </div>
      ) : (
        <Collapsible className="oas:rounded-md oas:border">
          <CollapsibleTrigger className="oas:group oas:flex oas:w-full oas:items-center oas:gap-1 oas:px-2 oas:py-1.5 oas:text-sm">
            <ChevronRightIcon className="oas:size-4 oas:transition-transform oas:group-data-[state=open]:rotate-90" aria-hidden />
            <span>Event data</span>
            <span className="oas:text-xs oas:text-muted-foreground">({Object.keys(values).length})</span>
          </CollapsibleTrigger>
          <CollapsibleContent className="oas:space-y-2 oas:border-t oas:p-2">
            {fields}
            {note}
          </CollapsibleContent>
        </Collapsible>
      )}
    </SectionCard>
  );
}
