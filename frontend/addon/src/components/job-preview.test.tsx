import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { JobPreview } from './job-preview';

describe('JobPreview', () => {
  it('links to the posted text on the forge', () => {
    render(<JobPreview dryRun={false} preview={{ kind: 'comment', body: 'Hi', posted: true, url: 'https://github.com/o/r/issues/1#c' }} />);
    expect(screen.getByRole('link', { name: 'Open it on GitHub' }).getAttribute('href')).toBe('https://github.com/o/r/issues/1#c');
  });

  it('never turns a non-web address into a link', () => {
    render(<JobPreview dryRun={false} preview={{ kind: 'comment', body: 'Hi', posted: true, url: 'javascript:alert(1)' }} />);
    expect(screen.queryByRole('link')).toBeNull();
    expect(screen.getByText('The text below is now on GitHub.')).toBeTruthy();
  });
});
