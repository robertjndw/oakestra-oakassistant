import { Slider, cn } from '@oakestra/ui';

/**
 * A slider over a fixed list of values, spaced evenly whatever their size, so 512 MB ... 16 GB or
 * 100K ... 10M get the same room per step. `value` must be one of `steps`; a value between steps
 * belongs in a plain input instead.
 */
export function StepSlider({
  label,
  steps,
  value,
  onChange,
  format,
  tick,
  disabled,
}: {
  /** Names the thumb for screen readers (Radix reads it from the thumb, not a <label>). */
  label: string;
  steps: readonly number[];
  value: number;
  onChange: (value: number) => void;
  /** The value as a person reads it, announced by screen readers. */
  format: (value: number) => string;
  /** The short form under each step. */
  tick: (value: number) => string;
  disabled?: boolean;
}) {
  const index = steps.indexOf(value);
  const last = steps.length - 1;
  const pick = (i: number) => {
    const next = steps[i];
    if (next !== undefined && next !== value) onChange(next);
  };

  return (
    <div className="oas:space-y-2 oas:pt-1">
      <Slider
        min={0}
        max={last}
        step={1}
        value={[Math.max(0, index)]}
        onValueChange={([i]) => pick(i ?? 0)}
        thumbLabel={label}
        thumbValueText={format(value)}
        disabled={disabled}
      />
      {/*
       * Radix keeps the 1rem thumb inside the track, so its centre runs from 0.5rem to
       * 100% - 0.5rem; the labels follow the same line to sit under their step. They are
       * shortcuts for the pointer only: the slider itself takes the keyboard.
       */}
      <div aria-hidden className="oas:relative oas:h-4 oas:text-xs oas:text-muted-foreground">
        {steps.map((n, i) => (
          <button
            key={n}
            type="button"
            tabIndex={-1}
            disabled={disabled}
            onClick={() => pick(i)}
            style={{ left: `calc(0.5rem + (100% - 1rem) * ${last === 0 ? 0 : i / last})` }}
            className={cn(
              'oas:absolute oas:top-0 oas:-translate-x-1/2 oas:cursor-pointer oas:whitespace-nowrap oas:tabular-nums oas:transition-colors oas:hover:text-foreground',
              i === index && 'oas:font-medium oas:text-foreground',
            )}
          >
            {tick(n)}
          </button>
        ))}
      </div>
    </div>
  );
}
