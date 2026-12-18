import { Alert, AlertDescription, AlertTitle, FormSection } from '@oakestra/ui';
import { PresetField, SelectField, SettingsForm, SwitchField, TextareaField, TextField, useSchemaForm } from '@oakestra/ui/form';
import { TriangleAlertIcon } from 'lucide-react';
import { useMemo } from 'react';
import { useWatch } from 'react-hook-form';
import { z } from 'zod';

import { type LLMEndpoint, type Repository, type RepositoryPatch, useUpdateRepository } from '../api';
import { useConnectionWording } from '../platforms/wording';

interface Values {
  /** The inverse of `enabled`, so the switch reads as the thing it does. */
  paused: boolean;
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

function toValues(repository: Repository): Values {
  return {
    paused: !repository.enabled,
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

const schema = z
  .object({
    paused: z.boolean(),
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

/** The PATCH body. Every field goes along, as the backend expects of this form. */
function toPatch(values: Values): RepositoryPatch {
  return {
    enabled: !values.paused,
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
          The commands below and commands chosen by the AI run inside a container, on one of your worker nodes. Only switch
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

/** The repository's own settings: whether and how it is polled, which model, the commands it may run, notes and placement. What runs on it is a workflow's business. */
export function RepositorySettings({ repository, endpoints, admin }: { repository: Repository; endpoints: LLMEndpoint[]; admin: boolean }) {
  const update = useUpdateRepository();
  const { name: forge } = useConnectionWording(repository.connection_id);
  const values = useMemo(() => toValues(repository), [repository]);
  const form = useSchemaForm({
    schema,
    values,
    onSubmit: (next: Values) => update.mutateAsync({ id: repository.id, patch: toPatch(next) }),
  });

  return (
    <SettingsForm form={form} errorTitle="Could not save the repository" readOnly={!admin} readOnlyNotice="Only an administrator can change these settings.">
      <FormSection id="polling" title="Polling and model" description={`How often ${forge} is asked for news, and which model does the work.`}>
        <SwitchField
          name="paused"
          label="Pause checks for this repository"
          description={`While paused, OakAssistant does not ask ${forge} for news here, so no workflow starts on it by itself and runs waiting for something on it wait longer. Runs started by hand still work. When you resume, what changed in the meantime is picked up.`}
        />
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
          label="Model server"
          emptyOption={{ label: 'The default model server' }}
          options={endpoints.map((e) => ({ value: e.id, label: e.is_default ? `${e.name} (default)` : e.name }))}
        />
        <TextField name="model" label="Model" description="Empty uses the model the model server is set up with." placeholder="Model of the model server" mono autoComplete="off" />
      </FormSection>
      <FormSection
        id="reproduction"
        title="Running commands"
        description="Whether an agent step that checks out this repository may run commands in it, for example to reproduce a reported bug or to test a fix before it is pushed. Without it the assistant can only read the code."
      >
        <SwitchField name="reproduction_enabled" label="Let the assistant run commands in this repository" />
        <ReproductionCommands />
      </FormSection>
      <FormSection id="notes" title="Notes">
        <TextareaField
          name="agent_notes"
          label="Notes for the assistant"
          description="Anything the assistant should know about this project. It reads this before every run."
          rows={4}
          placeholder="For example: we use conventional commits, tests live in tests/, ignore generated files."
        />
      </FormSection>
      <FormSection id="placement" title="Placement" description="Where its containers run. Without a cluster Oakestra chooses a worker node." collapsible summary={<PlacementSummary />}>
        <TextField name="placement_cluster" label="Cluster" mono autoComplete="off" />
        <TextField name="placement_node" label="Node" description="Only together with a cluster." mono autoComplete="off" />
      </FormSection>
    </SettingsForm>
  );
}
