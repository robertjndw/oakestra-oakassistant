import type { PlatformUi } from '../types';

/**
 * The web address of GitHub's settings pages, derived from the API address: GitHub.com's API
 * lives on its own host, Enterprise Server serves it below /api/v3 on the same host.
 */
export function githubWebUrl(apiBaseUrl: string): string {
  try {
    const url = new URL(apiBaseUrl);
    if (url.hostname === 'api.github.com') return 'https://github.com';
    return url.origin;
  } catch {
    return 'https://github.com';
  }
}

/** Settings page of the user's GitHub Apps, the closest page to "Install App" without the App's slug. */
export const githubAppsUrl = (apiBaseUrl: string): string => `${githubWebUrl(apiBaseUrl)}/settings/apps`;

/** GitHub's limit for the name of an App. */
export const MAX_APP_NAME = 34;

/**
 * The App name suggested for an organization, as the backend derives it when none is sent:
 * App names are unique across GitHub, and the organization's own name in front makes one that
 * is most likely free.
 */
export function suggestedAppName(org: string): string {
  const suffix = '-oakassistant';
  const login = org.trim();
  if (!login) return '';
  return `${login.slice(0, MAX_APP_NAME - suffix.length).replace(/-+$/, '')}${suffix}`;
}

const looksLikeKey = (text: string) => /-----BEGIN [A-Z ]*PRIVATE KEY-----/.test(text);

/** What the form and the install link need of GitHub, apart from the setup step components. */
export const githubUi: PlatformUi = {
  validateSecret: (text) =>
    looksLikeKey(text)
      ? undefined
      : 'This does not look like a private key. The file ends in .pem and starts with "-----BEGIN RSA PRIVATE KEY-----".',
  baseUrlSummary: 'Using GitHub Enterprise Server?',
  installFallback: (baseUrl) => ({ href: githubAppsUrl(baseUrl), label: 'Open your GitHub Apps on GitHub' }),
  installHelp: {
    known:
      'Choose the organization or user that holds your repositories, then the repositories the assistant may read. GitHub offers only the organization or user that owns a private App, all of them for a public one; installing it on an organization needs an owner of it.',
    unknown: 'Choose the App, then "Install App" in the left menu. For an App owned by an organization, open the organization\'s settings first.',
  },
};
