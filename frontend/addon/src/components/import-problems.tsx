import { usePreference } from '@oakestra/dashboard-sdk';
import { Alert, AlertDescription, AlertTitle, Button, InlineCode } from '@oakestra/ui';
import { TriangleAlertIcon, XIcon } from 'lucide-react';

import { useImportState } from '../api';

/**
 * What the one-off import of the old features could not carry over. It is a one-time report, so it can
 * be dismissed; the dismissal is per browser and names the report's time, so a later import is shown again.
 */
export function ImportProblems() {
  const state = useImportState();
  const report = state.data?.report;
  const [dismissed, setDismissed] = usePreference<number>('workflows.import.dismissed', 0);
  if (!report || report.problems.length === 0 || dismissed === report.at) return null;
  return (
    <Alert variant="warning">
      <TriangleAlertIcon aria-hidden />
      <AlertTitle className="oas:flex oas:items-start oas:justify-between oas:gap-2">
        Some settings could not be carried over to workflows
        <Button variant="ghost" size="icon-xs" aria-label="Dismiss this notice" onClick={() => setDismissed(report.at)}>
          <XIcon aria-hidden />
        </Button>
      </AlertTitle>
      <AlertDescription>
        <p>The fixed features were replaced by workflows. These could not be mapped, so check them in the workflows.</p>
        <ul aria-label="Import problems" className="oas:mt-2 oas:space-y-1">
          {report.problems.map((p, i) => (
            <li key={`${p.repository_id}-${p.feature}-${p.issue ?? ''}-${i}`}>
              <InlineCode>{p.repository}</InlineCode> {p.message}
            </li>
          ))}
        </ul>
      </AlertDescription>
    </Alert>
  );
}
