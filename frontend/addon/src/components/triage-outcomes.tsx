import {
  captionClassName,
  EmptyState,
  Inline,
  QueryState,
  SectionCard,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Stack,
  StatCard,
  StatGroup,
  Subsection,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  ToggleGroup,
  ToggleGroupItem,
} from "@oakestra/ui";
import { ListChecksIcon } from "lucide-react";
import { useState } from "react";

import {
  type LabelOutcome,
  type TriageOutcomes,
  type TriageOutcomeSummary,
  useWorkflowOutcomes,
  type Workflow,
} from "../api";
import { formatPercent } from "../lib";
import { ProbabilityBars } from "./probability-bars";

const WINDOWS = [30, 90] as const;
const WORST_LABELS = 5;

const share = (part: number, whole: number) => (whole > 0 ? part / whole : 0);
const plural = (n: number, one: string, many: string) =>
  `${n} ${n === 1 ? one : many}`;

function Headlines({ summary }: { summary: TriageOutcomeSummary }) {
  const {
    labels,
    assignee,
    issue_type: issueType,
    duplicates,
    reactions,
  } = summary;
  return (
    // Up to seven tiles: one row of all of them would be too narrow to read, so they wrap by four.
    <StatGroup
      role="group"
      aria-label="Headline numbers"
      className="oas:lg:grid-flow-row oas:lg:grid-cols-4"
    >
      {labels.set > 0 ? (
        <StatCard
          label="Labels kept"
          value={formatPercent(share(labels.kept, labels.set))}
          hint={`${labels.kept}/${labels.set} labels it set`}
        />
      ) : null}
      {labels.suggested > 0 ? (
        <StatCard
          label="Suggestions adopted"
          value={formatPercent(share(labels.adopted, labels.suggested))}
          hint={`${labels.adopted}/${labels.suggested} labels it suggested`}
        />
      ) : null}
      <StatCard
        label="Labels it missed"
        value={String(labels.missed)}
        hint="Added by people, not named by triage"
      />
      <StatCard
        label="Reactions"
        value={`${reactions.up} up, ${reactions.down} down`}
        hint="On triage comments"
      />
      {assignee.set > 0 ? (
        <StatCard
          label="Assignee kept"
          value={`${assignee.kept}/${assignee.set}`}
          hint={
            assignee.changed > 0
              ? `${assignee.changed} changed by people`
              : undefined
          }
        />
      ) : null}
      {issueType.set > 0 ? (
        <StatCard
          label="Issue type kept"
          value={`${issueType.kept}/${issueType.set}`}
          hint={
            issueType.changed > 0
              ? `${issueType.changed} changed by people`
              : undefined
          }
        />
      ) : null}
      {duplicates.jobs_with_duplicates > 0 ? (
        <StatCard
          label="Duplicates confirmed"
          value={`${duplicates.closed_as_duplicate}/${duplicates.jobs_with_duplicates}`}
          hint="Triages that named duplicates, later closed as one"
        />
      ) : null}
    </StatGroup>
  );
}

function WorstLabels({ labels }: { labels: LabelOutcome[] }) {
  const rows = labels
    .filter((l) => l.removed + l.missed + l.ignored > 0)
    .slice(0, WORST_LABELS);
  if (rows.length === 0) return null;
  return (
    <Subsection title="Labels people corrected most">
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
      <p className={captionClassName}>
        A label that is often removed or missed is a good candidate for a label
        instruction in the settings of the workflow.
      </p>
    </Subsection>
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
          : "No labels",
    };
  };
  return (
    <Subsection title="Fast and Thorough">
      <ProbabilityBars
        label="Labels kept, Fast and Thorough"
        bars={[column("Fast", fast), column("Thorough", thorough)]}
      />
    </Subsection>
  );
}

function Body({ data, days }: { data: TriageOutcomes; days: number }) {
  const { summary } = data;
  if (!summary) {
    return (
      <EmptyState
        size="sm"
        data-testid="outcomes-empty"
        icon={<ListChecksIcon />}
        title={`No checked triages in the last ${days} days`}
        description={`Each triage is checked once, ${plural(data.delay_days, "day", "days")} after it was posted, to see whether people kept its labels, assignee and type.${
          data.pending > 0
            ? ` ${plural(data.pending, "triage is", "triages are")} waiting to be checked.`
            : ""
        }`}
      />
    );
  }
  return (
    <Stack>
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
    </Stack>
  );
}

/** Whether people kept what a workflow's triage steps did, over the last 30 or 90 days, for one repository at a time. */
export function TriageOutcomesSection({
  workflow,
  repositories,
}: {
  workflow: Workflow;
  /** The repositories the workflow runs on. */
  repositories: { id: string; full_name: string }[];
}) {
  const [days, setDays] = useState<number>(WINDOWS[0]);
  const [picked, setPicked] = useState('');
  const repositoryId = picked || repositories[0]?.id || '';
  const outcomes = useWorkflowOutcomes(workflow.id, repositoryId, days);
  if (repositories.length === 0) return null;
  return (
    <SectionCard
      title="How triage did"
      description="Whether people kept the labels, assignee and type that triage set."
      actions={
        <Inline gap="sm">
          {repositories.length > 1 ? (
            <Select value={repositoryId} onValueChange={setPicked}>
              <SelectTrigger className="oas:w-48" aria-label="Repository of the results">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {repositories.map((r) => (
                  <SelectItem key={r.id} value={r.id}>
                    {r.full_name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          ) : null}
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
        </Inline>
      }
    >
      <QueryState query={outcomes} scope="section" errorTitle="Could not load the triage results">
        {(data) => {
          const windows = data.windows.filter((w) => w.uses === 'triage');
          return windows.length === 0 ? (
            <EmptyState size="sm" icon={<ListChecksIcon />} title="No triage step" description="This workflow has no step that triages." />
          ) : (
            <Stack>
              {windows.map((w) => (
                <Stack key={w.step_id}>
                  {windows.length > 1 ? <p className="oas:text-sm oas:font-medium">Step {w.step_id}</p> : null}
                  <Body data={{ days: data.days, delay_days: data.delay_days, pending: w.pending, summary: w.summary as TriageOutcomeSummary | null }} days={days} />
                  {w.before_workflows > 0 ? (
                    <p className={captionClassName}>{plural(w.before_workflows, 'of the checked triage', 'of the checked triages')} ran before workflows replaced the fixed features.</p>
                  ) : null}
                </Stack>
              ))}
            </Stack>
          );
        }}
      </QueryState>
    </SectionCard>
  );
}
