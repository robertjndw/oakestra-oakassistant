import { Button, Textarea } from '@oakestra/ui';
import { SendIcon } from 'lucide-react';
import type { Ref } from 'react';

const PLACEHOLDER = 'When an issue gets the bug label, analyse it and post what you found to the team chat';

/** Enter sends and Shift+Enter starts a new line. */
export function Composer({ value, onChange, onSend, disabled, inputRef, followUp }: { value: string; onChange: (text: string) => void; onSend: () => void; disabled?: boolean; inputRef?: Ref<HTMLTextAreaElement>; followUp: boolean }) {
  return (
    <form
      className="oas:flex oas:items-end oas:gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        onSend();
      }}
    >
      <Textarea
        ref={inputRef}
        aria-label="Message to the assistant"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            if (!disabled) onSend();
          }
        }}
        disabled={disabled}
        rows={2}
        maxLength={8000}
        placeholder={followUp ? 'Ask for a change, or answer above' : PLACEHOLDER}
        className="oas:max-h-40 oas:min-h-0 oas:flex-1 oas:resize-none oas:text-sm"
      />
      <Button type="submit" size="icon" aria-label="Send" disabled={disabled || value.trim() === ''}>
        <SendIcon aria-hidden />
      </Button>
    </form>
  );
}
