import { describe, it, expect, vi, afterEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import type { Detection } from '$lib/types/detection.types';
import { t } from '$lib/i18n';
import ReanalyzeHost from './ReanalyzeHost.svelte';
import { openReanalyze, closeReanalyze } from '$lib/stores/reanalyze.svelte';

const setDetectionVerification = vi.fn();
vi.mock('$lib/utils/reviewDetection', () => ({
  setDetectionVerification: (...args: unknown[]) => setDetectionVerification(...args),
}));
vi.mock('$lib/utils/reanalyzeDetection', () => ({
  reanalyzeDetection: vi.fn(() => new Promise(() => {})),
  correctDetectionSpecies: vi.fn(),
}));

const detection: Detection = {
  id: 7,
  date: '2026-09-08',
  time: '07:14:00',
  beginTime: '07:14:00',
  endTime: '07:14:03',
  speciesCode: 'eupfly1',
  scientificName: 'Ficedula hypoleuca',
  commonName: 'Pied Flycatcher',
  confidence: 0.87,
  verified: 'unverified',
  locked: false,
  clipName: 'clips/2026/09/pied_flycatcher.wav',
};

describe('ReanalyzeHost', () => {
  afterEach(() => closeReanalyze());

  it('renders no dialog until a detection is opened, and removes it on close', () => {
    render(ReanalyzeHost);
    expect(screen.queryByRole('dialog')).toBeNull();

    openReanalyze(detection);
    flushSync();
    expect(screen.getByRole('dialog')).toBeInTheDocument();

    closeReanalyze();
    flushSync();
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it.each([
    ['closing first', true],
    ['directly', false],
  ])('a late verdict reports to its own opener after %s opening another', async (_, closeFirst) => {
    let release: (_v: boolean) => void = () => {};
    setDetectionVerification.mockReturnValue(new Promise(resolve => (release = resolve)));
    const first = vi.fn();
    const second = vi.fn();
    render(ReanalyzeHost);
    openReanalyze(detection, { onChanged: first });
    flushSync();
    await fireEvent.click(
      screen.getByRole('button', { name: t('dashboard.recentDetections.actions.markCorrect') })
    );

    if (closeFirst) {
      closeReanalyze();
      flushSync();
    }
    openReanalyze({ ...detection, id: 8 }, { onChanged: second });
    flushSync();
    release(true);

    await waitFor(() => expect(first).toHaveBeenCalledOnce());
    expect(second).not.toHaveBeenCalled();
    expect(screen.getByRole('dialog')).toBeInTheDocument();
  });
});
