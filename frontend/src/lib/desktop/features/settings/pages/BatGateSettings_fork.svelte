<!-- Settings of the pre-inference gate of the bat models (bat.gate). -->
<script lang="ts" module>
  import type { BatSettings } from '$lib/stores/settings';

  /** The gate settings with the backend defaults filled in. */
  export function batGateValues(gate: BatSettings['gate']) {
    return {
      models: gate?.models ?? [],
      dryRun: gate?.dryRun ?? false,
      mainsHz: gate?.mainsHz ?? 50,
      // The backend reads any other value as normal.
      sensitivity:
        gate?.sensitivity === 'high' || gate?.sensitivity === 'low' ? gate.sensitivity : 'normal',
    };
  }
</script>

<script lang="ts">
  import { t } from '$lib/i18n';
  import { getAvailableModels } from '$lib/stores/models.svelte';
  import { settingsStore, settingsActions } from '$lib/stores/settings';
  import SelectDropdown from '$lib/desktop/components/forms/SelectDropdown.svelte';
  import type { SelectOption } from '$lib/desktop/components/forms/SelectDropdown.types';
  import ToggleField from '$lib/desktop/components/forms/ToggleField.svelte';

  let store = $derived($settingsStore);
  let gate = $derived(batGateValues(store.formData.bat?.gate));
  let disabled = $derived(store.isLoading || store.isSaving);
  let models = $derived(getAvailableModels().filter(m => m.category === 'bat' && m.registryId));

  const sensitivityOptions: SelectOption[] = $derived([
    { value: 'high', label: t('analysis.detection.batGateSensitivity.options.high') },
    { value: 'normal', label: t('analysis.detection.batGateSensitivity.options.normal') },
    { value: 'low', label: t('analysis.detection.batGateSensitivity.options.low') },
  ]);

  function update(patch: Partial<NonNullable<BatSettings['gate']>>) {
    settingsActions.updateSection('bat', { gate: { ...gate, ...patch } });
  }
</script>

<div class="py-4">
  <p class="font-medium">{t('analysis.detection.batGate.label')}</p>
  <p class="text-sm">{t('analysis.detection.batGate.helpText')}</p>
  {#each models as model (model.id)}
    {@const id = model.registryId ?? ''}
    <ToggleField
      className="py-4 pl-6"
      value={gate.models.includes(id)}
      label={model.name}
      description=""
      {disabled}
      onUpdate={(selected: boolean) =>
        update({
          models: selected ? [...new Set([...gate.models, id])] : gate.models.filter(m => m !== id),
        })}
    />
  {/each}
  <div class="py-4 pl-6">
    <SelectDropdown
      options={sensitivityOptions}
      value={gate.sensitivity}
      label={t('analysis.detection.batGateSensitivity.label')}
      helpText={t('analysis.detection.batGateSensitivity.helpText')}
      {disabled}
      variant="select"
      size="md"
      groupBy={false}
      onChange={value => update({ sensitivity: Array.isArray(value) ? value[0] : value })}
    />
  </div>
  <ToggleField
    className="py-4 pl-6"
    value={gate.dryRun}
    label={t('analysis.detection.batGateDryRun.label')}
    description={t('analysis.detection.batGateDryRun.helpText')}
    {disabled}
    onUpdate={(dryRun: boolean) => update({ dryRun })}
  />
</div>
