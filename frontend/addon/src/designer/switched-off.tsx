import { Button } from '@oakestra/ui';
import { EyeIcon, EyeOffIcon } from 'lucide-react';

/** Shows or hides the steps the settings switch off; absent when there are none. */
export function SwitchedOffToggle({ count, shown, onChange }: { count: number; shown: boolean; onChange: (shown: boolean) => void }) {
  if (count === 0) return null;
  const words = count === 1 ? 'switched-off step' : 'switched-off steps';
  return (
    <Button type="button" variant="ghost" size="sm" aria-pressed={shown} onClick={() => onChange(!shown)} className="oas:ml-auto">
      {shown ? <EyeOffIcon aria-hidden /> : <EyeIcon aria-hidden />}
      {shown ? `Hide ${count} ${words}` : `Show ${count} ${words}`}
    </Button>
  );
}
