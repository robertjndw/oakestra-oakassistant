import type { Catalog, WorkflowDefinition } from '../src/api/types';
import realCatalog from './catalog.json';

/** Every kind of container, references of each kind, and keys the types do not know. */
export const sample = (): WorkflowDefinition => ({
  name: 'Sample',
  triggers: [{ id: 'hook', event: 'webhook.received', ui: { x: 1 } }],
  vendor_key: { keep: true },
  if: { field: 'event.body.kind', is: 'alert' },
  cancel_on: { stop: [{ command: 'stop', of: 'look' }] },
  steps: [
    { id: 'look', uses: 'agent', with: { prompt: 'Look at {{ event.body }}' } },
    {
      id: 'route',
      ui: { tone: 'alert' },
      branch: {
        cases: [
          {
            name: 'urgent',
            if: { field: 'steps.look.output.urgent', is: true },
            steps: [{ id: 'ping', uses: 'notify.send', with: { text: '{{ steps.look.output.title }} and {{ steps.ping_b.x }}' } }, { id: 'ping2', uses: 'notify.send' }],
          },
          { name: 'normal', steps: [{ id: 'ping_b', uses: 'notify.send' }] },
        ],
        else: [{ id: 'issue', uses: 'forge.create_issue', with: { title: '{{ steps.look.output.title }}' } }],
      },
    },
    {
      id: 'both',
      parallel: {
        lanes: [
          { name: 'a', steps: [{ id: 'lane_a', uses: 'agent' }] },
          { name: 'b', steps: [{ id: 'lane_b', uses: 'agent' }] },
        ],
      },
    },
    {
      id: 'loop',
      repeat: {
        max: 3,
        until: { field: 'steps.check.done', is: true },
        steps: [
          { id: 'check', uses: 'agent', with: { prompt: 'Again: {{ loop.previous.check.v }} (the steps.check text is prose)' } },
          { id: 'next', if: { all: [{ field: 'steps.check.done', is: false }, { field: 'steps.look.x', is: '{{ steps.check.y }}' }] }, uses: 'agent' },
        ],
      },
    },
  ],
  finally: [{ id: 'fin', uses: 'forge.comment', with: { body: '{{ steps.look.output.title }} {{ steps.lane_a.r }}' } }],
});


/**
 * The catalog the server serves, generated from blocks.MustCatalog() (see test/catalog.json), with the
 * trigger nodes the server lists in front of the events where the file predates them.
 */
export const catalogFixture = (): Catalog => {
  const catalog = structuredClone(realCatalog) as Catalog;
  const event = (name: string) => catalog.events.find((e) => e.name === name)!;
  const itemless = (id: string, name: string) => ({ id, title: event(name).title ?? name, description: event(name).description, icon: event(name).icon, category: 'General', events: [name] });
  catalog.triggers ??= [
    {
      id: 'repository',
      title: 'Repository',
      description: 'Something happens in a repository: an issue or pull request, a comment command, another workflow.',
      icon: 'folder-git-2',
      category: 'Repository',
      events: catalog.events.filter((e) => (e.source === 'repository' || e.source === 'workflow') && !e.watched).map((e) => e.name),
      requires: 'connection',
    },
    itemless('webhook', 'webhook.received'),
    itemless('schedule', 'schedule.due'),
    itemless('manual', 'manual.started'),
  ];
  return catalog;
};
