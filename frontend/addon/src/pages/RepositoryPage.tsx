import { type AddonCrumbProps, useAddonPath, useTabParam } from '@oakestra/dashboard-sdk';
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  ConfirmDialog,
  DropdownMenuItem,
  DropdownMenuSeparator,
  EmptyState,
  ItemGroup,
  Page,
  QueryState,
  RowMenu,
  SectionCard,
  Tabs,
  TabsList,
  TabsTrigger,
} from '@oakestra/ui';
import { ArrowRightIcon, HistoryIcon, ListChecksIcon, PlayIcon, ShieldCheckIcon, Trash2Icon } from 'lucide-react';
import { useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';

import {
  type Repository,
  useDeleteRepository,
  useIsAdmin,
  useJobs,
  useLLMEndpoints,
  useRepository,
  useRuns,
  useVerifyRepository,
} from '../api';
import { CheckDialog } from '../components/checks';
import { JobRow } from '../components/job-row';
import { RepositorySettings } from '../components/repository-settings';
import { RepositoryWorkflows } from '../components/repository-workflows';
import { RunRow } from '../components/run-row';
import { RepositoryStatus } from '../components/repository-status';
import { RunNowDialog } from '../components/run-now-dialog';
import { SetupBanner } from '../components/setup-banner';
import { useRepositoryWording } from '../platforms/wording';

const GENERAL_TAB = 'general';
const WORKFLOWS_TAB = 'workflows';
const ACTIVITY_TAB = 'activity';
const TABS = [
  { id: GENERAL_TAB, label: 'General' },
  { id: WORKFLOWS_TAB, label: 'Workflows' },
  { id: ACTIVITY_TAB, label: 'Activity' },
];

// Shares the page's query, so the crumb costs no extra request.
export function RepositoryCrumb({ params }: AddonCrumbProps) {
  return useRepository(params.repositoryId).data?.full_name ?? 'Repository';
}

function RecentJobs({ repositoryId }: { repositoryId: string }) {
  const jobs = useJobs({ repositoryId });
  const path = useAddonPath();
  return (
    <SectionCard
      title="Recent jobs"
      description="The last five jobs on this repository."
      actions={
        <Button variant="ghost" size="sm" asChild>
          <Link to={`${path('jobs')}?repository=${encodeURIComponent(repositoryId)}`}>
            View all jobs <ArrowRightIcon aria-hidden />
          </Link>
        </Button>
      }
      flush
    >
      <QueryState query={jobs} scope="section" errorTitle="Could not load the jobs">
        {(list) =>
          list.length === 0 ? (
            <EmptyState icon={<HistoryIcon />} title="No jobs yet" description="They appear as soon as a pull request or issue needs attention." />
          ) : (
            <ItemGroup aria-label="Recent jobs">
              {list.slice(0, 5).map((job) => (
                <JobRow key={job.id} job={job} />
              ))}
            </ItemGroup>
          )
        }
      </QueryState>
    </SectionCard>
  );
}

function RecentRuns({ repositoryId }: { repositoryId: string }) {
  const runs = useRuns({ repositoryId });
  const path = useAddonPath();
  return (
    <SectionCard
      title="Recent runs"
      description="The last five runs of workflows on this repository."
      actions={
        <Button variant="ghost" size="sm" asChild>
          <Link to={`${path('runs')}?repository=${encodeURIComponent(repositoryId)}`}>
            View all runs <ArrowRightIcon aria-hidden />
          </Link>
        </Button>
      }
      flush
    >
      <QueryState query={runs} scope="section" errorTitle="Could not load the runs">
        {(list) =>
          list.length === 0 ? (
            <EmptyState icon={<ListChecksIcon />} title="No runs yet" description="They appear as soon as a workflow has a pull request or issue to handle." />
          ) : (
            <ItemGroup aria-label="Recent runs">
              {list.slice(0, 5).map((run) => (
                <RunRow key={run.id} run={run} />
              ))}
            </ItemGroup>
          )
        }
      </QueryState>
    </SectionCard>
  );
}

function Activity({ repository }: { repository: Repository }) {
  return (
    <>
      <RecentRuns repositoryId={repository.id} />
      <RecentJobs repositoryId={repository.id} />
    </>
  );
}

function Settings({ repository, admin }: { repository: Repository; admin: boolean }) {
  const endpoints = useLLMEndpoints();
  // The servers only fill a drop-down, so the form does not wait for them.
  return <RepositorySettings repository={repository} endpoints={endpoints.data ?? []} admin={admin} />;
}

/**
 * One repository: its own settings, the workflows that run on it, and what happened lately.
 */
export function RepositoryPage() {
  const { repositoryId } = useParams();
  const path = useAddonPath();
  const navigate = useNavigate();
  const admin = useIsAdmin();
  const { name: forge } = useRepositoryWording(repositoryId);
  const query = useRepository(repositoryId);
  const repository = query.data;
  const tabIds = useMemo(() => TABS.map((t) => t.id), []);
  const [tab, setTab] = useTabParam(tabIds);
  const verify = useVerifyRepository();
  const remove = useDeleteRepository();
  const [dialog, setDialog] = useState<'run' | 'check' | 'remove'>();
  const close = () => setDialog(undefined);

  return (
    <Page
      title={repository?.full_name}
      fallbackTitle="Repository"
      pending={query.isPending}
      description="Changes apply from the next check of the repository."
      meta={repository ? <RepositoryStatus repository={repository} /> : null}
      tabs={
        repository ? (
          // All tabs share one path, so a route tab row would mark them all as current.
          <Tabs value={tab} onValueChange={setTab}>
            <TabsList variant="underline" aria-label="Repository sections">
              {TABS.map((t) => (
                <TabsTrigger key={t.id} value={t.id}>
                  {t.label}
                </TabsTrigger>
              ))}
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
            <div hidden={tab !== GENERAL_TAB}>
              <Settings repository={found} admin={admin} />
            </div>
            {tab === WORKFLOWS_TAB ? <RepositoryWorkflows repository={found} /> : null}
            {tab === ACTIVITY_TAB ? <Activity repository={found} /> : null}
            {dialog === 'check' ? (
              <CheckDialog
                name={found.full_name}
                description="Checks that the connection can still read this repository and that it can be polled for news."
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
              description={`OakAssistant stops watching this repository and its runs and job history are deleted. Comments it already posted stay on ${forge}.`}
              confirmLabel="Remove"
              pendingLabel="Removing..."
              destructive
              pending={remove.isPending}
              onConfirm={() => remove.mutate(found, { onSuccess: () => void navigate(path('repositories')), onSettled: close })}
            />
            <RunNowDialog
              open={dialog === 'run'}
              onOpenChange={(open) => !open && close()}
              repositoryId={found.id}
              title={`Run now on ${found.full_name}`}
              onStarted={(run) => {
                close();
                void navigate(path('runs', run.id));
              }}
              onViewRuns={(workflow, id) => void navigate(`${path('runs')}?repository=${encodeURIComponent(id)}&workflow=${encodeURIComponent(workflow)}`)}
            />
          </>
        )}
      </QueryState>
    </Page>
  );
}
