import { useAddonPath } from '@oakestra/dashboard-sdk';
import {
  cn,
  DropdownMenuItem,
  DropdownMenuSeparator,
  Item,
  ItemActions,
  ItemContent,
  ItemTitle,
  MetaList,
  RelativeTime,
  RowMenu,
  StatusBadge,
  stretchedLinkClassName,
} from '@oakestra/ui';
import { PencilIcon, SearchIcon, ShieldCheckIcon, Trash2Icon } from 'lucide-react';
import { Link } from 'react-router';

import { type Connection, usePlatforms } from '../api';
import { useWording } from '../platforms/wording';
import { useConnectionDialogs } from './connection-dialogs';
import { InstallLink } from './install-link';

/** The facts of an account that its row and its page both show: address, platform fields, reviewer account. */
export function useAccountFacts(connection: Connection) {
  const platforms = usePlatforms();
  const { identity } = useWording(connection.kind);
  const fields = (platforms.data?.find((p) => p.kind === connection.kind)?.fields ?? []).filter((f) => connection.config[f.key]);
  return { fields, identity };
}

export function AccountStatus({ connection }: { connection: Connection }) {
  return connection.last_error ? <StatusBadge tone="destructive">Problem</StatusBadge> : <StatusBadge tone="success">No problem reported</StatusBadge>;
}

/** One account in the Accounts list: it opens its page, and an admin gets the menu. */
export function AccountRow({ connection, admin, repositories }: { connection: Connection; admin: boolean; repositories: number }) {
  const path = useAddonPath();
  const { fields, identity } = useAccountFacts(connection);
  const { open, dialogs } = useConnectionDialogs(connection);
  const { accounts } = connection;

  return (
    <Item className="oas:relative">
      <ItemContent>
        <ItemTitle>
          <Link to={path('integrations', 'accounts', connection.id)} className={cn('oas:min-w-0 oas:truncate oas:rounded-sm', stretchedLinkClassName)}>
            {connection.name}
          </Link>
          <AccountStatus connection={connection} />
        </ItemTitle>
        <MetaList size="xs">
          <span className="oas:min-w-0 oas:truncate" title={connection.base_url}>
            {connection.base_url}
          </span>
          {fields.map((f) => (
            <span key={f.key}>
              {f.label} {connection.config[f.key]}
            </span>
          ))}
          {connection.handle ? <span title={`Request this account as a reviewer to reach the ${identity}`}>Reviewer account @{connection.handle}</span> : null}
          <span>
            Added <RelativeTime value={connection.created_at} />
          </span>
          {accounts.length > 0 ? (
            <span className="oas:min-w-0 oas:truncate" title={accounts.join(', ')}>
              Installed on {accounts.join(', ')}
            </span>
          ) : (
            <span className="oas:relative oas:z-10 oas:inline-flex oas:flex-wrap oas:items-center oas:gap-x-2">
              Not installed yet
              {connection.install_url ? <InstallLink kind={connection.kind} installUrl={connection.install_url} baseUrl={connection.base_url} /> : null}
            </span>
          )}
          <span>{repositories === 1 ? '1 repository in use' : `${repositories} repositories in use`}</span>
        </MetaList>
        {connection.last_error ? (
          <p className="oas:truncate oas:text-xs oas:text-destructive" title={connection.last_error}>
            {connection.last_error}
          </p>
        ) : null}
      </ItemContent>
      {admin ? (
        <ItemActions>
          <RowMenu label={`Actions for ${connection.name}`}>
            <DropdownMenuItem onSelect={() => open('check')}>
              <ShieldCheckIcon aria-hidden /> Check
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => open('sync')}>
              <SearchIcon aria-hidden /> Find repositories
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => open('edit')}>
              <PencilIcon aria-hidden /> Edit
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={() => open('delete')}>
              <Trash2Icon aria-hidden /> Delete
            </DropdownMenuItem>
          </RowMenu>
        </ItemActions>
      ) : null}
      {dialogs}
    </Item>
  );
}
