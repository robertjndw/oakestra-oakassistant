import { Button } from '@oakestra/ui';
import { Trash2Icon } from 'lucide-react';

import { useDesigner } from '../context';
import { removeTrigger } from '../model';

export function DeleteTriggerButton({ index }: { index: number }) {
  const { def, actions } = useDesigner();
  return (
    <Button
      type="button"
      variant="outline"
      size="sm"
      className="oas:self-start"
      onClick={() => {
        const next = removeTrigger(def, index);
        if (next) {
          actions.change(next);
          actions.select(undefined);
        }
      }}
    >
      <Trash2Icon aria-hidden /> Delete this trigger
    </Button>
  );
}
