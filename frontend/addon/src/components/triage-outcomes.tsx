import {
  Separator,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  ToggleGroup,
  ToggleGroupItem,
} from "@oakestra/ui";
import { useState } from "react";

import {
  type LabelOutcome,
  type TriageOutcomes,
  type TriageOutcomeSummary,
  useTriageOutcomes,
} from "../api";
import { formatPercent } from "../lib";
import { BackendErrorAlert } from "./backend-error";
import { ProbabilityBars } from "./probability-bars";

const WINDOWS = [30, 90] as const;
const WORST_LABELS = 5;

const share = (part: number, whole: number) => (whole > 0 ? part / whole : 0);
const plural = (n: number, one: string, many: string) =>
  `${n} ${n === 1 ? one : many}`;

function Stat({
  label,
  value,
  detail,
}: {
  label: string;
  value: string;
  detail?: string;
}) {
  return (
    <div className="oas:rounded-lg oas:border oas:px-3 oas:py-2">
      <dt className="oas:text-xs oas:text-muted-foreground">{label}</dt>
      <dd className="oas:text-lg oas:font-semibold oas:tabular-nums">
        {value}
      </dd>
      {detail ? (
        <dd className="oas:text-xs oas:text-muted-foreground">{detail}</dd>
      ) : null}
    </div>
  );
}

function Headlines({ summary }: { summary: TriageOutcomeSummary }) {
  const {
    labels,
    assignee,
    issue_type: issueType,
    duplicates,
    reactions,
  } = summary;
  return (
    <dl
      className="oas:grid oas:gap-2 oas:sm:grid-cols-2"
      aria-label="Headline numbers"
    >
      {labels.set > 0 ? (
        <Stat
          label="Labels kept"
          value={formatPercent(share(labels.kept, labels.set))}
          detail={`${labels.kept} of ${labels.set} labels it set`}
        />
      ) : null}
      {labels.suggested > 0 ? (
        <Stat
          label="Suggestions adopted"
          value={formatPercent(share(labels.adopted, labels.suggested))}
          detail={`${labels.adopted} of ${labels.suggested} labels it suggested`}
        />
      ) : null}
      <Stat
        label="Labels it missed"
        value={String(labels.missed)}
        detail="added by people, not named by triage"
      />
      <Stat
        label="Reactions"
        value={`${reactions.up} up, ${reactions.down} down`}
        detail="on triage comments"
      />
      {assignee.set > 0 ? (
        <Stat
          label="Assignee kept"
          value={`${assignee.kept} of ${assignee.set}`}
          detail={
            assignee.changed > 0
              ? `${assignee.changed} changed by people`
              : undefined
          }
        />
      ) : null}
      {issueType.set > 0 ? (
        <Stat
          label="Issue type kept"
          value={`${issueType.kept} of ${issueType.set}`}
          detail={
            issueType.changed > 0
              ? `${issueType.changed} changed by people`
              : undefined
          }
        />
      ) : null}
      {duplicates.jobs_with_duplicates > 0 ? (
        <Stat
          label="Duplicates confirmed"
          value={`${duplicates.closed_as_duplicate} of ${duplicates.jobs_with_duplicates}`}
          detail="triages that named duplicates, later closed as one"
        />
      ) : null}
    </dl>
  );
}

function WorstLabels({ labels }: { labels: LabelOutcome[] }) {
  const rows = labels
    .filter((l) => l.removed + l.missed + l.ignored > 0)
    .slice(0, WORST_LABELS);
  if (rows.length === 0) return null;
  return (
    <div className="oas:space-y-2">
      <h4 className="oas:text-sm oas:font-medium">
        Labels people corrected most
      </h4>
      <div className="oas:rounded-lg oas:border">
        <Table aria-label="Labels people corrected most">
          <TableHeader>
            <TableRow>
              <TableHead>Label</TableHead>
              <TableHead className="oas:text-right">Set</TableHead>
              <TableHead className="oas:text-right">Removed</TableHead>
              <TableHead className="oas:text-right">Suggested</TableHead>
              <TableHead className="oas:text-right">Adopted</TableHead>
              <TableHead className="oas:text-right">Missed</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((l) => (
              <TableRow key={l.name}>
                <TableCell
                  className="oas:max-w-40 oas:truncate oas:font-mono oas:text-xs"
                  title={l.name}
                >
                  {l.name}
                </TableCell>
                <TableCell className="oas:text-right oas:tabular-nums">
                  {l.set}
                </TableCell>
                <TableCell className="oas:text-right oas:tabular-nums">
                  {l.removed}
                </TableCell>
                <TableCell className="oas:text-right oas:tabular-nums">
                  {l.suggested}
                </TableCell>
                <TableCell className="oas:text-right oas:tabular-nums">
                  {l.adopted}
                </TableCell>
                <TableCell className="oas:text-right oas:tabular-nums">
                  {l.missed}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      <p className="oas:text-xs oas:text-muted-foreground">
        A label that is often removed or missed is a good candidate for a label
        instruction in the triage options on the Settings tab.
      </p>
    </div>
  );
}

function Depths({ byDepth }: { byDepth: TriageOutcomeSummary["by_depth"] }) {
  const { fast, thorough } = byDepth;
  if (!fast || !thorough || fast.jobs === 0 || thorough.jobs === 0) return null;
  const column = (name: string, d: typeof fast) => {
    const decided = d.labels.set + d.labels.suggested;
    const kept = d.labels.kept + d.labels.adopted;
    return {
      label: `${name}, ${plural(d.jobs, "triage", "triages")}`,
      value: share(kept, decided),
      note:
        decided > 0
          ? `${formatPercent(share(kept, decided))} kept, ${d.labels.missed} missed`
          : "no labels",
    };
  };
  return (
    <div className="oas:space-y-2">
      <h4 className="oas:text-sm oas:font-medium">Fast and Thorough</h4>
      <ProbabilityBars
        label="Labels kept, Fast and Thorough"
        bars={[column("Fast", fast), column("Thorough", thorough)]}
      />
    </div>
  );
}

function Body({ data, days }: { data: TriageOutcomes; days: number }) {
  const { summary } = data;
  if (!summary) {
    return (
      <div
        className="oas:space-y-1 oas:text-sm oas:text-muted-foreground"
        data-testid="outcomes-empty"
      >
        <p>No checked triages in the last {days} days yet.</p>
        <p>
          Each triage is checked once, {plural(data.delay_days, "day", "days")}{" "}
          after it was posted, to see whether people kept its labels, assignee
          and type.
        </p>
        {data.pending > 0 ? (
          <p>
            {plural(data.pending, "triage is", "triages are")} waiting to be
            checked.
          </p>
        ) : null}
      </div>
    );
  }
  return (
    <div className="oas:space-y-4">
      <p className="oas:text-sm oas:text-muted-foreground">
        Based on {plural(summary.jobs, "triage", "triages")} checked{" "}
        {plural(data.delay_days, "day", "days")} after posting.
        {data.pending > 0
          ? ` ${plural(data.pending, "more is", "more are")} still waiting.`
          : ""}
      </p>
      <Headlines summary={summary} />
      <Depths byDepth={summary.by_depth} />
      <WorstLabels labels={summary.per_label} />
    </div>
  );
}

/** Whether people kept what issue triage did, over the last 30 or 90 days. */
export function TriageOutcomesSection({
  repositoryId,
  triageOn,
}: {
  repositoryId: string;
  triageOn: boolean;
}) {
  const [days, setDays] = useState<number>(WINDOWS[0]);
  const outcomes = useTriageOutcomes(repositoryId, days);
  // With triage off, only history is worth a section; an error there would just be noise.
  if (
    !triageOn &&
    !(outcomes.data?.summary || (outcomes.data?.pending ?? 0) > 0)
  )
    return null;
  return (
    <>
      <Separator />
      <section className="oas:space-y-3" aria-labelledby="repo-outcomes">
        <div className="oas:flex oas:items-center oas:justify-between">
          <h3 id="repo-outcomes" className="oas:text-sm oas:font-semibold">
            How triage did
          </h3>
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            aria-label="Time window"
            value={String(days)}
            onValueChange={(next) => next && setDays(Number(next))}
          >
            {WINDOWS.map((w) => (
              <ToggleGroupItem key={w} value={String(w)} className="oas:px-3">
                {w} days
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
        </div>
        {outcomes.isPending ? (
          <p className="oas:text-sm oas:text-muted-foreground">Loading...</p>
        ) : null}
        {outcomes.isError ? (
          <BackendErrorAlert
            title="Could not load the triage results"
            error={outcomes.error}
          />
        ) : null}
        {outcomes.data ? <Body data={outcomes.data} days={days} /> : null}
      </section>
    </>
  );
}
