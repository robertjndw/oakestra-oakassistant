import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Field, FieldLabel, ToggleGroup, ToggleGroupItem, Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@oakestra/ui';
import { Link } from 'react-router';

export type Depth = 'fast' | 'thorough';

const HELP: Record<Depth, string> = {
  fast: 'A decision model picks type, labels and duplicates in seconds. No summary from the code, no area and no assignee.',
  thorough: 'Your language model reads the code. It adds the affected area and an assignee, and takes a few minutes.',
};

export const asDepth = (value: unknown): Depth => (value === 'thorough' ? 'thorough' : 'fast');

/**
 * Fast or Thorough triage, and what will actually run. Fast needs a decision model; without one
 * the backend runs Thorough whatever is stored, so the toggle shows that instead of a choice that
 * has no effect.
 */
export function DepthPicker({
  value,
  onChange,
  decisionModel,
  disabled,
  id,
}: {
  value: Depth;
  onChange: (depth: Depth) => void;
  /** The model that provides decisions; undefined when none is set up. */
  decisionModel?: string;
  disabled?: boolean;
  id: string;
}) {
  const path = useAddonPath();
  const shown: Depth = decisionModel ? value : 'thorough';
  const setUp = (
    <Link to={path('llm-endpoints')} className="oas:underline">
      Set one up
    </Link>
  );
  let line: React.ReactNode;
  if (!decisionModel) {
    line = <>Runs: Thorough. No decision model is set up, so Fast is not available yet. {setUp} &rarr;</>;
  } else if (shown === 'fast') {
    line = (
      <>
        Runs: Fast, with decision model <code>{decisionModel}</code>
      </>
    );
  } else {
    line = (
      <>
        Runs: Thorough. Labels and type still come from <code>{decisionModel}</code> first.
      </>
    );
  }
  return (
    <Field>
      <FieldLabel htmlFor={id}>Depth</FieldLabel>
      <TooltipProvider>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          aria-label="Depth"
          id={id}
          value={shown}
          disabled={disabled}
          onValueChange={(next) => next && onChange(next as Depth)}
          className="oas:w-fit"
        >
          {decisionModel ? (
            <ToggleGroupItem value="fast" className="oas:px-4">
              Fast
            </ToggleGroupItem>
          ) : (
            <Tooltip>
              <TooltipTrigger asChild>
                <span tabIndex={0}>
                  <ToggleGroupItem value="fast" className="oas:px-4" disabled>
                    Fast
                  </ToggleGroupItem>
                </span>
              </TooltipTrigger>
              <TooltipContent>Fast needs a decision model. Set one up on the Models page.</TooltipContent>
            </Tooltip>
          )}
          <ToggleGroupItem value="thorough" className="oas:px-4">
            Thorough
          </ToggleGroupItem>
        </ToggleGroup>
      </TooltipProvider>
      <p className="oas:text-sm oas:text-muted-foreground">{HELP[shown]}</p>
      <p className="oas:text-sm" data-testid="depth-engine">
        {line}
      </p>
    </Field>
  );
}

/** Who decides how severe a bug is, in one line. */
export function SeverityLine({ decisionModel }: { decisionModel?: string }) {
  return (
    <p className="oas:text-sm oas:text-muted-foreground">
      Severity: decided by {decisionModel ? <code>{decisionModel}</code> : 'your language model'}
    </p>
  );
}
