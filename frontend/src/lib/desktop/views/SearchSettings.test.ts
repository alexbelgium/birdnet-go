import { cleanup, fireEvent, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { renderTyped } from '../../../test/render-helpers';
import { get } from 'svelte/store';
import {
  hasUnsavedChanges,
  settingsActions,
  settingsStore,
  settingsValidationErrors,
} from '$lib/stores/settings';
import { navigation } from '$lib/stores/navigation.svelte';
import { unsavedChanges } from '$lib/stores/unsavedChanges.svelte';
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
  unsavedChanges.resetForTesting();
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

  it('switches a boolean setting', async () => {
    load({ ebird: { enabled: false, apiKey: '', cacheTTL: 24, locale: 'en' } });
    renderTyped(SearchSettings);

    await fireEvent.input(screen.getByRole('searchbox'), { target: { value: 'ebird enabled' } });
    await fireEvent.click(screen.getByRole('switch', { name: 'Enabled' }));
    expect(get(settingsStore).formData.realtime?.ebird?.enabled).toBe(true);
  });

  it('names a text setting for assistive technology', async () => {
    load({ ebird: { enabled: false, apiKey: '', cacheTTL: 24, locale: 'en' } });
    renderTyped(SearchSettings);

    await fireEvent.input(screen.getByRole('searchbox'), { target: { value: 'ebird locale' } });
    expect(screen.getByRole('textbox', { name: 'Locale' })).toHaveValue('en');
  });

  it('asks before opening a settings page with changes that were not applied', async () => {
    load({ ebird: { enabled: true, apiKey: 'key', cacheTTL: 24, locale: 'en' } });
    renderTyped(SearchSettings);
    const start = navigation.currentPath;

    await fireEvent.input(screen.getByRole('searchbox'), { target: { value: 'ebird locale' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Open page' }));
    expect(unsavedChanges.prompting).toBe(true);

    unsavedChanges.stay();
    expect(navigation.currentPath).toBe(start);
    expect(get(hasUnsavedChanges)).toBe(true);

    cleanup();
    expect(get(hasUnsavedChanges)).toBe(false);
  });

  it('discards edits left behind by a save that ends after the page closed', async () => {
    let finishSave: (() => void) | undefined;
    vi.spyOn(settingsActions, 'whenIdle').mockReturnValue(
      new Promise<void>(resolve => (finishSave = resolve))
    );
    load({ ebird: { enabled: true, apiKey: 'key', cacheTTL: 24, locale: 'en' } });
    renderTyped(SearchSettings);
    settingsStore.update(state => ({ ...state, isSaving: true }));

    cleanup();
    expect(get(hasUnsavedChanges)).toBe(true);

    settingsStore.update(state => ({ ...state, isSaving: false }));
    finishSave?.();
    await waitFor(() => expect(get(hasUnsavedChanges)).toBe(false));
  });

  it('does not offer the detected FFmpeg version for editing', async () => {
    load({ audio: { ffmpegVersion: '7.1', ffmpegMajor: 7, ffmpegMinor: 1 } });
    renderTyped(SearchSettings);

    await fireEvent.input(screen.getByRole('searchbox'), { target: { value: 'ffmpeg' } });
    expect(screen.getByText(/No settings match/)).toBeInTheDocument();
  });
});
