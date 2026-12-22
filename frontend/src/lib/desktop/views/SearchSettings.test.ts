import { cleanup, fireEvent, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { renderTyped } from '../../../test/render-helpers';
import { settingsActions, settingsStore, settingsValidationErrors } from '$lib/stores/settings';
import SearchSettings from './SearchSettings.svelte';

function load(realtime: { ebird?: unknown; audio?: unknown }) {
  settingsStore.update(state => {
    const original = JSON.parse(JSON.stringify(state.originalData));
    const formData = JSON.parse(JSON.stringify(state.originalData));
    formData.realtime = { ...formData.realtime, ...realtime };
    return {
      ...state,
      dataLoaded: true,
      isLoading: false,
      error: null,
      originalData: original,
      formData,
    };
  });
}

const apply = () => screen.getByRole('button', { name: 'Apply settings' });

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  settingsValidationErrors.set([]);
});

describe('SearchSettings', () => {
  it('blocks applying eBird without an API key and says why', async () => {
    const save = vi.spyOn(settingsActions, 'saveSettings').mockResolvedValue(undefined);
    load({ ebird: { enabled: true, apiKey: ' ', cacheTTL: 24, locale: 'en' } });
    renderTyped(SearchSettings);

    expect(apply()).toHaveAttribute('aria-disabled', 'true');
    expect(apply()).toHaveAccessibleDescription(/eBird is enabled but has no API key/);
    await fireEvent.click(apply());
    expect(save).not.toHaveBeenCalled();
  });

  it('applies a valid change', async () => {
    const save = vi.spyOn(settingsActions, 'saveSettings').mockResolvedValue(undefined);
    load({ ebird: { enabled: true, apiKey: 'key', cacheTTL: 24, locale: 'en' } });
    renderTyped(SearchSettings);

    expect(apply()).not.toHaveAttribute('aria-disabled');
    await fireEvent.click(apply());
    expect(save).toHaveBeenCalledOnce();
  });

  it('shows a failed load and retries it', async () => {
    settingsStore.update(state => ({ ...state, dataLoaded: false, isLoading: false, error: null }));
    const loadSettings = vi.spyOn(settingsActions, 'loadSettings').mockImplementation(async () => {
      settingsStore.update(state => ({ ...state, error: 'server unreachable' }));
      throw new Error('server unreachable');
    });
    renderTyped(SearchSettings);

    expect(await screen.findByRole('alert')).toHaveTextContent('server unreachable');
    expect(screen.queryByText(/Preparing settings/)).not.toBeInTheDocument();
    await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(loadSettings).toHaveBeenCalledTimes(2);
  });

  it('does not offer the detected FFmpeg version for editing', async () => {
    load({ audio: { ffmpegVersion: '7.1', ffmpegMajor: 7, ffmpegMinor: 1 } });
    renderTyped(SearchSettings);

    await fireEvent.input(screen.getByRole('searchbox'), { target: { value: 'ffmpeg' } });
    expect(screen.getByText(/No settings match/)).toBeInTheDocument();
  });
});
