import {
  Alert,
  AlertDescription,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  PageHeader,
  QueryErrorAlert,
  Skeleton,
} from '@oakestra/ui';
import { LoaderCircleIcon } from 'lucide-react';
import { useState } from 'react';

import { type Settings, useIsAdmin, useSaveSettings, useSettings } from '../api';
import { BackendErrorAlert } from '../components/backend-error';
import { SetupBanner } from '../components/setup-banner';
import { fieldOf } from '../lib';

const KNOWN: Record<string, { label: string; help: string }> = {
  max_concurrent_jobs: {
    label: 'Jobs at the same time',
    help: 'How many job containers may run on Oakestra at once. Raise it if work waits too long, lower it to spare your worker nodes.',
  },
  default_poll_interval: {
    label: 'Default time between checks',
    help: 'How often each repository is asked for news, such as 60s or 2m. A repository can set its own. At least 15s.',
  },
  runner_image: {
    label: 'Job container image',
    help: 'The container image every job runs in. Only change it to use your own build of the runner.',
  },
  job_timeout: {
    label: 'Longest a job may run',
    help: 'A job that takes longer is stopped and counted as failed. Use minutes or hours, such as 30m or 2h.',
  },
  job_token_budget: {
    label: 'Language model budget per job',
    help: 'The most tokens (pieces of text) one job may use. The job stops when it is used up, so a confused model cannot run up costs.',
  },
  max_auto_jobs_per_repo: {
    label: 'Automatic jobs waiting per repository',
    help: 'How many automatic jobs one repository may have waiting or running. Further triggers are skipped and the repository shows a warning, so a flood of issues or pull requests cannot queue work forever. Comment commands and manual runs do not count.',
  },
  max_auto_jobs_per_author_hour: {
    label: 'Automatic jobs per person and hour',
    help: "How many automatic jobs one person's issues, pull requests and comments may start on a repository within an hour. Comment commands from people with write access and manual runs are not limited.",
  },
};

const humanize = (key: string) => {
  const text = key.replaceAll('_', ' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
};

function SettingsForm({ values }: { values: Settings }) {
  const save = useSaveSettings();
  const [draft, setDraft] = useState<Settings>({});
  const failed = fieldOf(save.error);
  // Known keys first in their documented order; keys this UI has never heard of follow so a new
  // backend setting is editable without a UI release.
  const keys = [...Object.keys(KNOWN).filter((k) => k in values), ...Object.keys(values).filter((k) => !(k in KNOWN)).sort()];
  const changed = Object.fromEntries(Object.entries(draft).filter(([k, v]) => v !== values[k]));
  const dirty = Object.keys(changed).length > 0;

  return (
    <form
      noValidate
      className="oas:max-w-2xl oas:space-y-6"
      onSubmit={(e) => {
        e.preventDefault();
        if (dirty) save.mutate(changed, { onSuccess: () => setDraft({}) });
      }}
    >
      <FieldGroup className="oas:gap-5">
        <BackendErrorAlert title="Could not save the settings" error={failed && keys.includes(failed.field) ? undefined : save.error} />
        {keys.map((key) => {
          const meta = KNOWN[key];
          const error = failed?.field === key ? failed.message : undefined;
          return (
            <Field key={key} data-invalid={!!error}>
              <FieldLabel htmlFor={`setting-${key}`}>{meta?.label ?? humanize(key)}</FieldLabel>
              <Input
                id={`setting-${key}`}
                value={draft[key] ?? values[key] ?? ''}
                onChange={(e) => setDraft((d) => ({ ...d, [key]: e.target.value }))}
                autoComplete="off"
                spellCheck={false}
                aria-invalid={!!error}
                aria-describedby={`setting-${key}-help`}
              />
              <FieldDescription id={`setting-${key}-help`}>{meta?.help ?? `The setting "${key}".`}</FieldDescription>
              <FieldError>{error}</FieldError>
            </Field>
          );
        })}
      </FieldGroup>
      <Button type="submit" disabled={!dirty || save.isPending}>
        {save.isPending ? <LoaderCircleIcon className="oas:animate-spin" aria-hidden /> : null}
        {save.isPending ? 'Saving...' : 'Save settings'}
      </Button>
    </form>
  );
}

export function SettingsPage() {
  const query = useSettings();
  const admin = useIsAdmin();
  return (
    <div className="oas:space-y-6">
      <PageHeader title="Settings" description="Limits and defaults for the whole addon." />
      <SetupBanner />
      {!admin ? (
        <Alert variant="info">
          <AlertDescription>Only an administrator can change the settings.</AlertDescription>
        </Alert>
      ) : null}
      {query.isError ? (
        <QueryErrorAlert title="Could not load the settings" error={query.error} onRetry={() => void query.refetch()} />
      ) : !query.data ? (
        <Skeleton className="oas:h-48 oas:w-full" />
      ) : admin ? (
        <SettingsForm values={query.data} />
      ) : (
        <dl className="oas:max-w-2xl oas:space-y-3 oas:text-sm">
          {Object.entries(query.data).map(([key, value]) => (
            <div key={key}>
              <dt className="oas:font-medium">{KNOWN[key]?.label ?? humanize(key)}</dt>
              <dd className="oas:text-muted-foreground">{value}</dd>
            </div>
          ))}
        </dl>
      )}
    </div>
  );
}
