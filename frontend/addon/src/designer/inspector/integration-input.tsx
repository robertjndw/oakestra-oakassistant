import { OptionSelect } from '@oakestra/ui';
import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Link } from 'react-router';

import { type IntegrationKind, useIntegrations } from '../../api';
import type { CatalogInput } from '../../api/types';

const CHAT: readonly IntegrationKind[] = ['slack', 'mattermost', 'discord'];

/** Whether an input names an integration, by its format (what the server checks) or, failing that, by the name `integration`. */
export const isIntegrationInput = (input: CatalogInput): boolean => input.format === 'integration' || input.format === 'chat_integration' || input.name === 'integration';

/** Which kinds an integration input accepts: chat services where the format or the step says so, else the HTTP ones. */
export function kindsFor(input: CatalogInput, uses: string | undefined): readonly IntegrationKind[] {
  const chat = input.format === 'chat_integration' || (input.format !== 'integration' && (uses ?? '').startsWith('notify.'));
  return chat ? CHAT : ['http'];
}

/** An integration by name, chosen from the ones that exist and fit the step; a name that matches none stays visible as a problem. */
export function IntegrationSelect({ id, input, uses, value, readOnly, onChange }: { id: string; input: CatalogInput; uses?: string; value: string; readOnly: boolean; onChange: (next: string | undefined) => void }) {
  const integrations = useIntegrations();
  const path = useAddonPath();
  const kinds = kindsFor(input, uses);
  const fitting = (integrations.data ?? []).filter((i) => kinds.includes(i.kind));
  const known = fitting.some((i) => i.name === value);
  const options = [...fitting.map((i) => ({ value: i.name, label: `${i.name} (${i.kind})` })), ...(value !== '' && !known ? [{ value, label: `${value} (not found)` }] : [])];
  return (
    <div className="oas:space-y-1.5">
      <OptionSelect
        id={id}
        aria-label={input.name}
        disabled={readOnly || (options.length === 0)}
        value={value}
        options={options}
        emptyOption={input.required ? undefined : { label: 'Not set' }}
        placeholder={options.length === 0 ? 'No integration yet' : 'Choose an integration'}
        onValueChange={(v) => onChange(v === '' ? undefined : v)}
      />
      {integrations.isSuccess && fitting.length === 0 ? (
        <p className="oas:text-xs oas:text-muted-foreground">
          There is no {kinds.length > 1 ? 'chat' : 'HTTP'} integration yet.{' '}
          <Link to={path('integrations')} className="oas:underline oas:underline-offset-2">
            Add one under Integrations
          </Link>
          , then choose it here.
        </p>
      ) : null}
    </div>
  );
}
