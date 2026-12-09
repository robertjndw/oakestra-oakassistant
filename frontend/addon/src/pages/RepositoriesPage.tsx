import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  StatusBadge,
  Switch,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@oakestra/ui';
import { FolderGit2Icon, PlusIcon } from 'lucide-react';
import { useState } from 'react';

import {
  type Feature,
  type Repository,
  useFeatures,
  useIsAdmin,
  useRepositories,
  useUpdateRepository,
} from '../api';
import { ListPage } from '../components/list-page';
import { AddRepositoryForm } from '../components/repository-form';
import { formatRelative, MODE_LABELS } from '../lib';
import { RepositorySheet } from './RepositorySheet';

function RepositoryStatus({ repository }: { repository: Repository }) {
  if (!repository.enabled) return <StatusBadge tone="neutral">Paused</StatusBadge>;
  if (repository.last_error) {
    return (
      <div className="oas:max-w-xs oas:space-y-1">
        <StatusBadge tone="destructive">Problem</StatusBadge>
        <p className="oas:text-xs oas:break-words oas:whitespace-normal oas:text-muted-foreground">{repository.last_error}</p>
      </div>
    );
  }
  if (!repository.last_polled_at) return <StatusBadge tone="info">Waiting for the first check</StatusBadge>;
  return <StatusBadge tone="success">Working</StatusBadge>;
}

function ModeBadges({ repository, features }: { repository: Repository; features: Feature[] }) {
  return (
    <div className="oas:flex oas:flex-wrap oas:gap-1">
      {features.map((f) => {
        const mode = repository.features[f.id]?.mode ?? 'suggest';
        return (
          <Badge key={f.id} variant={mode === 'off' ? 'neutral' : mode === 'apply' ? 'default' : 'secondary'} title={f.description}>
            {f.label}: {MODE_LABELS[mode]}
          </Badge>
        );
      })}
    </div>
  );
}

function EnabledSwitch({ repository, admin }: { repository: Repository; admin: boolean }) {
  const update = useUpdateRepository({ toastError: 'Could not change the repository.' });
  return (
    <Switch
      checked={repository.enabled}
      disabled={!admin || update.isPending}
      aria-label={`Watch ${repository.full_name}`}
      onCheckedChange={(enabled) => update.mutate({ id: repository.id, patch: { enabled } })}
    />
  );
}

export function RepositoriesPage() {
  const query = useRepositories();
  const features = useFeatures();
  const admin = useIsAdmin();
  const [adding, setAdding] = useState(false);
  const [openId, setOpenId] = useState<string>();
  const opened = query.data?.find((r) => r.id === openId);

  const addButton = admin ? (
    <Button onClick={() => setAdding(true)}>
      <PlusIcon aria-hidden /> Add repository
    </Button>
  ) : undefined;

  return (
    <>
      <ListPage
        title="Repositories"
        description="The repositories OakAssistant watches. Open one to change what it does there."
        query={query}
        icon={<FolderGit2Icon />}
        emptyTitle="No repositories yet"
        emptyDescription={
          admin
            ? 'Add a repository the GitHub App can see, and choose which features to switch on.'
            : 'An administrator has to add the first repository.'
        }
        emptyAction={addButton}
        actions={query.data && query.data.length > 0 ? addButton : undefined}
      >
        {(rows) => (
          <div className="oas:rounded-lg oas:border oas:bg-card">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Repository</TableHead>
                  <TableHead>Watching</TableHead>
                  <TableHead>Features</TableHead>
                  <TableHead>Last checked</TableHead>
                  <TableHead>Status</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((repository) => (
                  <TableRow key={repository.id}>
                    <TableCell>
                      <Button variant="link" className="oas:h-auto oas:p-0 oas:font-medium" onClick={() => setOpenId(repository.id)}>
                        {repository.full_name}
                      </Button>
                    </TableCell>
                    <TableCell>
                      <EnabledSwitch repository={repository} admin={admin} />
                    </TableCell>
                    <TableCell>
                      <ModeBadges repository={repository} features={features.data ?? []} />
                    </TableCell>
                    <TableCell className="oas:text-muted-foreground">{formatRelative(repository.last_polled_at)}</TableCell>
                    <TableCell>
                      <RepositoryStatus repository={repository} />
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </ListPage>
      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="oas:max-h-[90vh] oas:overflow-y-auto oas:sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>Add repository</DialogTitle>
            <DialogDescription>Pick a repository and choose what OakAssistant should do there.</DialogDescription>
          </DialogHeader>
          <AddRepositoryForm idPrefix="add-repo" onAdded={() => setAdding(false)} onCancel={() => setAdding(false)} />
        </DialogContent>
      </Dialog>
      {opened ? <RepositorySheet repository={opened} admin={admin} onClose={() => setOpenId(undefined)} /> : null}
    </>
  );
}
