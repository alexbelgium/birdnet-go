import { afterEach, describe, it, expect } from 'vitest';
import { screen, cleanup, fireEvent } from '@testing-library/svelte';
import { get } from 'svelte/store';
import { renderTyped } from '../../../../../test/render-helpers';
import { settingsActions, settingsStore } from '$lib/stores/settings';
import BatModelThresholds from './BatModelThresholds_fork.svelte';

afterEach(() => {
  cleanup();
  settingsActions.resetAllSettings();
});

describe('fork bat thresholds', () => {
  it('inherits the shared threshold, enables an override and preserves model paths', async () => {
    settingsActions.updateSection('bat', { threshold: 0.7 });
    settingsActions.updateSection('forkModels', {
      batDetect2: { threshold: 0, modelPath: '/model.onnx' },
    });
    renderTyped(BatModelThresholds);
    const checkbox = screen.getByRole('checkbox', { name: /BatDetect2/ });
    const input = screen.getByRole('spinbutton', { name: /BatDetect2/ });
    expect(input).toBeDisabled();
    expect(input).toHaveValue(0.7);
    await fireEvent.click(checkbox);
    expect(input).toBeEnabled();
    expect(get(settingsStore).formData.forkModels?.batDetect2).toEqual({
      threshold: 0.7,
      modelPath: '/model.onnx',
    });
    await fireEvent.input(input, { target: { value: '0.4' } });
    await fireEvent.change(input);
    expect(get(settingsStore).formData.forkModels?.batDetect2?.threshold).toBe(0.4);
    await fireEvent.click(checkbox);
    expect(get(settingsStore).formData.forkModels?.batDetect2?.threshold).toBe(0);
  });
  it('can enable an override when the shared threshold is zero', async () => {
    settingsActions.updateSection('bat', { threshold: 0 });
    settingsActions.updateSection('forkModels', { batDetect2: { threshold: 0 } });
    renderTyped(BatModelThresholds);
    await fireEvent.click(screen.getByRole('checkbox', { name: /BatDetect2/ }));
    expect(get(settingsStore).formData.forkModels?.batDetect2?.threshold).toBeGreaterThan(0);
  });
  it('edits the BatSpot threshold without dropping its model paths', async () => {
    settingsActions.updateSection('batspot', { threshold: 0.5, modelPath: '/batspot.onnx' });
    renderTyped(BatModelThresholds, { props: { showBatSpot: true } });
    const input = screen.getByRole('spinbutton', { name: /BatSpot/ });
    expect(input).toHaveValue(0.5);
    await fireEvent.input(input, { target: { value: '0.65' } });
    await fireEvent.change(input);
    expect(get(settingsStore).formData.batspot).toEqual({
      threshold: 0.65,
      modelPath: '/batspot.onnx',
    });
  });
  it('hides the BatSpot threshold when BatSpot is not installed', () => {
    renderTyped(BatModelThresholds);
    expect(screen.queryByRole('spinbutton', { name: /BatSpot/ })).toBeNull();
  });
});
