<script lang="ts">
  import { t } from '$lib/i18n';
  import { settingsStore, settingsActions } from '$lib/stores/settings';
  import Checkbox from '$lib/desktop/components/forms/Checkbox.svelte';
  import type { CatalogEntry } from '$lib/types/models';
  import Button from '$lib/desktop/components/ui/Button.svelte';
  import NumberField from '$lib/desktop/components/forms/NumberField.svelte';

  interface Props {
    /** Show the BatSpot threshold (BatSpot is installed). */
    showBatSpot?: boolean;
    /** The model catalog, used to find installed models with a recommended threshold. */
    catalog?: Pick<CatalogEntry, 'id' | 'installed' | 'installedVariantId' | 'registryId'>[];
  }
  let { showBatSpot = false, catalog = [] }: Props = $props();

  const minimumThreshold = 0.1;
  /** Backend default of batspot.threshold. */
  const batSpotDefaultThreshold = 0.5;
  let store = $derived($settingsStore);
  let sharedThreshold = $derived(store.formData.bat?.threshold ?? 0.5);
  let threshold = $derived(store.formData.forkModels?.batDetect2?.threshold ?? 0);

  let batSpotThreshold = $derived(store.formData.batspot?.threshold ?? batSpotDefaultThreshold);

  /**
   * BSG-BAT Belgium shares the BSG-BAT threshold, whose default is too low for it: its model
   * card recommends this value. Offered only while it is the one installed BSG-BAT model.
   */
  const belgiumRecommendedThreshold = 0.87;
  /** The value is for version 2: version 1 has a lower one, which 0.87 would silence. */
  const belgiumRecommendedVariant = 'fp32-v2';
  let installedBsgBat = $derived(catalog.filter(e => e.installed && e.registryId === 'BSG_BAT'));
  let offerBelgiumThreshold = $derived(
    installedBsgBat.length === 1 &&
      installedBsgBat[0].id === 'bsg-bat-belgium' &&
      installedBsgBat[0].installedVariantId === belgiumRecommendedVariant &&
      store.formData.bsgbat?.threshold !== belgiumRecommendedThreshold
  );

  function updateThreshold(threshold: number) {
    const current = store.formData.forkModels;
    settingsActions.updateSection('forkModels', {
      ...current,
      batDetect2: { ...current?.batDetect2, threshold },
    });
  }
</script>

<Checkbox
  checked={threshold > 0}
  label={`BatDetect2: ${t('analysis.thresholds.customSwitch')}`}
  disabled={store.isLoading || store.isSaving}
  helpText={t('analysis.detection.batThresholdOverride.helpText')}
  onchange={enabled => updateThreshold(enabled ? Math.max(minimumThreshold, sharedThreshold) : 0)}
/>
<NumberField
  label={`BatDetect2: ${t('settings.main.fields.threshold.label')}`}
  value={threshold > 0 ? threshold : sharedThreshold}
  onUpdate={updateThreshold}
  min={minimumThreshold}
  max={0.99}
  step={0.01}
  disabled={store.isLoading || store.isSaving || threshold === 0}
  helpText={t('analysis.detection.batThresholdOverride.helpText')}
/>
{#if showBatSpot}
  <NumberField
    label={`BatSpot: ${t('settings.main.fields.threshold.label')}`}
    value={batSpotThreshold}
    onUpdate={value => settingsActions.updateSection('batspot', { threshold: value })}
    min={0.01}
    max={0.99}
    step={0.01}
    disabled={store.isLoading || store.isSaving}
  />
{/if}
{#if offerBelgiumThreshold}
  <div class="flex items-center gap-3 md:col-span-2">
    <span class="text-sm">
      BSG-BAT Belgium: {t('settings.main.fields.threshold.label')}
      {belgiumRecommendedThreshold} ({t('analysis.gallery.variants.recommended')})
    </span>
    <Button
      size="sm"
      variant="default"
      disabled={store.isLoading || store.isSaving}
      onclick={() =>
        settingsActions.updateSection('bsgbat', { threshold: belgiumRecommendedThreshold })}
    >
      {t('common.buttons.apply')}
    </Button>
  </div>
{/if}
