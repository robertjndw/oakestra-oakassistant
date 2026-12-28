import { checkAddon } from '@oakestra/dashboard-sdk/testing';
import { it } from 'vitest';

import addon from './index';

it('has a valid definition', () => checkAddon(addon));
