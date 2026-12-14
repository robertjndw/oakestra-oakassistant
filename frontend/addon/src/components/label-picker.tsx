import { Button, cn, plural, Popover, PopoverContent, PopoverTrigger, Skeleton } from '@oakestra/ui';
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@oakestra/ui/command';
import { CheckIcon, ChevronsUpDownIcon, PlusIcon, RefreshCwIcon, TriangleAlertIcon } from 'lucide-react';
import { createContext, type ReactNode, useContext, useMemo, useState } from 'react';

import { errorText, type RepositoryLabel, useRepositoryLabels } from '../api';
import { useRepositoryWording } from '../platforms/wording';
import { LabelChip, LabelDot } from './label-chip';

const RepositoryIdContext = createContext<string | undefined>(undefined);

/** Names the repository whose labels the pickers below it offer. Without it they load nothing. */
export const LabelsRepository = RepositoryIdContext.Provider;

/** The repository's labels and how far loading them got. */
export interface LabelSource {
  /** `off`: no repository to ask (read-only views). */
  status: 'off' | 'loading' | 'error' | 'ready';
  labels: readonly RepositoryLabel[];
  /** The repository's label of this name; forges compare label names without case. */
  find: (name: string) => RepositoryLabel | undefined;
  error: unknown;
  refetch: () => void;
  refreshing: boolean;
  /** What to call the forge the labels come from. */
  forge: string;
}

const fold = (name: string) => name.trim().toLowerCase();
const has = (names: readonly string[], name: string) => names.some((n) => fold(n) === fold(name));

export function useLabelSource(): LabelSource {
  const repositoryId = useContext(RepositoryIdContext);
  const { data, error, isFetching, refetch } = useRepositoryLabels(repositoryId);
  const { name: forge } = useRepositoryWording(repositoryId);
  return useMemo(() => {
    const labels = data ?? [];
    const byName = new Map(labels.map((l) => [fold(l.name), l]));
    return {
      // A failed reload keeps the labels of the last good one.
      status: !repositoryId ? 'off' : data ? 'ready' : error ? 'error' : 'loading',
      labels,
      find: (name) => byName.get(fold(name)),
      error,
      refetch: () => void refetch(),
      refreshing: isFetching,
      forge,
    };
  }, [repositoryId, data, error, isFetching, refetch, forge]);
}

/** A chosen label as its pill: in the repository's colour and spelling when it has the label. */
function Chosen({ name, source, onRemove }: { name: string; source: LabelSource; onRemove?: () => void }) {
  const label = source.find(name);
  const missing = source.status === 'ready' && !label;
  return (
    <LabelChip
      name={label?.name ?? name}
      color={label?.color}
      missing={missing}
      onRemove={onRemove}
      icon={missing ? <TriangleAlertIcon aria-hidden className="oas:size-3 oas:shrink-0" /> : undefined}
    />
  );
}

/**
 * Label names as pills, coloured when a `LabelsRepository` above names the repository (admins
 * only, the colours come from the forge). Names the repository doesn't have stay plain and get
 * no warning, since these labels were already set.
 */
export function LabelNames({ names, className }: { names: readonly string[]; className?: string }) {
  const repositoryId = useContext(RepositoryIdContext);
  if (names.length === 0) return '-';
  // Without a repository nothing is fetched, so views outside one need no query client.
  return repositoryId ? <ColouredNames names={names} className={className} /> : <Names names={names} className={className} />;
}

function ColouredNames({ names, className }: { names: readonly string[]; className?: string }) {
  return <Names names={names} className={className} find={useLabelSource().find} />;
}

function Names({ names, className, find }: { names: readonly string[]; className?: string; find?: LabelSource['find'] }) {
  return (
    <span className="oas:inline-flex oas:max-w-full oas:flex-wrap oas:gap-1.5">
      {names.map((name) => {
        const label = find?.(name);
        return <LabelChip key={name} name={label?.name ?? name} color={label?.color} className={className} />;
      })}
    </span>
  );
}

interface MenuProps {
  source: LabelSource;
  selected: readonly string[];
  onToggle: (name: string) => void;
  /** Labels taken elsewhere (another row of the same list): not offered. */
  exclude?: readonly string[];
  /** The most labels that may be selected. */
  max?: number;
  /** Single choice: offers "No label" while one is chosen. */
  onClear?: () => void;
}

/** The searchable list inside a picker's popover. */
function LabelMenu({ source, selected, onToggle, exclude = [], max, onClear }: MenuProps) {
  const [search, setSearch] = useState('');
  const ready = source.status === 'ready';
  // Chosen names the repository does not have stay in the list, so they can be unticked.
  const items = [
    ...source.labels.filter((l) => has(selected, l.name) || !has(exclude, l.name)).map((label) => ({ label, missing: false })),
    ...selected.filter((name) => !source.find(name)).map((name) => ({ label: { name, color: '', description: '' }, missing: ready })),
  ];
  const full = max !== undefined && selected.length >= max;
  const typed = search.trim();
  // Without the list there is nothing to pick from, so a typed name is accepted.
  const custom = source.status === 'error' && typed !== '' && !has(selected, typed);

  return (
    <Command loop label="Filter labels">
      <CommandInput value={search} onValueChange={setSearch} placeholder={source.status === 'error' ? 'Type a label name' : 'Filter labels'} />
      {source.status === 'error' ? (
        <div role="alert" className="oas:space-y-2 oas:border-b oas:px-3 oas:py-2.5 oas:text-sm">
          <p className="oas:font-medium">The labels could not be loaded</p>
          <p className="oas:text-xs oas:text-pretty oas:text-muted-foreground">{errorText(source.error)}</p>
          <Button type="button" variant="outline" size="xs" loading={source.refreshing} onClick={source.refetch}>
            Try again
          </Button>
        </div>
      ) : null}
      <CommandList>
        {source.status === 'loading' ? (
          <div aria-label="Loading labels" role="status" className="oas:space-y-2 oas:p-3">
            {['oas:w-24', 'oas:w-36', 'oas:w-28', 'oas:w-32'].map((width) => (
              <div key={width} className="oas:flex oas:items-center oas:gap-2">
                <Skeleton className="oas:size-3 oas:rounded-full" />
                <Skeleton className={cn('oas:h-4', width)} />
              </div>
            ))}
          </div>
        ) : null}
        {ready ? <CommandEmpty>{source.labels.length === 0 ? 'This repository has no labels yet.' : 'No label matches.'}</CommandEmpty> : null}
        {onClear && selected.length > 0 && typed === '' ? (
          <CommandGroup>
            <CommandItem value="no label" onSelect={onClear} className="oas:text-muted-foreground">
              <span aria-hidden className="oas:size-4" />
              No label
            </CommandItem>
          </CommandGroup>
        ) : null}
        {items.length > 0 || custom ? (
          <CommandGroup>
            {items.map(({ label, missing }) => {
              const chosen = has(selected, label.name);
              return (
                <CommandItem
                  key={label.name}
                  value={label.name}
                  keywords={label.description ? [label.description] : undefined}
                  disabled={!chosen && full}
                  onSelect={() => onToggle(label.name)}
                  className="oas:items-start"
                >
                  <CheckIcon aria-hidden className={cn('oas:mt-0.5', chosen ? undefined : 'oas:opacity-0')} />
                  <LabelDot color={missing ? undefined : label.color} className="oas:mt-1" />
                  <span className="oas:min-w-0 oas:flex-1">
                    <span className="oas:block oas:truncate oas:font-medium">{label.name}</span>
                    {missing ? (
                      <span className="oas:block oas:text-xs oas:text-muted-foreground">Not a label of this repository</span>
                    ) : label.description ? (
                      <span className="oas:block oas:truncate oas:text-xs oas:text-muted-foreground">{label.description}</span>
                    ) : null}
                  </span>
                  {chosen ? <span className="oas:sr-only">, selected</span> : null}
                </CommandItem>
              );
            })}
            {custom ? (
              <CommandItem
                value={typed}
                disabled={full}
                onSelect={() => {
                  onToggle(typed);
                  setSearch('');
                }}
              >
                <PlusIcon aria-hidden />
                <span className="oas:truncate">Use &quot;{typed}&quot;</span>
              </CommandItem>
            ) : null}
          </CommandGroup>
        ) : null}
      </CommandList>
      {ready ? (
        <div className="oas:flex oas:items-center oas:justify-between oas:gap-2 oas:border-t oas:py-1 oas:pr-1 oas:pl-3 oas:text-xs oas:text-muted-foreground">
          <span aria-live="polite">
            {max !== undefined && full ? `${selected.length} selected, which is the limit` : onClear ? `${plural(source.labels.length, 'label')} on ${source.forge}` : `${selected.length} of ${source.labels.length} selected`}
          </span>
          <Button type="button" variant="ghost" size="icon-xs" aria-label={`Reload labels from ${source.forge}`} title={`Reload labels from ${source.forge}`} disabled={source.refreshing} onClick={source.refetch}>
            <RefreshCwIcon aria-hidden className={source.refreshing ? 'oas:animate-spin' : undefined} />
          </Button>
        </div>
      ) : null}
    </Command>
  );
}

interface ControlProps {
  id?: string;
  disabled?: boolean;
  'aria-describedby'?: string;
  'aria-invalid'?: boolean;
  /** Ids of what names the control; the control's own text (the chosen label) is read after them. */
  'aria-labelledby'?: string;
}

/** One label of the repository, or none: a select whose choices are the labels in their colours. */
export function LabelSelect({
  value,
  onChange,
  onBlur,
  source,
  placeholder = 'No label',
  exclude,
  defaultOpen = false,
  prefix,
  className,
  id,
  ...control
}: ControlProps & {
  /** The label's name, empty for none. */
  value: string;
  onChange: (name: string) => void;
  onBlur?: () => void;
  source: LabelSource;
  placeholder?: string;
  exclude?: readonly string[];
  defaultOpen?: boolean;
  /** Read out before the value, where no visible label names the control: "Label 2:". */
  prefix?: ReactNode;
  className?: string;
}) {
  const [open, setOpen] = useState(defaultOpen);
  const close = () => {
    setOpen(false);
    onBlur?.();
  };
  return (
    <Popover open={open} onOpenChange={(next) => (next ? setOpen(true) : close())}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="outline"
          id={id}
          {...control}
          aria-labelledby={control['aria-labelledby'] && id ? `${control['aria-labelledby']} ${id}` : undefined}
          className={cn('oas:h-9 oas:w-full oas:min-w-0 oas:justify-between oas:gap-2 oas:px-3 oas:font-normal', className)}
        >
          {prefix ? <span className="oas:sr-only">{prefix}</span> : null}
          {value ? <Chosen name={value} source={source} /> : <span className="oas:truncate oas:text-muted-foreground">{placeholder}</span>}
          <ChevronsUpDownIcon aria-hidden className="oas:text-muted-foreground" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="oas:w-80 oas:max-w-[calc(100vw-2rem)] oas:p-0">
        <LabelMenu
          source={source}
          selected={value ? [value] : []}
          exclude={exclude}
          onToggle={(name) => {
            // The repository's spelling, also when the stored one differs in case.
            onChange(fold(name) === fold(value) ? value : (source.find(name)?.name ?? name));
            close();
          }}
          onClear={() => {
            onChange('');
            close();
          }}
        />
      </PopoverContent>
    </Popover>
  );
}

/** Several labels of the repository: the chosen ones as removable pills, then the button that opens the list. */
export function LabelMultiSelect({
  value,
  onChange,
  onBlur,
  source,
  max,
  id,
  ...control
}: ControlProps & {
  value: readonly string[];
  onChange: (names: string[]) => void;
  onBlur?: () => void;
  source: LabelSource;
  max?: number;
}) {
  const [open, setOpen] = useState(false);
  const missing = source.status === 'ready' ? value.filter((name) => !source.find(name)).length : 0;
  const toggle = (name: string) =>
    onChange(has(value, name) ? value.filter((n) => fold(n) !== fold(name)) : [...value, source.find(name)?.name ?? name]);
  return (
    <div className="oas:space-y-2">
      <div className="oas:flex oas:flex-wrap oas:items-center oas:gap-1.5">
        {value.map((name) => (
          <Chosen key={fold(name)} name={name} source={source} onRemove={control.disabled ? undefined : () => toggle(name)} />
        ))}
        <Popover
          open={open}
          onOpenChange={(next) => {
            setOpen(next);
            if (!next) onBlur?.();
          }}
        >
          <PopoverTrigger asChild>
            <Button type="button" variant="outline" size="xs" id={id} {...control} className="oas:rounded-full oas:border-dashed oas:px-2.5">
              <PlusIcon aria-hidden />
              {value.length === 0 ? 'Choose labels' : 'Add or remove'}
            </Button>
          </PopoverTrigger>
          <PopoverContent align="start" className="oas:w-80 oas:max-w-[calc(100vw-2rem)] oas:p-0">
            <LabelMenu source={source} selected={value} onToggle={toggle} max={max} />
          </PopoverContent>
        </Popover>
      </div>
      {missing > 0 ? (
        <p className="oas:flex oas:items-start oas:gap-1.5 oas:text-xs oas:text-muted-foreground">
          <TriangleAlertIcon aria-hidden className="oas:mt-px oas:size-3.5 oas:shrink-0" />
          {missing === 1 ? 'One of these is' : `${missing} of these are`} not a label of this repository any more and has no effect.
        </p>
      ) : null}
    </div>
  );
}
