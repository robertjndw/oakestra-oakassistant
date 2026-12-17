import { createFakeBackend, renderInHost } from '@oakestra/dashboard-sdk/testing';
import { screen } from '@testing-library/react';
import { Route, Routes, useLocation } from 'react-router';
import { ADDON_ID } from 'virtual:oakestra-addon';
import { describe, expect, it } from 'vitest';

import { ConnectionsRedirect, JobsRedirect, RepositoriesRedirect, RepositoryRedirect } from './redirects';

const base = `/addons/${ADDON_ID}`;

function Where() {
  const { pathname, search, hash } = useLocation();
  return <output aria-label="Where">{`${pathname}${search}${hash}`}</output>;
}

/** Mounts the redirects the way the addon's routes do, and the page they should end on. */
function open(address: string) {
  renderInHost(
    <Routes>
      <Route path={`${base}/connections`} element={<ConnectionsRedirect />} />
      <Route path={`${base}/repositories`} element={<RepositoriesRedirect />} />
      <Route path={`${base}/repositories/:repositoryId`} element={<RepositoryRedirect />} />
      <Route path={`${base}/jobs`} element={<JobsRedirect />} />
      <Route path={`${base}/jobs/:jobId`} element={<JobsRedirect />} />
      <Route path="*" element={<Where />} />
    </Routes>,
    { addon: { addonId: ADDON_ID }, backend: createFakeBackend({}), route: address },
  );
}

describe('old addresses', () => {
  it.each([
    [`${base}/connections`, `${base}/integrations`],
    [`${base}/repositories`, `${base}/integrations`],
    [`${base}/repositories/r1`, `${base}/integrations/repositories/r1`],
    [`${base}/jobs`, `${base}/runs`],
    [`${base}/jobs/j1`, `${base}/runs`],
  ])('sends %s to %s', async (from, to) => {
    open(from);
    expect((await screen.findByLabelText('Where')).textContent).toBe(to);
  });

  it('keeps the search string and the hash', async () => {
    open(`${base}/repositories/r1?tab=activity#notes`);
    expect((await screen.findByLabelText('Where')).textContent).toBe(`${base}/integrations/repositories/r1?tab=activity#notes`);
  });

  it('keeps the filter of an old list of jobs on the runs', async () => {
    open(`${base}/jobs?repository=r1`);
    expect((await screen.findByLabelText('Where')).textContent).toBe(`${base}/runs?repository=r1`);
  });
});
