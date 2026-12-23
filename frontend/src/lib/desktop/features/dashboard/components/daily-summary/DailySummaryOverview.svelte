<script lang="ts">
  import type { Component } from 'svelte';
  import StatsSummaryBar from '$lib/desktop/components/ui/StatsSummaryBar.svelte';
  import type { DailySpeciesSummary } from '$lib/types/detection.types';
  import { Activity, Clock, Feather, Star } from '@lucide/svelte';
  import { computeOverviewStats } from '../../utils/dailySummaryStats';

  interface StatItem {
    icon: Component;
    iconClass?: string;
    count: number | string;
    label: string;
  }

  interface Props {
    data: DailySpeciesSummary[];
    /** Current hour on the server when today is shown, null for a past day. */
    currentHour: number | null;
  }

  let { data, currentHour }: Props = $props();

  const stats = $derived(computeOverviewStats(data, currentHour));

  // Base three stats, plus "new species" when any are new today. Built
  // dynamically so an absent new-species stat leaves no divider.
  const barStats = $derived.by(() => {
    const items: StatItem[] = [
      { icon: Activity, count: stats.total, label: 'detections' },
      { icon: Clock, count: stats.lastHour, label: 'last hour' },
      { icon: Feather, count: stats.speciesCount, label: 'species' },
    ];
    if (stats.newSpecies > 0) {
      items.push({
        icon: Star,
        iconClass: 'text-[var(--color-warning)]',
        count: stats.newSpecies,
        label: 'new',
      });
    }
    return items;
  });
</script>

<div class="mb-4 px-1 text-[var(--color-base-content)]/70">
  <StatsSummaryBar stats={barStats} class="flex-wrap gap-y-1" />
</div>
