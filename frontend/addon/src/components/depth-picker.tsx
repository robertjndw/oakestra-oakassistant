import { useAddonPath } from '@oakestra/dashboard-sdk';
import { InlineCode, SettingRow, ToggleGroup, ToggleGroupItem } from '@oakestra/ui';
import { SegmentedField } from '@oakestra/ui/form';
import { useWatch } from 'react-hook-form';
import { Link } from 'react-router';

import { inlineLinkClassName } from '../lib';

export type Depth = 'fast' | 'thorough';

const HELP: Record<Depth, string> = {
  fast: 'A decision model picks type, labels and duplicates in seconds. No summary from the code, no area and no assignee.',
  thorough: 'Your language model reads the code. It adds the affected area and an assignee, and takes a few minutes.',
};

const asDepth = (value: unknown): Depth => (value === 'thorough' ? 'thorough' : 'fast');

/** What will actually run, which is not always what is stored. */
function Engine({ depth, decisionModel }: { depth: Depth; decisionModel?: string }) {
  const path = useAddonPath();
  let line: React.ReactNode;
  if (!decisionModel) {
    line = (
      <>
        Runs: Thorough. No decision model is set up, so Fast is not available yet.{' '}
        <Link to={path('llm-endpoints')} className={inlineLinkClassName}>
          Set one up
        </Link>
        .
      </>
    );
  } else if (depth === 'fast') {
    line = (
      <>
        Runs: Fast, with decision model <InlineCode>{decisionModel}</InlineCode>.
      </>
    );
  } else {
    line = (
      <>
        Runs: Thorough. Labels and type still come from <InlineCode>{decisionModel}</InlineCode> first.
      </>
    );
  }
  return (
    <>
      {HELP[decisionModel ? depth : 'thorough']}
      <span className="oas:mt-1 oas:block oas:text-foreground" data-testid="depth-engine">
        {line}
      </span>
    </>
  );
}

function BoundEngine({ name, decisionModel }: { name: string; decisionModel: string }) {
  const depth = asDepth(useWatch({ name }));
  return <Engine depth={depth} decisionModel={decisionModel} />;
}

/**
 * Fast or Thorough triage. Fast needs a decision model; without one the backend runs Thorough
 * whatever is stored, so the row shows that instead of a choice that has no effect, and leaves
 * the stored value alone.
 */
export function DepthField({ name, decisionModel, readOnly }: { name: string; decisionModel?: string; readOnly: boolean }) {
  if (decisionModel) {
    return (
      <SegmentedField
        name={name}
        label="Depth"
        description={<BoundEngine name={name} decisionModel={decisionModel} />}
        options={[
          { value: 'fast', label: 'Fast' },
          { value: 'thorough', label: 'Thorough' },
        ]}
      />
    );
  }
  return (
    <SettingRow label="Depth" description={<Engine depth="thorough" />} readOnlyValue={readOnly ? 'Thorough' : undefined}>
      {(control) => (
        <ToggleGroup type="single" variant="outline" id={control.id} aria-labelledby={`${control.id}-label`} aria-describedby={control['aria-describedby']} value="thorough">
          <ToggleGroupItem value="fast" className="oas:flex-none oas:px-3" disabled>
            Fast
          </ToggleGroupItem>
          <ToggleGroupItem value="thorough" className="oas:flex-none oas:px-3" disabled>
            Thorough
          </ToggleGroupItem>
        </ToggleGroup>
      )}
    </SettingRow>
  );
}

/** Who decides how severe a bug is, in one line. */
export function SeverityLine({ decisionModel }: { decisionModel?: string }) {
  return (
    <p className="oas:text-sm oas:text-muted-foreground">
      Severity: decided by {decisionModel ? <InlineCode>{decisionModel}</InlineCode> : 'your language model'}
    </p>
  );
}
