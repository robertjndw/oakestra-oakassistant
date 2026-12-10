import { EmptyState, PageHeader, QueryErrorAlert, Skeleton } from '@oakestra/ui';
import type { UseQueryResult } from '@tanstack/react-query';
import type { ReactNode } from 'react';

import { SetupBanner } from './setup-banner';

interface ListPageProps<T> {
  title: string;
  description: string;
  query: UseQueryResult<T[]>;
  icon: ReactNode;
  emptyTitle: string;
  emptyDescription: string;
  /** The way out of an empty list, usually an "Add" button. */
  emptyAction?: ReactNode;
  /** Buttons next to the page title. */
  actions?: ReactNode;
  /** Shown above the rows, for filters. */
  toolbar?: ReactNode;
  /** Rendered when the list has rows. */
  children: (rows: T[]) => ReactNode;
}

/** The header, setup reminder, loading, error and empty states every list page of this addon shares. */
export function ListPage<T>({
  title,
  description,
  query,
  icon,
  emptyTitle,
  emptyDescription,
  emptyAction,
  actions,
  toolbar,
  children,
}: ListPageProps<T>) {
  const rows = query.data;
  return (
    <div className="oas:space-y-6">
      <PageHeader title={title} description={description} actions={actions} />
      <SetupBanner />
      {query.isError ? (
        <QueryErrorAlert
          title={`Could not load ${title.toLowerCase()}`}
          error={query.error}
          onRetry={() => void query.refetch()}
        />
      ) : !rows ? (
        <Skeleton className="oas:h-32 oas:w-full" />
      ) : (
        <>
          {toolbar}
          {rows.length === 0 ? (
            <EmptyState
              className="oas:rounded-lg oas:border oas:border-dashed"
              icon={icon}
              title={emptyTitle}
              description={emptyDescription}
              action={emptyAction}
            />
          ) : (
            children(rows)
          )}
        </>
      )}
    </div>
  );
}
