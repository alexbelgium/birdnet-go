import { afterEach, describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/svelte';
import { renderTyped } from '../../../../../test/render-helpers';
import LiveStreamPage from './LiveStreamPage.svelte';

vi.mock('$lib/utils/ReconnectingEventSource', () => ({
  ReconnectingEventSource: class {
    onmessage: unknown = null;
    onerror: unknown = null;
    close() {}
  },
}));

vi.mock('$lib/stores/appState.svelte', () => ({
  hasLiveAudioAccess: () => true,
  appState: { csrfToken: 'token', audioExportEnabled: false },
  getCsrfToken: () => 'token',
}));

describe('LiveStreamPage accessibility', () => {
  it('names the audio source dropdown independently of its placeholder or selection', () => {
    render(LiveStreamPage);

    const trigger = screen.getByRole('combobox', { name: 'spectrogram.page.sourceLabel' });
    expect(trigger).toHaveAttribute('aria-haspopup', 'listbox');
  });
});

describe('LiveStreamPage static spectrogram', () => {
  afterEach(() => localStorage.clear());

  it('does not claim to record when there is no audio source', () => {
    localStorage.setItem('liveAudioStaticSpectrogram', 'true');
    renderTyped(LiveStreamPage);

    expect(screen.queryByText('spectrogram.static.recording')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: /common.loading/ })).toBeVisible();
  });
});
