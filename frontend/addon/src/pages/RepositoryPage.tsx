import { type AddonCrumbProps, useAddonPath, useTabParam } from '@oakestra/dashboard-sdk';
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
  DropdownMenuItem,
  DropdownMenuSeparator,
  EmptyState,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
  Page,
  QueryState,
  RelativeTime,
  RowMenu,
  SectionCard,
  Tabs,
  TabsList,
  TabsTrigger,
} from '@oakestra/ui';
import { HistoryIcon, InboxIcon, ListChecksIcon, PlayIcon, ShieldCheckIcon, Trash2Icon } from 'lucide-react';
import { useState } from 'react';
import { useNavigate, useParams } from 'react-router';

import {
  type Repository,
  useDeleteRepository,
  useFeatures,
  useIsAdmin,
  useJobs,
  useLLMEndpoints,
  useRepository,
  useVerifyRepository,
} from '../api';
import { BackfillDialog } from '../components/backfill-dialog';
import { CheckDialog } from '../components/checks';
import { RepositorySettings } from '../components/repository-settings';
import { RepositoryStatus } from '../components/repository-status';
import { RunJobForm } from '../components/run-job-form';
import { SetupBanner } from '../components/setup-banner';
import { TriageOutcomesSection } from '../components/triage-outcomes';
import { JobStateBadge } from '../lib';

const TABS = ['settings', 'activity'] as const;

// Shares the page's query, so the crumb costs no extra request.
export function RepositoryCrumb({ params }: AddonCrumbProps) {
  return useRepository(params.repositoryId).data?.full_name ?? 'Repository';
}

function RecentJobs({ repositoryId }: { repositoryId: string }) {
  const jobs = useJobs({ repositoryId });
  const features = useFeatures();
  return (
    <SectionCard title="Recent jobs" description="The last five jobs on this repository." flush>
      <QueryState query={jobs} scope="section" errorTitle="Could not load the jobs">
        {(list) =>
          list.length === 0 ? (
            <EmptyState icon={<HistoryIcon />} title="No jobs yet" description="They appear as soon as a pull request or issue needs attention." />
          ) : (
            <ItemGroup aria-label="Recent jobs">
              {list.slice(0, 5).map((job) => (
                <Item key={job.id} size="sm">
                  <ItemContent>
                    <ItemTitle>
                      {features.data?.find((f) => f.id === job.feature)?.label ?? job.feature} on #{job.subject.number}
                    </ItemTitle>
                    <ItemDescription>
                      <RelativeTime value={job.created_at} />
                      {job.dry_run ? ', dry run' : ''}
                    </ItemDescription>
                  </ItemContent>
                  <ItemActions>
                    <JobStateBadge state={job.state} />
                  </ItemActions>
                </Item>
              ))}
            </ItemGroup>
          )
        }
      </QueryState>
    </SectionCard>
  );
}

/**
 * Shown until the repository has a triage job: right after adding a repository is when people
 * wonder why their open issues get no triage, and the answer is a button away.
 */
function BackfillHint({ repositoryId, onBackfill }: { repositoryId: string; onBackfill: () => void }) {
  const jobs = useJobs({ repositoryId });
  if (!jobs.data || jobs.data.some((j) => j.feature === 'issue_triage' && !j.dry_run)) return null;
  return (
    <SectionCard title="Older issues">
      <EmptyState
        size="sm"
        icon={<InboxIcon />}
        title="Issues opened before this repository was added are not triaged"
        description="OakAssistant only reacts to new activity. Pick older open issues to triage them now."
        actions={
          <Button variant="outline" onClick={onBackfill}>
            <ListChecksIcon aria-hidden /> Triage existing issues
          </Button>
        }
      />
    </SectionCard>
  );
}

function Activity({ repository, onBackfill }: { repository: Repository; onBackfill?: () => void }) {
  return (
    <>
      {onBackfill && (repository.features.issue_triage?.mode ?? 'suggest') !== 'off' ? <BackfillHint repositoryId={repository.id} onBackfill={onBackfill} /> : null}
      <RecentJobs repositoryId={repository.id} />
      <TriageOutcomesSection repositoryId={repository.id} triageOn={(repository.features.issue_triage?.mode ?? 'off') !== 'off'} />
    </>
  );
}

function Settings({ repository, admin }: { repository: Repository; admin: boolean }) {
  const features = useFeatures();
  const endpoints = useLLMEndpoints();
  // The servers only fill a drop-down and the depth hint, so the form does not wait for them.
  const servers = endpoints.data ?? [];
  return (
    <QueryState query={features} skeleton="form" errorTitle="Could not load the features">
      {(list) => (
        <RepositorySettings
          repository={repository}
          features={list}
          endpoints={servers}
          decisionModel={servers.find((e) => e.decision_model)?.decision_model || undefined}
          admin={admin}
        />
      )}
    </QueryState>
  );
}

/** One repository: what OakAssistant does there (one form) and what it did (activity). */
export function RepositoryPage() {
  const { repositoryId } = useParams();
  const path = useAddonPath();
  const navigate = useNavigate();
  const admin = useIsAdmin();
  const query = useRepository(repositoryId);
  const repository = query.data;
  const [tab, setTab] = useTabParam(TABS);
  const verify = useVerifyRepository();
  const remove = useDeleteRepository();
  const [dialog, setDialog] = useState<'run' | 'check' | 'remove' | 'backfill'>();
  const close = () => setDialog(undefined);
  const features = useFeatures();
  // Also offered while triage is off: the dialog then only takes dry runs and says so.
  const canBackfill = admin && !!features.data?.some((f) => f.id === 'issue_triage' && f.backfill) && !!repository?.enabled;
  const openBackfill = canBackfill ? () => setDialog('backfill') : undefined;

  return (
    <Page
      title={repository?.full_name}
      fallbackTitle="Repository"
      pending={query.isPending}
      description="Changes apply from the next check of the repository."
      meta={repository ? <RepositoryStatus repository={repository} /> : null}
      tabs={
        repository ? (
          // Both tabs share one path, so a route tab row would mark both as current.
          <Tabs value={tab} onValueChange={setTab}>
            <TabsList variant="underline" aria-label="Repository sections">
              <TabsTrigger value="settings">Settings</TabsTrigger>
              <TabsTrigger value="activity">Activity</TabsTrigger>
            </TabsList>
          </Tabs>
        ) : null
      }
      actions={
        repository && admin ? (
          <>
            <Button onClick={() => setDialog('run')}>
              <PlayIcon aria-hidden /> Run now
            </Button>
            <RowMenu label="More actions" size="icon">
              {openBackfill ? (
                <>
                  <DropdownMenuItem onSelect={openBackfill}>
                    <ListChecksIcon aria-hidden /> Triage existing issues
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                </>
              ) : null}
              <DropdownMenuItem
                onSelect={() => {
                  setDialog('check');
                  verify.mutate(repository.id);
                }}
              >
                <ShieldCheckIcon aria-hidden /> Check access
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem variant="destructive" onSelect={() => setDialog('remove')}>
                <Trash2Icon aria-hidden /> Remove repository
              </DropdownMenuItem>
            </RowMenu>
          </>
        ) : null
      }
    >
      <SetupBanner />
      <QueryState
        query={query}
        errorTitle="Could not load the repository"
        notFound={{
          title: 'Repository not found',
          description: 'OakAssistant does not watch a repository with this id (any more).',
          back: { href: path('repositories'), label: 'Back to repositories' },
        }}
      >
        {(found) => (
          <>
            {found.last_error ? (
              <Alert variant="destructive">
                <AlertTitle>The last check of this repository failed</AlertTitle>
                <AlertDescription>{found.last_error}</AlertDescription>
              </Alert>
            ) : null}
            {/* Hidden rather than unmounted, so an unsaved draft survives a look at the activity. */}
            <div hidden={tab !== 'settings'}>
              <Settings repository={found} admin={admin} />
            </div>
            {tab === 'activity' ? <Activity repository={found} onBackfill={openBackfill} /> : null}
            {canBackfill ? <BackfillDialog repository={found} open={dialog === 'backfill'} onOpenChange={(open) => !open && close()} /> : null}
            {dialog === 'check' ? (
              <CheckDialog
                name={found.full_name}
                description="Checks that the App can still read this repository and that it can be polled for news."
                pendingText="Checking..."
                pending={verify.isPending}
                error={verify.error}
                checks={verify.data?.checks}
                onClose={close}
              />
            ) : null}
            <ConfirmDialog
              open={dialog === 'remove'}
              onOpenChange={(open) => !open && close()}
              title={`Remove ${found.full_name}?`}
              description="OakAssistant stops watching this repository and its job history is deleted. Comments it already posted stay on GitHub."
              confirmLabel="Remove"
              pendingLabel="Removing..."
              destructive
              pending={remove.isPending}
              onConfirm={() => remove.mutate(found, { onSuccess: () => void navigate(path('repositories')), onSettled: close })}
            />
            <Dialog open={dialog === 'run'} onOpenChange={(open) => !open && close()}>
              <DialogContent>
                <DialogHeader>
                  <DialogTitle>Run now on {found.full_name}</DialogTitle>
                  <DialogDescription>Start one job by hand on an issue or pull request.</DialogDescription>
                </DialogHeader>
                <RunJobForm idPrefix="repo-run" repositoryId={found.id} onStarted={close} onCancel={close} />
              </DialogContent>
            </Dialog>
          </>
        )}
      </QueryState>
    </Page>
  );
}
