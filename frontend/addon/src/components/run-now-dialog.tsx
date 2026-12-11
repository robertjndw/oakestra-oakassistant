import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Button,
  Field,
  FieldLabel,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  ToggleGroup,
  ToggleGroupItem,
} from '@oakestra/ui';
import { useState } from 'react';

import { type Job, useFeatures, useRepositories } from '../api';
import { BulkRun } from './bulk-run';
import { RunJobForm } from './run-job-form';

type Scope = 'one' | 'many';

/**
 * "Run now": one job on an issue or pull request, or one batch on many open issues of a
 * repository (for features that support it). The bulk mode is how a backlog from before the
 * repository was added gets handled, since the poller never reports those issues.
 */
export function RunNowDialog({
  open,
  onOpenChange,
  repositoryId,
  title = 'Run now',
  onStarted,
  onViewJobs,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Fixes the repository, as on a repository's own page. */
  repositoryId?: string;
  title?: string;
  onStarted: (job: Job) => void;
  /** After a batch was queued: show the jobs of that repository. */
  onViewJobs: (repositoryId: string) => void;
}) {
  const [scope, setScope] = useState<Scope>('one');
  // Every open starts with the simple case again.
  const close = () => {
    setScope('one');
    onOpenChange(false);
  };
  return (
    <Dialog open={open} onOpenChange={(next) => (next ? onOpenChange(true) : close())}>
      <DialogContent
        size={scope === 'many' ? 'lg' : undefined}
        className={scope === 'many' ? 'oas:flex oas:max-h-[min(46rem,calc(100dvh-2rem))] oas:flex-col' : undefined}
      >
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {scope === 'one'
              ? 'Start one job by hand on an issue or pull request.'
              : 'Pick open issues to run on in one batch, such as the ones opened before the repository was added.'}
          </DialogDescription>
        </DialogHeader>
        <ScopeToggle scope={scope} onScopeChange={setScope} />
        {scope === 'one' ? (
          <RunJobForm
            idPrefix="run-now"
            repositoryId={repositoryId}
            onStarted={(job) => {
              setScope('one');
              onStarted(job);
            }}
            onCancel={close}
          />
        ) : (
          <ManyIssues
            repositoryId={repositoryId}
            onCancel={close}
            onViewJobs={(id) => {
              setScope('one');
              onViewJobs(id);
            }}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function ScopeToggle({ scope, onScopeChange }: { scope: Scope; onScopeChange: (scope: Scope) => void }) {
  const features = useFeatures();
  // Without a feature that can run in bulk the toggle would offer nothing.
  if (!features.data?.some((f) => f.backfill)) return null;
  return (
    <ToggleGroup
      type="single"
      variant="outline"
      size="sm"
      aria-label="What to run on"
      value={scope}
      onValueChange={(next) => next && onScopeChange(next as Scope)}
      className="oas:w-full oas:shrink-0"
    >
      <ToggleGroupItem value="one" className="oas:flex-1">
        One issue or pull request
      </ToggleGroupItem>
      <ToggleGroupItem value="many" className="oas:flex-1">
        Several open issues
      </ToggleGroupItem>
    </ToggleGroup>
  );
}

function ManyIssues({ repositoryId, onCancel, onViewJobs }: { repositoryId?: string; onCancel: () => void; onViewJobs: (repositoryId: string) => void }) {
  const repositories = useRepositories();
  const features = useFeatures();
  const usable = repositories.data?.filter((r) => r.enabled) ?? [];
  const bulkFeatures = features.data?.filter((f) => f.backfill) ?? [];
  const [picked, setRepository] = useState('');
  // Derived rather than initial state: the list may still be loading when the mode is chosen.
  const repository = repositoryId ?? (picked || (usable.length === 1 ? (usable[0]?.id ?? '') : ''));
  const [feature, setFeature] = useState('');
  const chosenFeature = feature || bulkFeatures[0]?.id || '';

  return (
    <>
      <div className="oas:flex oas:shrink-0 oas:flex-wrap oas:gap-4">
        {repositoryId ? null : (
          <Field className="oas:min-w-56 oas:flex-1">
            <FieldLabel htmlFor="run-many-repository">Repository</FieldLabel>
            <Select value={repository} onValueChange={setRepository}>
              <SelectTrigger id="run-many-repository" className="oas:w-full">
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
          </Field>
        )}
        {/* Only issue triage runs in bulk today, so the choice only shows once a second feature can. */}
        {bulkFeatures.length > 1 ? (
          <Field className="oas:min-w-56 oas:flex-1">
            <FieldLabel htmlFor="run-many-feature">What should it do?</FieldLabel>
            <Select value={chosenFeature} onValueChange={setFeature}>
              <SelectTrigger id="run-many-feature" className="oas:w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {bulkFeatures.map((f) => (
                  <SelectItem key={f.id} value={f.id}>
                    {f.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        ) : null}
      </div>
      {repository && chosenFeature ? (
        <BulkRun key={`${repository}/${chosenFeature}`} repositoryId={repository} feature={chosenFeature} onCancel={onCancel} onViewJobs={onViewJobs} />
      ) : (
        <>
          <DialogBody>
            <p className="oas:text-sm oas:text-muted-foreground">
              {usable.length === 0 ? 'No repository is switched on yet. Add one first.' : 'Choose a repository to list its open issues.'}
            </p>
          </DialogBody>
          <DialogFooter>
            <Button variant="outline" onClick={onCancel}>
              Cancel
            </Button>
          </DialogFooter>
        </>
      )}
    </>
  );
}
