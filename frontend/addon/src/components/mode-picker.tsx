import { Field, FieldDescription, FieldLegend, FieldSet, ToggleGroup, ToggleGroupItem } from '@oakestra/ui';

import type { Feature, Mode } from '../api';
import { MODE_HELP, MODE_LABELS } from '../lib';

export type ModeMap = Record<string, Mode>;

/** Suggest is what the backend uses for a feature that was never configured. */
export const DEFAULT_MODE: Mode = 'suggest';

export function defaultModes(features: Feature[]): ModeMap {
  return Object.fromEntries(features.map((f) => [f.id, DEFAULT_MODE]));
}

/** What each mode means, once, above the per-feature switches. */
export function ModeLegend() {
  return (
    <dl className="oas:grid oas:gap-1 oas:text-sm oas:text-muted-foreground">
      {(Object.keys(MODE_LABELS) as Mode[]).map((mode) => (
        <div key={mode} className="oas:flex oas:gap-2">
          <dt className="oas:w-16 oas:shrink-0 oas:font-medium oas:text-foreground">{MODE_LABELS[mode]}</dt>
          <dd>{MODE_HELP[mode]}</dd>
        </div>
      ))}
    </dl>
  );
}

/** One row per feature with Off, Suggest and Apply, the one-line explanation under each. */
export function ModePicker({
  features,
  value,
  onChange,
  disabled,
  idPrefix = 'mode',
  renderExtra,
}: {
  features: Feature[];
  value: ModeMap;
  onChange: (next: ModeMap) => void;
  disabled?: boolean;
  idPrefix?: string;
  /** Shown under a feature's mode switch, such as its options. */
  renderExtra?: (feature: Feature, mode: Mode) => React.ReactNode;
}) {
  return (
    <div className="oas:space-y-4">
      <ModeLegend />
      {features.map((feature) => {
        const mode = value[feature.id] ?? DEFAULT_MODE;
        return (
          <FieldSet key={feature.id} className="oas:gap-2 oas:rounded-lg oas:border oas:p-3">
            <FieldLegend variant="label" className="oas:mb-0">
              {feature.label}
            </FieldLegend>
            <FieldDescription>{feature.description}</FieldDescription>
            <Field>
              <ToggleGroup
                type="single"
                variant="outline"
                size="sm"
                aria-label={`${feature.label} mode`}
                value={mode}
                disabled={disabled}
                id={`${idPrefix}-${feature.id}`}
                // Radix reports '' when the active item is clicked again; a mode always stays set.
                onValueChange={(next) => next && onChange({ ...value, [feature.id]: next as Mode })}
                className="oas:w-fit"
              >
                {feature.modes.map((m) => (
                  <ToggleGroupItem key={m} value={m} className="oas:px-4">
                    {MODE_LABELS[m]}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
              <p className="oas:text-sm oas:text-muted-foreground">{MODE_HELP[mode]}</p>
            </Field>
            {renderExtra?.(feature, mode)}
          </FieldSet>
        );
      })}
    </div>
  );
}

export const modesToPayload = (modes: ModeMap): Record<string, { mode: Mode }> =>
  Object.fromEntries(Object.entries(modes).map(([id, mode]) => [id, { mode }]));

export const modesOfRepository = (features: Record<string, { mode: Mode }>): ModeMap =>
  Object.fromEntries(Object.entries(features).map(([id, f]) => [id, f.mode]));
