import { cn } from '@oakestra/ui';
import { XIcon } from 'lucide-react';
import type { CSSProperties, ReactNode } from 'react';

const HEX = /^[0-9a-f]{6}$/i;

/**
 * The label's own colour as the forge shows it: a filled pill with dark or white text, whichever
 * reads better. The hairline in the text colour keeps a white or black label visible on a
 * page of the same colour. Undefined for a colour that is not six hex digits.
 */
export function labelStyle(color: string | undefined): CSSProperties | undefined {
  if (!color || !HEX.test(color)) return undefined;
  const [r, g, b] = [0, 2, 4].map((i) => parseInt(color.slice(i, i + 2), 16)) as [number, number, number];
  const light = (r * 299 + g * 587 + b * 114) / 1000 >= 150;
  return {
    backgroundColor: `#${color}`,
    // The text sits on the label's own colour, which is the same in both themes, so a theme
    // token would be unreadable on half of the labels.
    // eslint-disable-next-line oakestra/no-inline-color
    color: light ? '#1f2328' : '#ffffff',
    boxShadow: 'inset 0 0 0 1px color-mix(in srgb, currentColor 16%, transparent)',
  };
}

/** The small round swatch next to a label's name in a list. */
export function LabelDot({ color, className }: { color: string | undefined; className?: string }) {
  const style = labelStyle(color);
  return (
    <span
      aria-hidden
      className={cn('oas:size-3 oas:shrink-0 oas:rounded-full', style ? undefined : 'oas:border oas:border-dashed oas:border-muted-foreground', className)}
      style={style ? { backgroundColor: style.backgroundColor, boxShadow: style.boxShadow, color: style.color } : undefined}
    />
  );
}

/**
 * A label as a pill in its repository colour. Without a colour (not loaded yet, or the
 * repository has no such label) it is a neutral pill, dashed when `missing`.
 */
export function LabelChip({
  name,
  color,
  missing = false,
  onRemove,
  icon,
  className,
}: {
  name: string;
  color?: string;
  /** The repository has no label of this name. */
  missing?: boolean;
  onRemove?: () => void;
  icon?: ReactNode;
  className?: string;
}) {
  const style = missing ? undefined : labelStyle(color);
  return (
    <span
      data-slot="label-chip"
      title={missing ? `${name}: not a label of this repository` : undefined}
      style={style}
      className={cn(
        'oas:inline-flex oas:h-6 oas:max-w-full oas:min-w-0 oas:items-center oas:gap-1 oas:rounded-full oas:px-2.5 oas:text-xs oas:leading-none oas:font-medium',
        style ? undefined : 'oas:border oas:bg-muted oas:text-foreground',
        missing && 'oas:border-dashed oas:bg-transparent oas:text-muted-foreground',
        onRemove && 'oas:pr-1',
        className,
      )}
    >
      {icon}
      <span className="oas:truncate">{name}</span>
      {onRemove ? (
        <button
          type="button"
          aria-label={`Remove ${name}`}
          onClick={onRemove}
          className="oas:inline-flex oas:size-4 oas:shrink-0 oas:cursor-pointer oas:items-center oas:justify-center oas:rounded-full oas:opacity-60 oas:outline-none oas:transition-opacity oas:hover:opacity-100 oas:focus-visible:opacity-100 oas:focus-visible:ring-2 oas:focus-visible:ring-current"
        >
          <XIcon aria-hidden className="oas:size-3" />
        </button>
      ) : null}
    </span>
  );
}
