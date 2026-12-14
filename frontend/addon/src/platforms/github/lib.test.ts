import { describe, expect, it } from 'vitest';

import { githubAppsUrl, MAX_APP_NAME, suggestedAppName } from './lib';

describe('suggestedAppName', () => {
  it('puts the organization in front and stays within the limit of GitHub', () => {
    expect(suggestedAppName('')).toBe('');
    expect(suggestedAppName(' acme ')).toBe('acme-oakassistant');
    const long = suggestedAppName('a'.repeat(39));
    expect(long).toBe(`${'a'.repeat(21)}-oakassistant`);
    expect(long).toHaveLength(MAX_APP_NAME);
    // A cut that ends on a hyphen does not double it; the backend derives the same name.
    expect(suggestedAppName(`${'a'.repeat(20)}-bcdef`)).toBe(`${'a'.repeat(20)}-oakassistant`);
  });
});

describe('githubAppsUrl', () => {
  it('finds the web host of github.com and of Enterprise Server', () => {
    expect(githubAppsUrl('https://api.github.com')).toBe('https://github.com/settings/apps');
    expect(githubAppsUrl('https://ghe.example/api/v3')).toBe('https://ghe.example/settings/apps');
    expect(githubAppsUrl('not a url')).toBe('https://github.com/settings/apps');
  });
});
