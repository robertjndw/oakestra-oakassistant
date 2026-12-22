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
    { id: 'look', uses: 'agent.run', with: { prompt: 'Look at {{ event.body }}' } },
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
        else: [{ id: 'issue', uses: 'forge.open_issue', with: { title: '{{ steps.look.output.title }}' } }],
      },
    },
    {
      id: 'both',
      parallel: {
        lanes: [
          { name: 'a', steps: [{ id: 'lane_a', uses: 'agent.run' }] },
          { name: 'b', steps: [{ id: 'lane_b', uses: 'agent.run' }] },
        ],
      },
    },
    {
      id: 'loop',
      repeat: {
        max: 3,
        until: { field: 'steps.check.done', is: true },
        steps: [
          { id: 'check', uses: 'agent.run', with: { prompt: 'Again: {{ loop.previous.check.v }} (the steps.check text is prose)' } },
          { id: 'next', if: { all: [{ field: 'steps.check.done', is: false }, { field: 'steps.look.x', is: '{{ steps.check.y }}' }] }, uses: 'agent.run' },
        ],
      },
    },
  ],
  finally: [{ id: 'fin', uses: 'forge.comment', with: { body: '{{ steps.look.output.title }} {{ steps.lane_a.r }}' } }],
});


/** The catalog the server serves, generated from blocks.MustCatalog() (see test/catalog.json). */
export const catalogFixture = (): Catalog => structuredClone(realCatalog) as Catalog;
