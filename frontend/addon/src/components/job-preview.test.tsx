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
});
