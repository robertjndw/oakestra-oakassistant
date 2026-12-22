import type { Catalog, CatalogStep, WorkflowDefinition } from '../api/types';
import { isIntegrationInput } from '../designer/inspector/integration-input';
import { listSteps } from '../designer/model';
import { readSettings } from './settings';

export interface Mode {
  /** Whether the workflow does more on the code host than write comments. */
  changes: boolean;
  text: string;
}

/** review.post puts a request for changes on a pull request only when its input says so. */
const REQUEST_CHANGES = { step: 'review.post', input: 'request_changes', title: 'Request changes' } as const;

const SETTING = /^\{\{\s*settings\.([A-Za-z0-9_]+)\s*\}\}$/;

/** An input's value as a boolean, also when it is written as a setting; undefined when it cannot be told. */
function booleanOf(def: WorkflowDefinition, value: unknown): boolean | undefined {
  if (typeof value === 'boolean') return value;
  const name = typeof value === 'string' ? SETTING.exec(value.trim())?.[1] : undefined;
  if (name === undefined) return undefined;
  const found = readSettings(def).find((s) => s.name === name);
  return typeof found?.value === 'boolean' ? found.value : undefined;
}

/** A step type that calls a service outside the code host: it takes the name of a service. */
const sendsOutside = (type: CatalogStep): boolean => type.inputs.some(isIntegrationInput);

const unique = (items: string[]): string[] => [...new Set(items)];

// Step titles are capitalised as names; inside a sentence they read as what the workflow does.
// An acronym (HTTP) stays as it is.
const lower = (title: string) => (/^[A-Z]{2}/.test(title) ? title : title.charAt(0).toLowerCase() + title.slice(1));

/**
 * What a workflow does beyond writing comments, read from its steps and the catalog: every step type
 * the catalog marks as changing things, review.post when it requests changes, and the steps that send
 * to a service outside the code host. Undefined when a step is not in the catalog (the server cannot be
 * told what it does) or when the workflow has nothing to describe.
 */
export function modeOf(definition: WorkflowDefinition, catalog: Catalog | undefined): Mode | undefined {
  if (!catalog) return undefined;
  const changing: string[] = [];
  const sending: string[] = [];
  let writes = false;
  for (const { step } of listSteps(definition)) {
    if (!step.uses) continue;
    const type = catalog.steps.find((t) => t.id === step.uses);
    if (!type) return undefined;
    const title = type.title ?? type.id;
    if (type.writes) writes = true;
    if (sendsOutside(type)) sending.push(title);
    if (type.changes) changing.push(title);
    else if (type.id === REQUEST_CHANGES.step && booleanOf(definition, step.with?.[REQUEST_CHANGES.input]) === true) changing.push(REQUEST_CHANGES.title);
  }
  const changes = unique(changing);
  const sends = unique(sending);
  const parts = [
    changes.length > 0 ? `Changes the repository: ${changes.map(lower).join(', ')}.` : undefined,
    sends.length > 0 ? `${changes.length > 0 || !writes ? 'Sends' : 'Writes comments and sends'} to services outside the code host: ${sends.map(lower).join(', ')}.` : undefined,
  ].filter((p): p is string => p !== undefined);
  if (parts.length > 0) return { changes: changes.length > 0, text: parts.join(' ') };
  return writes ? { changes: false, text: 'Writes comments only.' } : undefined;
}
