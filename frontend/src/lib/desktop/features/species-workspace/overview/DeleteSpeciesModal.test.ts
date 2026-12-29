import { cleanup, fireEvent, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { renderTyped } from '../../../../../test/render-helpers';
import * as api from '../api';
import DeleteSpeciesModal from './DeleteSpeciesModal.svelte';

vi.mock('../api', () => ({
  fetchSpecies: vi.fn(),
  fetchStats: vi.fn(async () => []),
  deleteSpeciesChunk: vi.fn(),
}));

afterEach(cleanup);

describe('DeleteSpeciesModal', () => {
  it('retries a failed load without deleting, and still asks to confirm', async () => {
    vi.mocked(api.fetchSpecies)
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce([
        {
          scientificName: 'Turdus merula',
          commonName: 'Common Blackbird',
          speciesCode: 'eurbla',
          total: 50,
          locked: 2,
          firstSeen: '2025-01-01T06:00:00Z',
          lastSeen: '2025-05-01T06:00:00Z',
        },
      ]);
    renderTyped(DeleteSpeciesModal, {
      props: {
        target: { scientificName: 'Turdus merula', displayName: 'Blackbird' },
        onClose: vi.fn(),
        onChanged: vi.fn(),
      },
    });

    expect(await screen.findByRole('alert')).toBeInTheDocument();
    await fireEvent.click(screen.getByRole('button', { name: 'speciesWorkspace.states.retry' }));

    expect(
      await screen.findByRole('button', { name: 'speciesWorkspace.delete.confirm' })
    ).toBeInTheDocument();
    expect(api.fetchSpecies).toHaveBeenCalledTimes(2);
    expect(api.deleteSpeciesChunk).not.toHaveBeenCalled();
  });
});
