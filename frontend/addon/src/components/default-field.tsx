import { NumberField, type NumberFieldProps } from '@oakestra/ui/form';
import { useWatch } from 'react-hook-form';

/**
 * A NumberField whose "Reset to default" button only shows while the value is off its default.
 * The shared field shows the button whenever `resetTo` is set, which on a page of a dozen
 * numbers means a dozen buttons that do nothing.
 */
export function DefaultNumberField({
  def,
  defLabel,
  ...props
}: Omit<NumberFieldProps, 'resetTo' | 'resetLabel'> & {
  /** The default; `null` for one that is an empty value ("Automatic"). Undefined offers no reset. */
  def: number | null | undefined;
  /** How the default reads in the button; the number and unit by default. */
  defLabel?: string;
}) {
  const value: unknown = useWatch({ name: props.name });
  const off = def !== undefined && value !== def;
  const shown = defLabel ?? `${def?.toLocaleString('en') ?? ''}${props.unit ? ` ${props.unit}` : ''}`;
  return <NumberField {...props} resetTo={off ? def : undefined} resetLabel={off ? `Reset to default (${shown})` : undefined} />;
}
