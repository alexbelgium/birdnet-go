import { cleanup, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { renderTyped } from '../../../../../../test/render-helpers';
import type { DailySpeciesSummary } from '$lib/types/detection.types';
import SpeciesDetailCard from './SpeciesDetailCard.svelte';

function renderCard(countIncreased?: boolean) {
  const item: DailySpeciesSummary = {
    scientific_name: 'Turdus merula',
    common_name: 'Eurasian Blackbird',
    species_code: 'eurbla',
    count: 3,
    hourly_counts: Array.from({ length: 24 }, (_, hour) => (hour === 6 ? 3 : 0)),
    high_confidence: true,
    first_heard: '06:01:00',
    latest_heard: '06:20:00',
    thumbnail_url: '',
    countIncreased,
  };
  return renderTyped(SpeciesDetailCard, {
    props: {
      item,
      sunriseHour: 5,
      sunsetHour: 21,
      displayName: item.common_name,
      speciesUrl: '/ui/detections',
      maxHour: 23,
      onCollapse: vi.fn(),
      selectedDate: '2026-06-20',
    },
  });
}

// jsdom has no scrollIntoView, which the card calls when it opens.
Element.prototype.scrollIntoView = vi.fn();

afterEach(cleanup);

describe('SpeciesDetailCard', () => {
  it('marks a count that just went up', () => {
    const { container } = renderCard(true);
    expect(container.querySelector('.card-trend')).toBeInTheDocument();
  });

  it('shows no trend once the new-detection highlight is cleared', () => {
    // DashboardPage sets countIncreased back to false after each new detection.
    const { container } = renderCard(false);
    expect(screen.getByText('Eurasian Blackbird')).toBeInTheDocument();
    expect(container.querySelector('.card-trend')).not.toBeInTheDocument();
  });
});
