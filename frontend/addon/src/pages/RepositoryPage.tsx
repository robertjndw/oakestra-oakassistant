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
  StatusDot,
  Tabs,
  TabsList,
  TabsTrigger,
} from '@oakestra/ui';
import { ArrowRightIcon, HistoryIcon, PlayIcon, ShieldCheckIcon, Trash2Icon } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';

import {
  type Feature,
  type Repository,
  useDeleteRepository,
  useFeatures,
  useIsAdmin,
  useJobs,
  useLLMEndpoints,
  useRepository,
  useVerifyRepository,
} from '../api';
import { CheckDialog } from '../components/checks';
import { JobRow } from '../components/job-row';
import { GENERAL_TAB, RepositorySettings, type TabStatus } from '../components/repository-settings';
import { RepositoryStatus } from '../components/repository-status';
import { RunNowDialog } from '../components/run-now-dialog';
import { SetupBanner } from '../components/setup-banner';
import { TriageOutcomesSection } from '../components/triage-outcomes';
import { useRepositoryWording } from '../platforms/wording';

const ACTIVITY_TAB = 'activity';
const NO_STATUS: TabStatus = { dirty: [], invalid: [] };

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

function Activity({ repository }: { repository: Repository }) {
  return (
    <>
      <RecentJobs repositoryId={repository.id} />
      <TriageOutcomesSection repositoryId={repository.id} triageOn={(repository.features.issue_triage?.mode ?? 'off') !== 'off'} />
    </>
  );
}

function Settings({
  repository,
  admin,
  ...tabs
}: {
  repository: Repository;
  admin: boolean;
  tab: string;
  onTab: (tab: string) => void;
  onStatus: (status: TabStatus) => void;
}) {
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
          {...tabs}
        />
      )}
    </QueryState>
  );
}

/** The tab's label, marked when it holds an error or unsaved changes. */
function TabLabel({ label, status, id }: { label: string; status: TabStatus; id: string }) {
  const mark = status.invalid.includes(id)
    ? { tone: 'destructive' as const, text: 'has errors' }
    : status.dirty.includes(id)
      ? { tone: 'info' as const, text: 'unsaved changes' }
      : undefined;
  return (
    <>
      {label}
      {mark ? (
        <>
          {/* Without the space the accessible name reads "Generalunsaved changes". */}
          {' '}
          <span role="img" aria-label={mark.text} className="oas:inline-flex">
            <StatusDot tone={mark.tone} size="sm" />
          </span>
        </>
      ) : null}
    </>
  );
}

/**
 * One repository: General, a settings tab per feature (one shared form and save bar), and the
 * Activity tab.
 */
export function RepositoryPage() {
  const { repositoryId } = useParams();
  const path = useAddonPath();
  const navigate = useNavigate();
  const admin = useIsAdmin();
  const { name: forge } = useRepositoryWording(repositoryId);
  const query = useRepository(repositoryId);
  const repository = query.data;
  const features = useFeatures();
  // The tab bar waits for the features, otherwise a link to a feature tab would briefly fall
  // back to General.
  const settingsTabs = useMemo(() => [{ id: GENERAL_TAB, label: 'General' }, ...(features.data ?? []).map((f: Feature) => ({ id: f.id, label: f.label }))], [features.data]);
  const tabIds = useMemo(() => [...settingsTabs.map((t) => t.id), ACTIVITY_TAB], [settingsTabs]);
  const [tab, setTab] = useTabParam(tabIds);
  const [status, setStatus] = useState<TabStatus>(NO_STATUS);
  const onStatus = useCallback((next: TabStatus) => setStatus(next), []);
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
        repository && !features.isPending ? (
          // All tabs share one path, so a route tab row would mark them all as current.
          <Tabs value={tab} onValueChange={setTab}>
            <TabsList variant="underline" aria-label="Repository sections">
              {settingsTabs.map((t) => (
                <TabsTrigger key={t.id} value={t.id}>
                  <TabLabel label={t.label} status={status} id={t.id} />
                </TabsTrigger>
              ))}
              <TabsTrigger value={ACTIVITY_TAB}>Activity</TabsTrigger>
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
            <div hidden={tab === ACTIVITY_TAB}>
              <Settings repository={found} admin={admin} tab={tab} onTab={setTab} onStatus={onStatus} />
            </div>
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
              description={`OakAssistant stops watching this repository and its job history is deleted. Comments it already posted stay on ${forge}.`}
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
              onStarted={close}
              onViewJobs={(id) => void navigate(`${path('jobs')}?repository=${encodeURIComponent(id)}`)}
            />
          </>
        )}
      </QueryState>
    </Page>
  );
}
