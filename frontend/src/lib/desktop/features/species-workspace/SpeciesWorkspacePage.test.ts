import { cleanup, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '$lib/utils/api';
import { renderTyped } from '../../../../test/render-helpers';
import SpeciesWorkspacePage from './SpeciesWorkspacePage.svelte';

const refuse = vi.hoisted(() => vi.fn());
vi.mock('./api', () => ({
  fetchSpecies: refuse,
  fetchStats: refuse,
  fetchMemberships: refuse,
  fetchRangeScores: refuse,
  fetchBestRecordings: refuse,
  fetchRecordings: refuse,
  fetchLayout: refuse,
  saveLayout: refuse,
  putMembership: refuse,
  fetchDetection: refuse,
}));

beforeEach(() => {
  refuse.mockRejectedValue(new ApiError('v2 required', 409, new Response(null, { status: 409 })));
});

afterEach(() => {
  cleanup();
  window.history.replaceState({}, '', '/');
});

describe('SpeciesWorkspacePage', () => {
  it.each(['', '?species=Turdus%20merula'])(
    'explains that the enhanced database is needed (query "%s")',
    async query => {
      window.history.replaceState({}, '', `/ui/analytics/species-workspace${query}`);
      renderTyped(SpeciesWorkspacePage);

      expect(await screen.findByText('speciesWorkspace.states.v2Required')).toBeInTheDocument();
      expect(screen.getByRole('link', { name: 'dashboard.legacyDatabase.action' })).toHaveAttribute(
        'href',
        expect.stringContaining('/ui/system/database')
      );
      expect(
        screen.queryByRole('button', { name: 'speciesWorkspace.states.retry' })
      ).not.toBeInTheDocument();
    }
  );
});
