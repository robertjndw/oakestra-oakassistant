import { Alert, AlertDescription, AlertTitle, FormSection } from '@oakestra/ui';
import { countDirty, countErrors, focusFirstInvalid, PresetField, SelectField, SettingsForm, SwitchField, TextareaField, TextField, useSchemaForm } from '@oakestra/ui/form';
import { TriangleAlertIcon } from 'lucide-react';
import { useEffect, useMemo, useRef } from 'react';
import { type FieldValues, useFormState, useWatch } from 'react-hook-form';
import { z } from 'zod';

import { type Feature, type FeatureOptions, type LLMEndpoint, type Mode, type Repository, type RepositoryPatch, useUpdateRepository } from '../api';
import { useConnectionWording } from '../platforms/wording';
import { FeatureSection, optionsFromForm, optionsPatch, optionsSchema, optionsToForm } from './feature-options';

/** Suggest is what the backend uses for a feature that was never configured. */
const DEFAULT_MODE: Mode = 'suggest';

interface Values {
  features: Record<string, { mode: Mode; options: FeatureOptions }>;
  poll_interval_seconds: number | null;
  /** Empty for the default server. */
  llm_endpoint_id: string;
  model: string;
  reproduction_enabled: boolean;
  setup_command: string;
  test_command: string;
  agent_notes: string;
  placement_cluster: string;
  placement_node: string;
}

function toValues(repository: Repository, features: readonly Feature[]): Values {
  return {
    features: Object.fromEntries(
      features.map((f) => [f.id, { mode: repository.features[f.id]?.mode ?? DEFAULT_MODE, options: optionsToForm(f, repository.features[f.id]?.options) }]),
    ),
    poll_interval_seconds: repository.poll_interval_seconds || null,
    llm_endpoint_id: repository.llm_endpoint_id ?? '',
    model: repository.model,
    reproduction_enabled: repository.reproduction_enabled,
    setup_command: repository.setup_command,
    test_command: repository.test_command,
    agent_notes: repository.agent_notes,
    placement_cluster: repository.placement_cluster,
    placement_node: repository.placement_node,
  };
}

function schemaFor(features: readonly Feature[]) {
  return z
    .object({
      features: z.object(
        Object.fromEntries(features.map((f) => [f.id, z.object({ mode: z.enum(['off', 'suggest', 'apply']), options: optionsSchema(f) })])),
      ),
      poll_interval_seconds: z
        .number({ error: 'Enter a number of seconds.' })
        .int('Use a whole number of seconds.')
        .min(15, 'At least 15 seconds. Choose Default to use the one from the settings.')
        .nullable(),
      llm_endpoint_id: z.string(),
      model: z.string(),
      reproduction_enabled: z.boolean(),
      setup_command: z.string(),
      test_command: z.string(),
      agent_notes: z.string(),
      placement_cluster: z.string(),
      placement_node: z.string(),
    })
    .superRefine((values, ctx) => {
      if (values.placement_node.trim() && !values.placement_cluster.trim()) {
        ctx.addIssue({ code: 'custom', path: ['placement_node'], message: 'A node can only be named together with its cluster.' });
      }
    }) as unknown as z.ZodType<Values, Values>;
}

/**
 * The PATCH body. Every top-level field goes along, as the backend expects of this form; a
 * feature's mode goes along once the repository has one stored or it is changed, its options only
 * when they differ from what is stored.
 */
function toPatch(values: Values, repository: Repository, features: readonly Feature[]): RepositoryPatch {
  const payload: NonNullable<RepositoryPatch['features']> = {};
  for (const [id, stored] of Object.entries(repository.features)) payload[id] = { mode: stored.mode };
  for (const feature of features) {
    const edited = values.features[feature.id];
    if (!edited) continue;
    if (feature.id in repository.features || edited.mode !== DEFAULT_MODE) payload[feature.id] = { mode: edited.mode };
    const options = optionsPatch(feature.default_options, repository.features[feature.id]?.options, optionsFromForm(feature, edited.options));
    if (options !== undefined) payload[feature.id] = { ...payload[feature.id], options };
  }
  return {
    features: payload,
    poll_interval_seconds: values.poll_interval_seconds,
    llm_endpoint_id: values.llm_endpoint_id,
    model: values.model.trim(),
    reproduction_enabled: values.reproduction_enabled,
    setup_command: values.setup_command,
    test_command: values.test_command,
    agent_notes: values.agent_notes,
    placement_cluster: values.placement_cluster.trim(),
    placement_node: values.placement_node.trim(),
  };
}

function ReproductionCommands() {
  const on = useWatch({ name: 'reproduction_enabled' }) as boolean;
  if (!on) return null;
  return (
    <>
      <Alert variant="warning">
        <TriangleAlertIcon aria-hidden />
        <AlertTitle>This runs code from the repository</AlertTitle>
        <AlertDescription>
          The commands below and commands chosen by the AI run inside the job container, on one of your worker nodes. Only switch
          this on for repositories you trust.
        </AlertDescription>
      </Alert>
      <TextField name="setup_command" label="Setup command" description="Run once before anything else, usually installing dependencies." placeholder="npm ci" mono autoComplete="off" spellCheck={false} />
      <TextField name="test_command" label="Test command" description="How the repository's tests are started." placeholder="npm test" mono autoComplete="off" spellCheck={false} />
    </>
  );
}

function PlacementSummary() {
  const [cluster, node] = useWatch({ name: ['placement_cluster', 'placement_node'] }) as [string, string];
  if (!cluster.trim()) return 'Oakestra chooses';
  return node.trim() ? `${cluster.trim()}, node ${node.trim()}` : cluster.trim();
}

/** Tab id for the repository-wide settings. Feature tabs use the feature id. */
export const GENERAL_TAB = 'general';

/** Only bug enrichment reproduces bugs, so the reproduction settings live on its tab when the backend has it. */
const REPRODUCTION_FEATURE = 'bug_enrichment';

const REPRODUCTION_FIELDS = new Set(['reproduction_enabled', 'setup_command', 'test_command']);

/** The tabs that hold at least one field of `tree` (dirty fields or errors). */
function tabsOf(tree: FieldValues | undefined, features: readonly Feature[], count: (node: unknown) => number): string[] {
  if (!tree) return [];
  const reproductionTab = features.some((f) => f.id === REPRODUCTION_FEATURE) ? REPRODUCTION_FEATURE : GENERAL_TAB;
  const found = new Set<string>();
  for (const [key, node] of Object.entries(tree)) {
    if (key === 'features') {
      for (const [id, sub] of Object.entries((node ?? {}) as Record<string, unknown>)) if (count(sub) > 0) found.add(id);
    } else if (count(node) > 0) {
      found.add(REPRODUCTION_FIELDS.has(key) ? reproductionTab : GENERAL_TAB);
    }
  }
  // Keep tab order: a failed save opens the first entry.
  return [GENERAL_TAB, ...features.map((f) => f.id)].filter((id) => found.has(id));
}

export interface TabStatus {
  dirty: string[];
  invalid: string[];
}

/**
 * Tells the page which tabs have unsaved or invalid fields. Fields on other tabs are not mounted,
 * so the form can't focus them itself: after a failed save this switches to the first tab with an
 * error, unless the current tab has one.
 */
function TabWatcher({
  tab,
  features,
  onTab,
  onStatus,
}: {
  tab: string;
  features: readonly Feature[];
  onTab: (tab: string) => void;
  onStatus: (status: TabStatus) => void;
}) {
  const { dirtyFields, errors, submitCount, isSubmitting } = useFormState();
  const dirty = tabsOf(dirtyFields, features, countDirty);
  const invalid = tabsOf(errors, features, countErrors);
  const key = `${dirty.join()}|${invalid.join()}`;
  useEffect(() => {
    onStatus({ dirty, invalid });
    // dirty and invalid are new arrays on every render, so depend on their joined key.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, onStatus]);

  const anchor = useRef<HTMLSpanElement>(null);
  const handled = useRef(submitCount);
  useEffect(() => {
    if (isSubmitting || submitCount === handled.current) return;
    handled.current = submitCount;
    const first = invalid[0];
    if (first === undefined || invalid.includes(tab)) return;
    onTab(first);
    // Two frames: one for the tab to mount its fields, one for them to pick up the errors.
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => focusFirstInvalid(anchor.current?.closest('form') ?? null));
    });
    return () => cancelAnimationFrame(frame);
    // Once per finished save, not on every edit after it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isSubmitting, submitCount]);
  return <span ref={anchor} hidden />;
}

/**
 * All settings of one repository in a single form and save bar, rendered one tab at a time.
 * react-hook-form keeps the values of unmounted fields, so switching tabs keeps drafts and Save
 * sends everything.
 */
export function RepositorySettings({
  repository,
  features,
  endpoints,
  decisionModel,
  admin,
  tab,
  onTab,
  onStatus,
}: {
  repository: Repository;
  features: Feature[];
  endpoints: LLMEndpoint[];
  decisionModel?: string;
  admin: boolean;
  /** A feature id or `GENERAL_TAB`. */
  tab: string;
  onTab: (tab: string) => void;
  onStatus: (status: TabStatus) => void;
}) {
  const update = useUpdateRepository();
  const { name: forge } = useConnectionWording(repository.connection_id);
  const values = useMemo(() => toValues(repository, features), [repository, features]);
  const schema = useMemo(() => schemaFor(features), [features]);
  const form = useSchemaForm({
    schema,
    values,
    onSubmit: (next: Values) => update.mutateAsync({ id: repository.id, patch: toPatch(next, repository, features) }),
  });

  const reproductionHere = features.some((f) => f.id === REPRODUCTION_FEATURE) ? tab === REPRODUCTION_FEATURE : tab === GENERAL_TAB;
  const feature = features.find((f) => f.id === tab);

  return (
    <SettingsForm form={form} errorTitle="Could not save the repository" readOnly={!admin} readOnlyNotice="Only an administrator can change these settings.">
      <TabWatcher tab={tab} features={features} onTab={onTab} onStatus={onStatus} />
      {feature ? <FeatureSection key={feature.id} feature={feature} repositoryId={repository.id} decisionModel={decisionModel} readOnly={!admin} /> : null}
      {tab === GENERAL_TAB ? (
        <FormSection id="polling" title="Polling and model" description={`How often ${forge} is asked for news, and which model does the work.`}>
          <PresetField
            name="poll_interval_seconds"
            label="Time between checks"
            description={`OakAssistant asks ${forge} regularly whether there is a new pull request, issue or comment. Default uses the time from the settings.`}
            unit="seconds"
            presets={[
              { value: null, label: 'Default' },
              { value: 60, label: '1 min' },
              { value: 300, label: '5 min' },
              { value: 900, label: '15 min' },
            ]}
            format={(n) => n.toLocaleString('en')}
          />
          <SelectField
            name="llm_endpoint_id"
            label="Language model server"
            emptyOption={{ label: 'The default server' }}
            options={endpoints.map((e) => ({ value: e.id, label: e.is_default ? `${e.name} (default)` : e.name }))}
          />
          <TextField name="model" label="Model" description="Empty uses the model the server is set up with." placeholder="Model of the server" mono autoComplete="off" />
        </FormSection>
      ) : null}
      {reproductionHere ? (
        <FormSection id="reproduction" title="Reproducing bugs" description={`For bug reports the assistant can run the repository's own commands and report whether the bug shows up.${features.some((f) => f.id === 'fix_issue') ? ' Fix issue runs the same commands to test its changes.' : ''}`}>
          <SwitchField name="reproduction_enabled" label="Try to reproduce bug reports" />
          <ReproductionCommands />
        </FormSection>
      ) : null}
      {tab === GENERAL_TAB ? (
        <>
          <FormSection id="notes" title="Notes">
            <TextareaField
              name="agent_notes"
              label="Notes for the assistant"
              description="Anything the assistant should know about this project. It reads this before every job."
              rows={4}
              placeholder="For example: we use conventional commits, tests live in tests/, ignore generated files."
            />
          </FormSection>
          <FormSection id="placement" title="Placement" description="Where job containers run. Without a cluster Oakestra chooses a worker node." collapsible summary={<PlacementSummary />}>
            <TextField name="placement_cluster" label="Cluster" mono autoComplete="off" />
            <TextField name="placement_node" label="Node" description="Only together with a cluster." mono autoComplete="off" />
          </FormSection>
        </>
      ) : null}
    </SettingsForm>
  );
}
