import { describe, expect, it } from 'vitest';

import { catalogFixture } from '../../test/designer';
import { templateDefinition } from '../../test/fixtures';
import type { Match, WorkflowDefinition } from '../api';
import { runTargets } from './run-workflow-form';

const catalog = catalogFixture();

const withEvents = (events: Match[]): WorkflowDefinition => ({ name: 'w', triggers: [{ repository: { repositories: [], events } }], steps: [] });

describe('runTargets', () => {
  it.each([
    ['issue events only', [{ event: 'issue.opened' }, { event: 'issue.assigned_to_assistant' }], ['issue']],
    ['pull events only', [{ event: 'pull.opened' }, { event: 'pull.head_changed' }], ['pull']],
    ['a command about pull requests', [{ command: 'review', on: 'pull' }], ['pull']],
    ['issue and pull events', [{ event: 'issue.opened' }, { event: 'pull.opened' }], ['issue', 'pull']],
    ['a comment fits either', [{ event: 'comment.created' }], ['issue', 'pull']],
    ['a command without on fits either', [{ command: 'go' }], ['issue', 'pull']],
    ['an issue event with a comment', [{ event: 'issue.opened' }, { event: 'comment.created' }], ['issue', 'pull']],
    ['a matcher without anything', [{}], ['issue', 'pull']],
    ['no events', [], ['issue', 'pull']],
  ] satisfies [string, Match[], string[]][])('%s', (_, events, kinds) => {
    expect(runTargets(withEvents(events), catalog).kinds).toEqual(kinds);
  });

  // Enrichment lists workflow.started, which can be about either kind.
  it.each([
    ['triage', ['issue']],
    ['enrichment', ['issue', 'pull']],
    ['fix-with-approval', ['issue']],
    ['review', ['pull']],
    ['issue-assistant', ['issue']],
  ])('the %s template', (id, kinds) => {
    expect(runTargets(templateDefinition(id), catalog).kinds).toEqual(kinds);
  });
});
