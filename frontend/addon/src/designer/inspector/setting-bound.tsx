import { Button, FieldError } from '@oakestra/ui';

import type { CatalogInput, Json } from '../../api/types';
import { readSettings } from '../../workflows/settings';
import { settingUses } from '../../workflows/setting-uses';
import { titleOf, triggerTitle } from '../catalog';
import { useDesigner } from '../context';
import { stepAt, triggerIndexOf } from '../model';
import { SettingField } from './setting-field';

/** The setting a value is exactly a reference to, by name. */
export function settingOf(value: unknown): string | undefined {
  return typeof value === 'string' ? /^\{\{\s*settings\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}$/.exec(value)?.[1] : undefined;
}

/** The names of the places that read a setting besides the one that is selected. */
function useOtherUses(name: string): string[] {
  const { def, catalog, selected } = useDesigner();
  const names = settingUses(def, name)
    .filter((key) => key !== selected)
    .map((key) => {
      if (key === 'if') return 'Only when';
      const step = stepAt(def, key);
      if (step) return titleOf(catalog, step).title;
      const trigger = def.triggers?.[triggerIndexOf(key) ?? -1];
      return trigger ? `${triggerTitle(catalog, trigger)} trigger` : key;
    });
  return [...new Set(names)];
}

/**
 * An input whose value is a setting, edited in place. If other steps use the setting too, they are
 * named, and the input can get a separate value.
 */
export function SettingBound({ id, label, name, input, error, readOnly, onChange }: { id: string; label: string; name: string; input: CatalogInput; error?: string; readOnly: boolean; onChange: (next: Json | undefined) => void }) {
  const { def } = useDesigner();
  const setting = readSettings(def).find((s) => s.name === name);
  const others = useOtherUses(name);
  if (!setting) {
    return (
      <div className="oas:flex oas:flex-col oas:gap-1.5">
        <span className="oas:text-sm oas:font-medium">{label}</span>
        <FieldError>The workflow has no setting {name}.</FieldError>
        {readOnly ? null : (
          <Button type="button" variant="outline" size="sm" className="oas:self-start" onClick={() => onChange(undefined)}>
            Clear this input
          </Button>
        )}
      </div>
    );
  }
  return (
    <div className="oas:flex oas:flex-col oas:gap-1">
      <SettingField setting={setting} id={id} description={setting.help || input.description} error={error} />
      {others.length > 0 ? (
        <p className="oas:text-xs oas:text-muted-foreground">
          Shared with {others.join(', ')}.{' '}
          {readOnly ? null : (
            <button type="button" className="oas:underline oas:underline-offset-2 oas:hover:text-foreground" onClick={() => onChange(setting.value as Json)}>
              Use a separate value here
            </button>
          )}
        </p>
      ) : null}
    </div>
  );
}
