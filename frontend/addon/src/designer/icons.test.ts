import { describe, expect, it } from 'vitest';

import realCatalog from '../../test/catalog.json';
import { catalogFixture } from '../../test/designer';
import { catalogTriggers } from './catalog';
import { hasIcon } from './icons';

describe('icons', () => {
  it('has an icon for every name the server catalog uses, so none falls back to the box', () => {
    const names = [...realCatalog.events.map((e) => e.icon), ...realCatalog.steps.map((s) => s.icon), ...catalogTriggers(catalogFixture()).flatMap((t) => (t.icon ? [t.icon] : []))];
    expect(names.length).toBeGreaterThan(20);
    expect(names.filter((n) => !hasIcon(n))).toEqual([]);
  });
});
