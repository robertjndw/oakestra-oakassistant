import { Textarea } from '@oakestra/ui';
import { lazy, Suspense } from 'react';

export interface YamlEditorProps {
  value: string;
  onChange: (text: string) => void;
  readOnly?: boolean;
  /** The accessible name of the text field. */
  label: string;
  className?: string;
  /**
   * 'auto' loads the highlighting editor, except under the test runner where jsdom has no layout and the
   * suites drive a plain field; 'plain' and 'code' force one or the other.
   */
  engine?: 'auto' | 'plain' | 'code';
}

// Kept out of the main bundle: only the YAML view pays for CodeMirror.
const YamlCodeEditor = lazy(() => import('./yaml-code-editor'));

function PlainField({ value, onChange, readOnly, label }: YamlEditorProps) {
  return (
    <Textarea
      aria-label={label}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      readOnly={readOnly}
      spellCheck={false}
      autoCapitalize="off"
      autoComplete="off"
      className="oas:h-full oas:min-h-0 oas:resize-none oas:rounded-none oas:border-0 oas:font-mono oas:text-xs oas:shadow-none oas:focus-visible:ring-0"
    />
  );
}

export function YamlEditor({ engine = 'auto', className = '', ...props }: YamlEditorProps) {
  const plain = engine === 'plain' || (engine === 'auto' && import.meta.env.MODE === 'test');
  return (
    <div
      // No border of its own: it fills the editor's box, which has one, so focus shows as a ring inside it.
      className={`${className} oas:overflow-hidden oas:bg-background oas:focus-within:ring-2 oas:focus-within:ring-inset oas:focus-within:ring-ring/50 ${props.readOnly ? 'oas:bg-muted/40' : ''}`}
    >
      {plain ? (
        <PlainField {...props} />
      ) : (
        <Suspense fallback={<PlainField {...props} readOnly />}>
          <YamlCodeEditor {...props} />
        </Suspense>
      )}
    </div>
  );
}
