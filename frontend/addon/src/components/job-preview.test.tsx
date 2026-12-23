import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { JobPreview } from './job-preview';

describe('JobPreview', () => {
  it('links to the posted text on the forge', () => {
    render(<JobPreview forge="GitHub" dryRun={false} preview={{ kind: 'comment', body: 'Hi', posted: true, url: 'https://github.com/o/r/issues/1#c' }} />);
    expect(screen.getByRole('link', { name: /^Open it on GitHub/ }).getAttribute('href')).toBe('https://github.com/o/r/issues/1#c');
  });

  it('names the code host neutrally until its platform is known', () => {
    render(<JobPreview dryRun preview={{ kind: 'comment', body: 'Hi', posted: false }} />);
    expect(screen.getByText(/The code host was not changed\./)).toBeTruthy();
  });

  it('says a message went to its integration and not to the forge', () => {
    const preview = { kind: 'message', title: 'team-chat', body: 'Hi', posted: true };
    const { rerender } = render(<JobPreview forge="GitHub" dryRun={false} preview={preview} />);
    expect(screen.getByText('The message below went to team-chat.')).toBeTruthy();
    expect(screen.queryByText(/GitHub/)).toBeNull();
    rerender(<JobPreview forge="GitHub" dryRun preview={{ ...preview, posted: false }} />);
    expect(screen.getByText('Nothing was sent')).toBeTruthy();
  });

  it('shows no posting notice for the draft of an agent step', () => {
    render(<JobPreview draft dryRun={false} preview={{ kind: 'comment', body: 'Hi', posted: false }} />);
    expect(screen.getByText('This step writes nothing itself. A later step may post it.')).toBeTruthy();
    expect(screen.queryByText('Nothing was posted')).toBeNull();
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
