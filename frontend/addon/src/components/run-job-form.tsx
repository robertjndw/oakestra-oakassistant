import {
  Button,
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
  Skeleton,
  SubmitButton,
  Switch,
} from '@oakestra/ui';
import { useState } from 'react';

import { type Job, useFeatures, useRepositories, useRunJob } from '../api';
import { errorFor, formLevelError } from '../lib';
import { useRepositoryWording } from '../platforms/wording';
import { BackendErrorAlert } from './backend-error';

/** Starts one job by hand on an issue or pull request. */
export function RunJobForm({
  idPrefix,
  repositoryId,
  forceDryRun = false,
  submitLabel = 'Run now',
  onStarted,
  onCancel,
}: {
  idPrefix: string;
  /** Preselects the repository. */
  repositoryId?: string;
  /** The checklist's test run never posts, so it has no switch. */
  forceDryRun?: boolean;
  submitLabel?: string;
  onStarted: (job: Job) => void;
  onCancel?: () => void;
}) {
  const repositories = useRepositories();
  const features = useFeatures();
  const run = useRunJob();
  const [repository, setRepository] = useState(repositoryId ?? '');
  const [feature, setFeature] = useState('');
  const [number, setNumber] = useState('');
  const [dryRun, setDryRun] = useState(true);
  const [localError, setLocalError] = useState<{ field: string; message: string }>();
  const id = (field: string) => `${idPrefix}-${field}`;
  const error = (field: string) => (localError?.field === field ? localError.message : errorFor(run.error, field));
  const sole = repositories.data?.filter((r) => r.enabled);
  const { name: forge } = useRepositoryWording(repository || (sole?.length === 1 ? sole[0]?.id : undefined));

  if (repositories.isPending || features.isPending) return <Skeleton className="oas:h-32 oas:w-full" />;
  if (repositories.isError || features.isError) {
    return <BackendErrorAlert title="Could not load the form" error={repositories.error ?? features.error} />;
  }
  const usable = repositories.data.filter((r) => r.enabled);
  const chosenFeature = feature || features.data[0]?.id || '';
  const chosenRepository = repository || (usable.length === 1 ? (usable[0]?.id ?? '') : '');

  function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(undefined);
    const n = Number(number);
    if (!chosenRepository) return fail('repository', 'Choose a repository.');
    if (!Number.isInteger(n) || n <= 0) {
      return fail('number', 'Enter the number of the issue or pull request, for example 42. It is shown after the # in its title.');
    }
    run.mutate(
      { repository_id: chosenRepository, feature: chosenFeature, number: n, dry_run: forceDryRun || dryRun },
      { onSuccess: onStarted },
    );
  }

  function fail(field: string, message: string) {
    setLocalError({ field, message });
    document.getElementById(id(field))?.focus();
  }

  return (
    <form onSubmit={submit} noValidate className="oas:space-y-4">
      <FieldGroup className="oas:gap-4">
        <BackendErrorAlert title="Could not start the job" error={formLevelError(run.error, 'repository_id', 'feature', 'number')} />
        <Field data-invalid={!!error('repository')}>
          <FieldLabel htmlFor={id('repository')}>Repository</FieldLabel>
          <Select value={chosenRepository} onValueChange={setRepository}>
            <SelectTrigger id={id('repository')} className="oas:w-full" aria-invalid={!!error('repository')}>
              <SelectValue placeholder="Choose a repository" />
            </SelectTrigger>
            <SelectContent>
              {usable.map((r) => (
                <SelectItem key={r.id} value={r.id}>
                  {r.full_name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {usable.length === 0 ? <FieldDescription>No repository is switched on yet. Add one first.</FieldDescription> : null}
          <FieldError>{error('repository') ?? errorFor(run.error, 'repository_id')}</FieldError>
        </Field>
        <Field>
          <FieldLabel htmlFor={id('feature')}>What should it do?</FieldLabel>
          <Select value={chosenFeature} onValueChange={setFeature}>
            <SelectTrigger id={id('feature')} className="oas:w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {features.data.map((f) => (
                <SelectItem key={f.id} value={f.id}>
                  {f.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <FieldDescription>{features.data.find((f) => f.id === chosenFeature)?.description}</FieldDescription>
          <FieldError>{errorFor(run.error, 'feature')}</FieldError>
        </Field>
        <Field data-invalid={!!error('number')}>
          <FieldLabel htmlFor={id('number')}>Issue or pull request number</FieldLabel>
          <Input
            id={id('number')}
            inputMode="numeric"
            value={number}
            onChange={(e) => setNumber(e.target.value)}
            placeholder="42"
            autoComplete="off"
            aria-invalid={!!error('number')}
          />
          <FieldError>{error('number')}</FieldError>
        </Field>
        {forceDryRun ? null : (
          <Field orientation="horizontal">
            <Switch id={id('dry-run')} checked={dryRun} onCheckedChange={setDryRun} />
            <div className="oas:space-y-1">
              <FieldLabel htmlFor={id('dry-run')}>Dry run</FieldLabel>
              <FieldDescription>
                {dryRun
                  ? `Nothing is posted to ${forge}. You only see what would have been written.`
                  : `The result is posted to ${forge}, as far as the mode of the feature allows.`}
              </FieldDescription>
            </div>
          </Field>
        )}
      </FieldGroup>
      <div className="oas:flex oas:gap-2">
        <SubmitButton pending={run.isPending} pendingLabel="Starting...">
          {submitLabel}
        </SubmitButton>
        {onCancel ? (
          <Button type="button" variant="outline" onClick={onCancel} disabled={run.isPending}>
            Cancel
          </Button>
        ) : null}
      </div>
    </form>
  );
}
