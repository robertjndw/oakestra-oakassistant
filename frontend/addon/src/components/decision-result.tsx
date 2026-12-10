import type { DecisionVerifyResult } from '../api';
import { CheckList } from './checks';
import { ProbabilityBars } from './probability-bars';

/** The outcome of a decision model check: the checks (the decision check names the time and route) and the sample answer. */
export function DecisionResult({ result }: { result: DecisionVerifyResult }) {
  return (
    <div className="oas:space-y-3">
      <CheckList checks={result.checks} />
      {result.sample && result.sample.answers.length > 0 ? (
        <div className="oas:space-y-2 oas:rounded-lg oas:border oas:bg-muted/30 oas:p-3">
          <p className="oas:text-sm oas:font-medium">{result.sample.question}</p>
          <ProbabilityBars
            label="Sample answer"
            bars={[...result.sample.answers].sort((a, b) => b.probability - a.probability).map((a) => ({ label: a.label, value: a.probability }))}
          />
        </div>
      ) : null}
    </div>
  );
}
