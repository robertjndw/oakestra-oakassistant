import { Button, FieldDescription, FieldError } from '@oakestra/ui';
import { SlidersHorizontalIcon } from 'lucide-react';

import type { CatalogInput, Json } from '../../api/types';
import { readSettings } from '../../workflows/settings';
import { useDesigner } from '../context';
import { sampleText } from '../data-tree';
import { requestSetting } from './setting-request';

/** The setting a value is exactly a reference to, by name. */
export function settingOf(value: unknown): string | undefined {
  return typeof value === 'string' ? /^\{\{\s*settings\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}$/.exec(value)?.[1] : undefined;
}

/**
 * An input whose value is one setting: the setting's label and its value now, a way to its editor
 * (the workflow's panel) and a way to give the input a value of its own, starting from the setting's.
 */
export function SettingBound({ id, label, name, input, error, readOnly, onChange }: { id: string; label: string; name: string; input: CatalogInput; error?: string; readOnly: boolean; onChange: (next: Json | undefined) => void }) {
  const { def, actions } = useDesigner();
  const setting = readSettings(def).find((s) => s.name === name);
  const value = setting ? sampleText(setting.value) : undefined;
  return (
    <div role="group" aria-labelledby={`${id}-label`} className="oas:flex oas:flex-col oas:gap-1.5">
      <span id={`${id}-label`} className="oas:text-sm oas:font-medium">
        {label}
      </span>
      <div className="oas:flex oas:items-start oas:gap-2 oas:rounded-md oas:border oas:bg-muted/40 oas:p-2">
        <SlidersHorizontalIcon aria-hidden className="oas:mt-0.5 oas:size-4 oas:shrink-0 oas:text-muted-foreground" />
        <div className="oas:flex oas:min-w-0 oas:flex-1 oas:flex-col oas:gap-0.5">
          <span className="oas:text-sm">Setting: {setting?.label ?? name}</span>
          {setting ? (
            <span className="oas:truncate oas:font-mono oas:text-xs oas:text-muted-foreground" title={value}>
              Now {value ?? 'empty'}
            </span>
          ) : (
            <span className="oas:text-xs oas:text-destructive">The workflow has no setting {name}.</span>
          )}
        </div>
      </div>
      {readOnly ? null : (
        <div className="oas:flex oas:flex-wrap oas:gap-1.5">
          {setting ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                requestSetting(name);
                actions.select(undefined);
              }}
            >
              Edit the setting
            </Button>
          ) : null}
          <Button type="button" variant="ghost" size="sm" onClick={() => onChange(setting?.value === undefined ? undefined : (setting.value as Json))}>
            Use a value of its own
          </Button>
        </div>
      )}
      {input.description ? <FieldDescription>{input.description}</FieldDescription> : null}
      {error ? <FieldError>{error}</FieldError> : null}
    </div>
  );
}
