import { Stack, Subsection } from '@oakestra/ui';

import type { DecisionVerifyResult } from '../api';
import { CheckList } from './checks';
import { ProbabilityBars } from './probability-bars';

/** The outcome of a decision model check: the checks (the decision check names the time and route) and the sample answer. */
export function DecisionResult({ result }: { result: DecisionVerifyResult }) {
  return (
    <Stack gap="sm">
      <CheckList checks={result.checks} />
      {result.sample && result.sample.answers.length > 0 ? (
        <Subsection title="Sample answer" description={result.sample.question}>
          <ProbabilityBars
            label="Sample answer"
            bars={[...result.sample.answers].sort((a, b) => b.probability - a.probability).map((a) => ({ label: a.label, value: a.probability }))}
          />
        </Subsection>
      ) : null}
    </Stack>
  );
}
