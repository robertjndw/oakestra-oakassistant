import { useAddonPath } from '@oakestra/dashboard-sdk';
import { Badge, Button, cn, Skeleton } from '@oakestra/ui';
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@oakestra/ui/command';
import { CheckIcon, LockIcon, PlusIcon, XIcon } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';

import { type Connection, errorText, type Repository, useConnections, useDiscoveries, useIsAdmin, useRepositories } from '../../api';
import { repositoryName } from '../model';

const FULL_NAME = /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/;

const refOf = (connection: Connection, fullName: string) => `${connection.name}:${fullName}`;

interface Choice {
  ref: string;
  fullName: string;
  private: boolean;
}

type Discovery = ReturnType<typeof useDiscoveries>[number];

/**
 * One account's repositories: what it can see, plus the ones already added, so a failed listing
 * still leaves those to pick.
 */
function AccountGroup({ connection, discovery, added, value, typed, showName, onToggle }: { connection: Connection; discovery: Discovery; added: readonly Repository[]; value: readonly string[]; typed: string; showName: boolean; onToggle: (ref: string) => void }) {
  const seen = new Map<string, Choice>();
  for (const r of discovery.data?.repositories ?? []) seen.set(r.full_name.toLowerCase(), { ref: refOf(connection, r.full_name), fullName: r.full_name, private: r.private });
  for (const r of added) if (!seen.has(r.full_name.toLowerCase())) seen.set(r.full_name.toLowerCase(), { ref: refOf(connection, r.full_name), fullName: r.full_name, private: false });
  const choices = [...seen.values()].sort((a, b) => a.fullName.localeCompare(b.fullName));
  // A name the listing does not show may still be reachable (the listing is capped), so it can be typed; the server checks it on save.
  const custom = FULL_NAME.test(typed) && !seen.has(typed.toLowerCase()) && !value.includes(refOf(connection, typed));
  return (
    <CommandGroup heading={showName ? connection.name : undefined}>
      {discovery.isError ? (
        <p role="alert" className="oas:px-2 oas:py-1.5 oas:text-xs oas:text-destructive">
          Could not list the repositories of {connection.name}: {errorText(discovery.error)}
        </p>
      ) : null}
      {choices.map((c) => {
        const chosen = value.includes(c.ref);
        return (
          <CommandItem key={c.ref} value={c.ref} keywords={[c.fullName]} onSelect={() => onToggle(c.ref)}>
            <CheckIcon aria-hidden className={cn(chosen ? undefined : 'oas:opacity-0')} />
            <span className="oas:min-w-0 oas:flex-1 oas:truncate">{c.fullName}</span>
            {c.private ? (
              <span className="oas:flex oas:items-center oas:gap-1 oas:text-xs oas:text-muted-foreground">
                <LockIcon aria-hidden className="oas:size-3" />
                private
              </span>
            ) : null}
            {chosen ? <span className="oas:sr-only">, chosen</span> : null}
          </CommandItem>
        );
      })}
      {custom ? (
        <CommandItem value={refOf(connection, typed)} keywords={[typed]} onSelect={() => onToggle(refOf(connection, typed))}>
          <PlusIcon aria-hidden />
          <span className="oas:truncate">
            Use {typed}
            {showName ? ` on ${connection.name}` : ''}
          </span>
        </CommandItem>
      ) : null}
    </CommandGroup>
  );
}

/**
 * The open list. Mounted only while it is open, because listing calls the forge.
 *
 * Waits for every account before showing a row. Late rows would sort in above the ones already
 * there, and the highlight would stay on a row that got pushed out of view, so Enter would pick that.
 */
function Suggestions({ accounts, value, typed, onToggle }: { accounts: readonly Connection[]; value: readonly string[]; typed: string; onToggle: (ref: string) => void }) {
  const repositories = useRepositories();
  const discoveries = useDiscoveries(accounts.map((c) => c.id));
  if (repositories.isPending || discoveries.some((d) => d.isPending)) {
    return (
      <div role="status" aria-label="Loading the repositories" className="oas:space-y-2 oas:p-3">
        <Skeleton className="oas:h-4 oas:w-40" />
        <Skeleton className="oas:h-4 oas:w-32" />
      </div>
    );
  }
  return (
    <>
      <CommandEmpty>{FULL_NAME.test(typed) ? 'Not listed.' : 'No repository matches. Type owner/name to use one that is not listed.'}</CommandEmpty>
      {accounts.map((c, i) => (
        <AccountGroup
          key={c.id}
          connection={c}
          discovery={discoveries[i]!}
          added={(repositories.data ?? []).filter((r) => r.connection_id === c.id)}
          value={value}
          typed={typed}
          showName={accounts.length > 1}
          onToggle={onToggle}
        />
      ))}
    </>
  );
}

/**
 * The repositories a Repository trigger listens to, as `connection:owner/name`. Suggestions from what
 * the accounts can see open on a click, typing or ArrowDown, but not on focus alone; the accounts'
 * listings are fetched only then too. A repository that is not added yet is added by the server when the
 * workflow is saved. Readers see the chosen names only.
 */
export function RepositoryPicker({ value, onChange, readOnly, labelledBy }: { value: readonly string[]; onChange: (next: string[]) => void; readOnly: boolean; labelledBy?: string }) {
  const admin = useIsAdmin();
  const path = useAddonPath();
  const connections = useConnections();
  const repositories = useRepositories();
  const [search, setSearch] = useState('');
  // A click or ArrowDown opens the list without typing, for someone who wants to browse what the accounts can see.
  const [browsing, setBrowsing] = useState(false);
  const toggle = (ref: string) => onChange(value.includes(ref) ? value.filter((v) => v !== ref) : [...value, ref]);
  const close = () => {
    setSearch('');
    setBrowsing(false);
  };
  const choose = (ref: string) => {
    toggle(ref);
    close();
  };

  // The repositories the server already knows, to link their settings and to show one that was paused.
  const knownAs = (ref: string): Repository | undefined =>
    repositories.data?.find((r) => {
      const account = connections.data?.find((c) => c.id === r.connection_id);
      return account !== undefined && refOf(account, r.full_name) === ref;
    });

  const chosen =
    value.length === 0 ? (
      <p className="oas:text-sm oas:text-muted-foreground">No repository chosen yet.</p>
    ) : (
      <ul aria-label="Chosen repositories" className="oas:flex oas:flex-wrap oas:gap-1.5">
        {value.map((ref) => {
          const known = knownAs(ref);
          return (
            <li key={ref} className={`oas:flex oas:items-center oas:gap-1 oas:rounded-md oas:border oas:bg-muted/40 oas:py-0.5 oas:pl-2 oas:text-sm ${readOnly ? 'oas:pr-2' : 'oas:pr-0.5'}`} title={ref}>
              {known ? (
                <Link to={path('integrations', 'repositories', known.id)} className="oas:underline-offset-2 oas:hover:underline">
                  {repositoryName(ref)}
                </Link>
              ) : (
                repositoryName(ref)
              )}
              {known && !known.enabled ? (
                <Badge variant="outline" className="oas:h-5 oas:px-1.5 oas:text-xs oas:font-normal">
                  Paused
                </Badge>
              ) : null}
              {readOnly ? null : (
                <Button type="button" variant="ghost" size="icon-xs" aria-label={`Remove ${repositoryName(ref)}`} onClick={() => toggle(ref)}>
                  <XIcon aria-hidden />
                </Button>
              )}
            </li>
          );
        })}
      </ul>
    );

  if (readOnly || !admin) return <div className="oas:flex oas:flex-col oas:gap-2">{chosen}</div>;

  const accounts = connections.data ?? [];
  const typed = search.trim();
  const open = browsing || search !== '';
  return (
    <div className="oas:flex oas:flex-col oas:gap-2">
      {chosen}
      {connections.isPending ? <Skeleton className="oas:h-24 oas:w-full" /> : null}
      {connections.isError ? <p className="oas:text-sm oas:text-destructive">Could not load the accounts: {errorText(connections.error)}</p> : null}
      {connections.data && accounts.length === 0 ? (
        <p className="oas:text-sm oas:text-muted-foreground">
          No account can watch repositories yet.{' '}
          <Link to={path('integrations')} className="oas:underline oas:underline-offset-2">
            Set one up under Integrations
          </Link>
          .
        </p>
      ) : null}
      {accounts.length > 0 ? (
        <Command
          loop
          label="Repositories to choose from"
          className="oas:rounded-md oas:border oas:[&_[data-slot=command-input-wrapper]]:border-b-0"
          aria-labelledby={labelledBy}
          onBlur={(e) => {
            if (!e.currentTarget.contains(e.relatedTarget)) close();
          }}
          onKeyDown={(e) => {
            if (e.key === 'Escape' && open) {
              e.preventDefault();
              e.stopPropagation();
              close();
            } else if (e.key === 'ArrowDown' && !open) {
              setBrowsing(true);
            }
          }}
        >
          <CommandInput value={search} onValueChange={setSearch} onClick={() => setBrowsing(true)} placeholder="Search, or type owner/name" />
          {open ? (
            // Keeps the focus in the input while an item is clicked, so the blur does not close the list first.
            <CommandList className="oas:max-h-56 oas:border-t" onMouseDown={(e) => e.preventDefault()}>
              <Suggestions accounts={accounts} value={value} typed={typed} onToggle={choose} />
            </CommandList>
          ) : null}
        </Command>
      ) : null}
    </div>
  );
}
