import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { JobPreview } from './job-preview';

describe('JobPreview', () => {
  it('links to the posted text on the forge', () => {
    render(<JobPreview forge="GitHub" dryRun={false} preview={{ kind: 'comment', body: 'Hi', posted: true, url: 'https://github.com/o/r/issues/1#c' }} />);
    expect(screen.getByRole('link', { name: /^Open it on GitHub/ }).getAttribute('href')).toBe('https://github.com/o/r/issues/1#c');
  });

  it('names the forge neutrally until its platform is known', () => {
    render(<JobPreview dryRun preview={{ kind: 'comment', body: 'Hi', posted: false }} />);
    expect(screen.getByText(/The forge was not changed\./)).toBeTruthy();
  });

  it('says a message went to its integration and not to the forge', () => {
    const preview = { kind: 'message', title: 'team-chat', body: 'Hi', posted: true };
    const { rerender } = render(<JobPreview forge="GitHub" dryRun={false} preview={preview} />);
    expect(screen.getByText('The message below went to team-chat.')).toBeTruthy();
    expect(screen.queryByText(/GitHub/)).toBeNull();
    rerender(<JobPreview forge="GitHub" dryRun preview={{ ...preview, posted: false }} />);
    expect(screen.getByText('Nothing was sent')).toBeTruthy();
  });

  it('does not call a read request unposted', () => {
    render(<JobPreview dryRun={false} preview={{ kind: 'request', title: 'GET billing /x', body: 'The service answered 200.', posted: false }} />);
    expect(screen.getByText('Sent')).toBeTruthy();
    expect(screen.queryByText('Nothing was posted')).toBeNull();
  });

  it('never turns a non-web address into a link', () => {
    render(<JobPreview forge="GitHub" dryRun={false} preview={{ kind: 'comment', body: 'Hi', posted: true, url: 'javascript:alert(1)' }} />);
    expect(screen.queryByRole('link')).toBeNull();
    expect(screen.getByText('The text below is now on GitHub.')).toBeTruthy();
  });

  it('says a comment left out by the comment setting was skipped on purpose, while the labels were set', () => {
    render(<JobPreview dryRun={false} preview={{ kind: 'comment', body: 'Triage', posted: true, no_comment: true, labels: ['bug'] }} />);
    expect(screen.getByText('No comment, on purpose')).toBeTruthy();
    expect(screen.getByText(/labels, assignee and issue type below were still set/)).toBeTruthy();
    expect(screen.getByText('Not posted')).toBeTruthy();
    expect(screen.queryByText('Nothing was posted')).toBeNull();
    expect(screen.getByText('Triage')).toBeTruthy();
  });

  it('says nothing changed when the comment was left out and there was nothing else to set', () => {
    render(<JobPreview dryRun={false} preview={{ kind: 'comment', body: 'Triage', posted: false, no_comment: true }} />);
    expect(screen.getByText('No comment, on purpose')).toBeTruthy();
    expect(screen.getByText(/nothing else to change/)).toBeTruthy();
  });

  it('keeps the dry run notice and mentions the comment setting', () => {
    render(<JobPreview dryRun preview={{ kind: 'comment', body: 'Triage', posted: false, no_comment: true }} />);
    expect(screen.getByText('Nothing was posted')).toBeTruthy();
    expect(screen.getByText(/comment setting would leave the comment out/)).toBeTruthy();
  });

  it.each([
    ['plan', 'Plan'],
    ['pull', 'Pull request'],
    ['feedback', 'Feedback'],
    ['comment', 'Comment'],
  ])('titles a %s preview', (kind, title) => {
    render(<JobPreview dryRun={false} preview={{ kind, body: 'Text', posted: true }} />);
    expect(screen.getByRole('heading', { name: title })).toBeTruthy();
  });

  it('lists the changed files, marks deleted ones and shows the branch and the short commit', () => {
    render(
      <JobPreview
        forge="GitHub"
        dryRun={false}
        preview={{
          kind: 'pull',
          title: 'fix: stop the retry loop',
          body: 'Fixes it',
          posted: true,
          url: 'https://github.com/o/r/pull/9',
          files: [{ path: 'src/a.go' }, { path: 'old.go', deleted: true }],
          branch: 'oakassistant/fix-1',
          commit: '0123456789abcdef',
        }}
      />,
    );
    const title = screen.getByText('fix: stop the retry loop');
    expect(title.compareDocumentPosition(screen.getByText('Fixes it')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getByText('Changed files (2)')).toBeTruthy();
    expect(screen.getByText('src/a.go')).toBeTruthy();
    expect(screen.getByText('(deleted)')).toBeTruthy();
    expect(screen.getByText('oakassistant/fix-1')).toBeTruthy();
    expect(screen.getByText('0123456')).toBeTruthy();
    expect(screen.getByRole('link', { name: /^Open it on GitHub/ }).getAttribute('href')).toBe('https://github.com/o/r/pull/9');
  });
});
