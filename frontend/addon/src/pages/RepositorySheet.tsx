import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  ConfirmDialog,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Separator,
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  Switch,
  Textarea,
} from '@oakestra/ui';
import { LoaderCircleIcon, PlayIcon, TriangleAlertIcon } from 'lucide-react';
import { useState } from 'react';

import {
  type FeatureOptions,
  type Repository,
  type RepositoryPatch,
  useDeleteRepository,
  useFeatures,
  useJobs,
  useLLMEndpoints,
  useUpdateRepository,
  useVerifyRepository,
} from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { CheckList } from '../components/checks';
import { ModePicker, type ModeMap, modesOfRepository, modesToPayload } from '../components/mode-picker';
import { asDepth, DepthPicker, SeverityLine } from '../components/depth-picker';
import { effectiveOptions, FeatureOptionsForm, optionsPatch } from '../components/feature-options';
import { TriageOutcomesSection } from '../components/triage-outcomes';
import { RunJobForm } from '../components/run-job-form';
import { errorFor, formatRelative, formLevelError, JobStateBadge } from '../lib';

const DEFAULT_ENDPOINT = '__default';

function RecentJobs({ repositoryId }: { repositoryId: string }) {
  const jobs = useJobs({ repositoryId });
  const features = useFeatures();
  if (jobs.isPending) return <p className="oas:text-sm oas:text-muted-foreground">Loading...</p>;
  if (jobs.isError) return <BackendErrorAlert title="Could not load the jobs" error={jobs.error} />;
  if (jobs.data.length === 0) {
    return <p className="oas:text-sm oas:text-muted-foreground">No jobs yet. They appear as soon as a pull request or issue needs attention.</p>;
  }
  return (
    <ul className="oas:divide-y oas:rounded-lg oas:border" aria-label="Recent jobs">
      {jobs.data.slice(0, 5).map((job) => (
        <li key={job.id} className="oas:flex oas:items-center oas:gap-3 oas:px-3 oas:py-2 oas:text-sm">
          <JobStateBadge state={job.state} />
          <span className="oas:min-w-0 oas:flex-1 oas:truncate">
            {features.data?.find((f) => f.id === job.feature)?.label ?? job.feature} on #{job.subject.number}
            {job.dry_run ? ' (dry run)' : ''}
          </span>
          <span className="oas:text-muted-foreground">{formatRelative(job.created_at)}</span>
        </li>
      ))}
    </ul>
  );
}

/** Everything about one repository, with the form to change it. Remounts per repository. */
export function RepositorySheet({
  repository,
  admin,
  onClose,
}: {
  repository: Repository;
  admin: boolean;
  onClose: () => void;
}) {
  const features = useFeatures();
  const endpoints = useLLMEndpoints();
  const update = useUpdateRepository();
  const remove = useDeleteRepository();
  const verify = useVerifyRepository();
  const decisionModel = endpoints.data?.find((e) => e.decision_model)?.decision_model || undefined;
  const [modes, setModes] = useState<ModeMap>(() => modesOfRepository(repository.features));
  // Options as edited, only for the features that were touched; the rest follows the repository.
  const [optionDrafts, setOptionDrafts] = useState<Record<string, FeatureOptions>>({});
  const [interval, setIntervalText] = useState(repository.poll_interval_seconds ? String(repository.poll_interval_seconds) : '');
  const [endpointId, setEndpointId] = useState(repository.llm_endpoint_id || DEFAULT_ENDPOINT);
  const [model, setModel] = useState(repository.model);
  const [reproduce, setReproduce] = useState(repository.reproduction_enabled);
  const [setupCommand, setSetupCommand] = useState(repository.setup_command);
  const [testCommand, setTestCommand] = useState(repository.test_command);
  const [notes, setNotes] = useState(repository.agent_notes);
  const [cluster, setCluster] = useState(repository.placement_cluster);
  const [node, setNode] = useState(repository.placement_node);
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [running, setRunning] = useState(false);
  const readOnly = !admin;
  const error = (field: string) => (localError?.field === field ? localError.message : errorFor(update.error, field));

  function save(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    let poll: number | null = null;
    if (interval.trim()) {
      poll = Number(interval);
      if (!Number.isInteger(poll) || poll < 15) {
        setLocalError({ field: 'poll_interval_seconds', message: 'Use a whole number of seconds, 15 or more. Leave it empty for the default.' });
        document.getElementById('repo-poll')?.focus();
        return;
      }
    }
    const featureList = features.data ?? [];
    const payload: NonNullable<RepositoryPatch['features']> = modesToPayload(modes);
    for (const feature of featureList) {
      const options = optionsPatch(feature.default_options, repository.features[feature.id]?.options, optionDrafts[feature.id]);
      if (options !== undefined) payload[feature.id] = { ...payload[feature.id], options };
    }
    const patch: RepositoryPatch = {
      features: payload,
      poll_interval_seconds: poll,
      llm_endpoint_id: endpointId === DEFAULT_ENDPOINT ? '' : endpointId,
      model: model.trim(),
      reproduction_enabled: reproduce,
      setup_command: setupCommand,
      test_command: testCommand,
      agent_notes: notes,
      placement_cluster: cluster.trim(),
      placement_node: node.trim(),
    };
    update.mutate({ id: repository.id, patch }, { onSuccess: () => setOptionDrafts({}) });
  }

  const known = ['poll_interval_seconds', 'model', 'setup_command', 'test_command', 'agent_notes', 'placement_cluster', 'placement_node'];

  return (
    <Sheet open onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="oas:w-full oas:overflow-y-auto oas:sm:max-w-xl">
        <SheetHeader>
          <SheetTitle>{repository.full_name}</SheetTitle>
          <SheetDescription>
            {readOnly ? 'Only an administrator can change these settings.' : 'Changes apply from the next check of the repository.'}
          </SheetDescription>
        </SheetHeader>
        <div className="oas:space-y-6 oas:px-4 oas:pb-6">
          <form onSubmit={save} noValidate className="oas:space-y-6">
            <FieldGroup className="oas:gap-6">
              <BackendErrorAlert
                title="Could not save the repository"
                error={formLevelError(update.error, ...known, ...Object.keys(modes).map((m) => `features.${m}`), ...(features.data ?? []).map((f) => `features.${f.id}.options`))}
              />
              <section className="oas:space-y-3" aria-labelledby="repo-features">
                <h3 id="repo-features" className="oas:text-sm oas:font-semibold">
                  Features
                </h3>
                {features.data ? (
                  <ModePicker
                    features={features.data}
                    value={modes}
                    onChange={setModes}
                    disabled={readOnly}
                    idPrefix="repo-mode"
                    renderExtra={(feature, mode) => {
                      const values = optionDrafts[feature.id] ?? effectiveOptions(feature.default_options, repository.features[feature.id]?.options);
                      const change = (next: FeatureOptions) => setOptionDrafts((d) => ({ ...d, [feature.id]: next }));
                      return (
                        <>
                          {feature.id === 'issue_triage' ? (
                            <DepthPicker
                              id="repo-depth"
                              value={asDepth(values.depth)}
                              onChange={(depth) => change({ ...values, depth })}
                              decisionModel={decisionModel}
                              disabled={readOnly}
                            />
                          ) : null}
                          {feature.id === 'bug_enrichment' ? <SeverityLine decisionModel={decisionModel} /> : null}
                          <FeatureOptionsForm
                            feature={feature}
                            mode={mode}
                            idPrefix={`repo-opt-${feature.id}`}
                            disabled={readOnly}
                            values={values}
                            error={errorFor(update.error, `features.${feature.id}.options`)}
                            onChange={change}
                          />
                        </>
                      );
                    }}
                  />
                ) : null}
              </section>
              <Separator />
              <Field data-invalid={!!error('poll_interval_seconds')}>
                <FieldLabel htmlFor="repo-poll">How often to look for news (seconds)</FieldLabel>
                <Input
                  id="repo-poll"
                  inputMode="numeric"
                  value={interval}
                  onChange={(e) => setIntervalText(e.target.value)}
                  placeholder="Default from the settings"
                  disabled={readOnly}
                  aria-invalid={!!error('poll_interval_seconds')}
                />
                <FieldDescription>
                  OakAssistant asks GitHub regularly whether there is a new pull request, issue or comment. 15 seconds is the lowest value.
                </FieldDescription>
                <FieldError>{error('poll_interval_seconds')}</FieldError>
              </Field>
              <Field>
                <FieldLabel htmlFor="repo-endpoint">Language model server</FieldLabel>
                <Select value={endpointId} onValueChange={setEndpointId} disabled={readOnly}>
                  <SelectTrigger id="repo-endpoint" className="oas:w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value={DEFAULT_ENDPOINT}>The default server</SelectItem>
                    {endpoints.data?.map((e) => (
                      <SelectItem key={e.id} value={e.id}>
                        {e.name}
                        {e.is_default ? ' (default)' : ''}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Field>
              <Field data-invalid={!!error('model')}>
                <FieldLabel htmlFor="repo-model">Model for this repository (optional)</FieldLabel>
                <Input
                  id="repo-model"
                  value={model}
                  onChange={(e) => setModel(e.target.value)}
                  placeholder="Use the model of the server"
                  disabled={readOnly}
                  autoComplete="off"
                />
                <FieldError>{error('model')}</FieldError>
              </Field>
              <Separator />
              <section className="oas:space-y-3" aria-labelledby="repo-repro">
                <h3 id="repo-repro" className="oas:text-sm oas:font-semibold">
                  Reproducing bugs
                </h3>
                <Field orientation="horizontal">
                  <Switch id="repo-reproduce" checked={reproduce} onCheckedChange={setReproduce} disabled={readOnly} />
                  <div className="oas:space-y-1">
                    <FieldLabel htmlFor="repo-reproduce">Let the assistant try to reproduce bug reports</FieldLabel>
                    <FieldDescription>
                      For bug reports it can run the repository's own commands and report whether the bug shows up.
                    </FieldDescription>
                  </div>
                </Field>
                <Alert variant="warning">
                  <TriangleAlertIcon aria-hidden />
                  <AlertTitle>This runs code from the repository</AlertTitle>
                  <AlertDescription>
                    With this switched on, the commands below and commands chosen by the AI run inside the job container, on one of your
                    worker nodes. Only switch it on for repositories you trust.
                  </AlertDescription>
                </Alert>
                {reproduce ? (
                  <>
                    <Field data-invalid={!!error('setup_command')}>
                      <FieldLabel htmlFor="repo-setup">Setup command</FieldLabel>
                      <Input
                        id="repo-setup"
                        value={setupCommand}
                        onChange={(e) => setSetupCommand(e.target.value)}
                        placeholder="npm ci"
                        className="oas:font-mono"
                        disabled={readOnly}
                        autoComplete="off"
                        spellCheck={false}
                      />
                      <FieldDescription>Run once before anything else, usually installing dependencies.</FieldDescription>
                      <FieldError>{error('setup_command')}</FieldError>
                    </Field>
                    <Field data-invalid={!!error('test_command')}>
                      <FieldLabel htmlFor="repo-test">Test command</FieldLabel>
                      <Input
                        id="repo-test"
                        value={testCommand}
                        onChange={(e) => setTestCommand(e.target.value)}
                        placeholder="npm test"
                        className="oas:font-mono"
                        disabled={readOnly}
                        autoComplete="off"
                        spellCheck={false}
                      />
                      <FieldDescription>How the repository's tests are started.</FieldDescription>
                      <FieldError>{error('test_command')}</FieldError>
                    </Field>
                  </>
                ) : null}
              </section>
              <Separator />
              <Field data-invalid={!!error('agent_notes')}>
                <FieldLabel htmlFor="repo-notes">Notes for the assistant</FieldLabel>
                <Textarea
                  id="repo-notes"
                  rows={4}
                  value={notes}
                  onChange={(e) => setNotes(e.target.value)}
                  disabled={readOnly}
                  placeholder="For example: we use conventional commits, tests live in tests/, ignore generated files."
                />
                <FieldDescription>Anything the assistant should know about this project. It reads this before every job.</FieldDescription>
                <FieldError>{error('agent_notes')}</FieldError>
              </Field>
              <div className="oas:grid oas:gap-4 oas:sm:grid-cols-2">
                <Field data-invalid={!!error('placement_cluster')}>
                  <FieldLabel htmlFor="repo-cluster">Run jobs on cluster (optional)</FieldLabel>
                  <Input id="repo-cluster" value={cluster} onChange={(e) => setCluster(e.target.value)} disabled={readOnly} autoComplete="off" />
                  <FieldError>{error('placement_cluster')}</FieldError>
                </Field>
                <Field data-invalid={!!error('placement_node')}>
                  <FieldLabel htmlFor="repo-node">and node (optional)</FieldLabel>
                  <Input id="repo-node" value={node} onChange={(e) => setNode(e.target.value)} disabled={readOnly} autoComplete="off" />
                  <FieldError>{error('placement_node')}</FieldError>
                </Field>
              </div>
              <FieldDescription>
                Leave both empty to let Oakestra choose a worker node. A node can only be named together with its cluster.
              </FieldDescription>
            </FieldGroup>
            {admin ? (
              <Button type="submit" disabled={update.isPending}>
                {update.isPending ? <LoaderCircleIcon className="oas:animate-spin" aria-hidden /> : null}
                {update.isPending ? 'Saving...' : 'Save changes'}
              </Button>
            ) : null}
          </form>

          <Separator />
          <section className="oas:space-y-3" aria-labelledby="repo-check">
            <h3 id="repo-check" className="oas:text-sm oas:font-semibold">
              Connection to GitHub
            </h3>
            <p className="oas:text-sm oas:text-muted-foreground">
              Checks that the App can still read this repository and that it can be polled for news.
              {repository.last_error ? ` Last problem: ${repository.last_error}` : ''}
            </p>
            {admin ? (
              <Button type="button" variant="outline" onClick={() => verify.mutate(repository.id)} disabled={verify.isPending}>
                {verify.isPending ? <LoaderCircleIcon className="oas:animate-spin" aria-hidden /> : null}
                {verify.isPending ? 'Checking...' : 'Check now'}
              </Button>
            ) : null}
            <BackendErrorAlert title="The check could not be run" error={verify.error} />
            {verify.data ? <CheckList checks={verify.data.checks} /> : null}
          </section>

          <TriageOutcomesSection repositoryId={repository.id} triageOn={(repository.features.issue_triage?.mode ?? 'off') !== 'off'} />
          <Separator />
          <section className="oas:space-y-3" aria-labelledby="repo-jobs">
            <div className="oas:flex oas:items-center oas:justify-between">
              <h3 id="repo-jobs" className="oas:text-sm oas:font-semibold">
                Recent jobs
              </h3>
              {admin ? (
                <Button type="button" size="sm" variant="outline" onClick={() => setRunning(true)}>
                  <PlayIcon aria-hidden /> Run now
                </Button>
              ) : null}
            </div>
            <RecentJobs repositoryId={repository.id} />
          </section>

          {admin ? (
            <>
              <Separator />
              <section className="oas:space-y-2" aria-labelledby="repo-delete">
                <h3 id="repo-delete" className="oas:text-sm oas:font-semibold">
                  Remove this repository
                </h3>
                <p className="oas:text-sm oas:text-muted-foreground">
                  OakAssistant stops watching it and forgets its jobs. Nothing is deleted on GitHub.
                </p>
                <BackendErrorAlert title="Could not remove the repository" error={remove.error} />
                <Button type="button" variant="destructive" onClick={() => setConfirmDelete(true)}>
                  Remove repository
                </Button>
              </section>
            </>
          ) : null}
        </div>
        <ConfirmDialog
          open={confirmDelete}
          onOpenChange={setConfirmDelete}
          title={`Remove ${repository.full_name}?`}
          description="OakAssistant stops watching this repository and its job history is deleted. Comments it already posted stay on GitHub."
          confirmLabel="Remove repository"
          destructive
          pending={remove.isPending}
          onConfirm={() =>
            remove.mutate(repository, {
              onSuccess: onClose,
              onSettled: () => setConfirmDelete(false),
            })
          }
        />
        <Dialog open={running} onOpenChange={setRunning}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>Run now on {repository.full_name}</DialogTitle>
              <DialogDescription>Start one job by hand on an issue or pull request.</DialogDescription>
            </DialogHeader>
            <RunJobForm idPrefix="repo-run" repositoryId={repository.id} onStarted={() => setRunning(false)} onCancel={() => setRunning(false)} />
          </DialogContent>
        </Dialog>
      </SheetContent>
    </Sheet>
  );
}
