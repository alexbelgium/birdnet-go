import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { DEFAULT_LAYOUT } from './columns';
import { createLayoutStore, LAYOUT_CACHE_KEY } from './layout.svelte';
import { BEST_BATCH_SIZE, createWorkspaceData, type WorkspaceApi } from './workspaceData.svelte';
import type { WorkspaceLayout } from './types';

vi.mock('$lib/stores/excludedSpecies.svelte', () => ({ hydrateExcludedSpecies: vi.fn() }));

const tick = () => new Promise(resolve => setTimeout(resolve, 0));

function deferred<T>() {
  let resolve: (_v: T) => void = () => {};
  let reject: (_e: unknown) => void = () => {};
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function fakeApi(overrides: Partial<WorkspaceApi> = {}): WorkspaceApi {
  return {
    fetchSpecies: vi.fn(async () => [
      {
        scientificName: 'Turdus merula',
        commonName: 'Blackbird',
        speciesCode: 'eurbla',
        total: 3,
        locked: 1,
        firstSeen: '',
        lastSeen: '',
      },
    ]),
    fetchStats: vi.fn(async () => []),
    fetchMemberships: vi.fn(async () => ({
      confirmed: ['Turdus merula'],
      included: [],
      excluded: [],
    })),
    fetchRangeScores: vi.fn(async () => new Map<string, number>()),
    fetchBestRecordings: vi.fn(async (names: string[]) =>
      Object.fromEntries(names.map(n => [n, null]))
    ),
    putMembership: vi.fn(async (kind, scientificName, present) => ({
      kind,
      scientificName,
      present,
    })),
    ...overrides,
  };
}

describe('workspace data tiers', () => {
  it('loads only the groups that visible columns need', async () => {
    const api = fakeApi();
    const data = createWorkspaceData(api);
    data.ensure(new Set(['inventory', 'memberships']));
    await tick();
    expect(api.fetchSpecies).toHaveBeenCalledOnce();
    expect(api.fetchMemberships).toHaveBeenCalledOnce();
    expect(api.fetchStats).not.toHaveBeenCalled();
    expect(api.fetchRangeScores).not.toHaveBeenCalled();
    expect(api.fetchBestRecordings).not.toHaveBeenCalled();

    // Showing a column later fetches its group once.
    data.ensure(new Set(['inventory', 'memberships', 'range']));
    data.ensure(new Set(['inventory', 'memberships', 'range']));
    await tick();
    expect(api.fetchRangeScores).toHaveBeenCalledOnce();
    expect(api.fetchSpecies).toHaveBeenCalledOnce();
  });

  it('aborts a group whose column is hidden while it loads', async () => {
    const pending = deferred<never>();
    let signal: AbortSignal | undefined;
    const api = fakeApi({
      fetchStats: vi.fn((s?: AbortSignal) => {
        signal = s;
        return pending.promise;
      }),
    });
    const data = createWorkspaceData(api);
    data.ensure(new Set(['inventory', 'stats']));
    expect(data.status.stats).toBe('loading');
    data.ensure(new Set(['inventory']));
    expect(signal?.aborted).toBe(true);
    expect(data.status.stats).toBe('idle');
  });

  it('keeps membership toggles unavailable until the lists load', async () => {
    const lists = deferred<{ confirmed: string[]; included: string[]; excluded: string[] }>();
    const api = fakeApi({ fetchMemberships: vi.fn(() => lists.promise) });
    const data = createWorkspaceData(api);
    data.ensure(new Set(['inventory', 'memberships']));
    expect(data.isMember('confirmed', 'Turdus merula')).toBeNull();
    lists.resolve({ confirmed: ['turdus merula'], included: [], excluded: [] });
    await tick();
    expect(data.isMember('confirmed', 'Turdus merula')).toBe(true);
    expect(data.isMember('included', 'Turdus merula')).toBe(false);
  });

  it('reports a load error and recovers on retry', async () => {
    const api = fakeApi({
      fetchStats: vi.fn().mockRejectedValueOnce(new Error('boom')).mockResolvedValue([]),
    });
    const data = createWorkspaceData(api);
    data.ensure(new Set(['stats']));
    await tick();
    expect(data.status.stats).toBe('error');
    data.retry('stats');
    await tick();
    expect(data.status.stats).toBe('ready');
  });

  it('applies the server state after a membership change', async () => {
    const api = fakeApi();
    const data = createWorkspaceData(api);
    data.ensure(new Set(['memberships']));
    await tick();
    await data.setMembership('confirmed', 'Turdus merula', false);
    expect(api.putMembership).toHaveBeenCalledWith('confirmed', 'Turdus merula', false);
    expect(data.isMember('confirmed', 'Turdus merula')).toBe(false);
  });

  it('loads best recordings in serialized batches without dropping any', async () => {
    const calls: string[][] = [];
    const gates: Array<{ resolve: () => void }> = [];
    const api = fakeApi({
      fetchBestRecordings: vi.fn(async (names: string[]) => {
        calls.push(names);
        const gate = deferred<undefined>();
        gates.push({ resolve: () => gate.resolve(undefined) });
        await gate.promise;
        return Object.fromEntries(names.map(n => [n, { id: 1, confidence: 0.9, locked: false }]));
      }),
    });
    const data = createWorkspaceData(api);
    const names = Array.from({ length: BEST_BATCH_SIZE + 5 }, (_, i) => `Species ${i}`);
    data.requestBest(names.slice(0, 10));
    data.requestBest(names); // overlapping request while the first batch runs
    await tick();
    expect(calls).toHaveLength(1);
    gates[0]?.resolve();
    await tick();
    await tick();
    expect(calls).toHaveLength(2);
    gates[1]?.resolve();
    await tick();
    await tick();
    expect(new Set(calls.flat())).toEqual(new Set(names));
    expect(calls.flat()).toHaveLength(names.length);
    expect(data.best.size).toBe(names.length);
  });
});

describe('single-species refresh', () => {
  const row = (name: string, total: number) => ({
    scientificName: name,
    commonName: name,
    speciesCode: '',
    total,
    locked: 0,
    firstSeen: '',
    lastSeen: '',
  });

  it('patches only the changed species and skips unaffected groups', async () => {
    const api = fakeApi({
      fetchSpecies: vi.fn(async (_signal?: AbortSignal, name?: string) =>
        name ? [row(name, 1)] : [row('Turdus merula', 3), row('Strix aluco', 5)]
      ),
      fetchStats: vi.fn(async (_signal?: AbortSignal, name?: string) =>
        name
          ? [{ scientificName: name, correct: 0, falsePositive: 0, maxConfidence: null }]
          : [{ scientificName: 'Strix aluco', correct: 2, falsePositive: 1, maxConfidence: 0.9 }]
      ),
    });
    const data = createWorkspaceData(api);
    data.ensure(new Set(['inventory', 'stats', 'memberships', 'range']));
    data.requestBest(['Turdus merula', 'Strix aluco']);
    await tick();
    vi.mocked(api.fetchBestRecordings).mockClear();

    await data.refreshSpecies('Turdus merula');
    await tick();
    expect(api.fetchSpecies).toHaveBeenLastCalledWith(expect.anything(), 'Turdus merula');
    expect(api.fetchStats).toHaveBeenLastCalledWith(expect.anything(), 'Turdus merula');
    expect(api.fetchMemberships).toHaveBeenCalledOnce();
    expect(api.fetchRangeScores).toHaveBeenCalledOnce();
    expect(api.fetchBestRecordings).toHaveBeenCalledExactlyOnceWith(
      ['Turdus merula'],
      expect.anything()
    );
    expect(data.species.map(s => [s.scientificName, s.total])).toEqual([
      ['Turdus merula', 1],
      ['Strix aluco', 5],
    ]);
    expect(data.stats.get('Strix aluco')?.falsePositive).toBe(1);
    expect(data.status.inventory).toBe('ready');
  });

  it('drops a species whose detections are all gone', async () => {
    const api = fakeApi();
    const data = createWorkspaceData(api);
    data.ensure(new Set(['inventory']));
    await tick();
    vi.mocked(api.fetchSpecies).mockResolvedValueOnce([]);
    await data.refreshSpecies('Turdus merula');
    expect(data.species).toEqual([]);
  });

  it('refetches a best recording whose lookup was in flight', async () => {
    const first = deferred<Record<string, null>>();
    const api = fakeApi({
      fetchBestRecordings: vi
        .fn()
        .mockReturnValueOnce(first.promise)
        .mockResolvedValue({ 'Turdus merula': { id: 7, confidence: 0.8, locked: false } }),
    });
    const data = createWorkspaceData(api);
    data.requestBest(['Turdus merula']);
    await data.refreshSpecies('Turdus merula');
    first.resolve({ 'Turdus merula': null });
    await tick();
    await tick();
    expect(api.fetchBestRecordings).toHaveBeenCalledTimes(2);
    expect(data.best.get('Turdus merula')).toEqual({ id: 7, confidence: 0.8, locked: false });
  });

  it('falls back to a full reload when the scoped request fails', async () => {
    const api = fakeApi();
    const data = createWorkspaceData(api);
    data.ensure(new Set(['stats']));
    await tick();
    vi.mocked(api.fetchStats).mockRejectedValueOnce(new Error('boom'));
    await data.refreshSpecies('Turdus merula');
    await tick();
    expect(api.fetchStats).toHaveBeenCalledTimes(3);
    expect(vi.mocked(api.fetchStats).mock.calls[2]).toEqual([expect.anything()]);
  });
});

describe('layout store', () => {
  const custom: WorkspaceLayout = {
    columns: DEFAULT_LAYOUT.columns.map(c => (c.id === 'range' ? { ...c, visible: true } : c)),
    sort: { column: 'lastSeen', direction: 'asc' },
    condensed: true,
  };

  beforeEach(() => {
    localStorage.clear();
  });

  it('renders from the cache, then adopts the server layout', async () => {
    localStorage.setItem(LAYOUT_CACHE_KEY, JSON.stringify(custom));
    const server: WorkspaceLayout = {
      ...DEFAULT_LAYOUT,
      sort: { column: 'species', direction: 'asc' },
    };
    const store = createLayoutStore({ fetch: vi.fn(async () => server), save: vi.fn() });
    expect(store.layout.sort).toEqual(custom.sort);
    await store.load();
    flushSync();
    expect(store.layout.sort).toEqual(server.sort);
    expect(JSON.parse(localStorage.getItem(LAYOUT_CACHE_KEY) ?? '{}').sort).toEqual(server.sort);
  });

  it('persists a change through the dedicated endpoint', async () => {
    const save = vi.fn(async (l: WorkspaceLayout) => l);
    const store = createLayoutStore({ fetch: vi.fn(), save });
    await store.save(custom);
    expect(save).toHaveBeenCalledWith(expect.objectContaining({ sort: custom.sort }));
    expect(store.layout.sort).toEqual(custom.sort);
    expect(store.layout.condensed).toBe(true);
    expect(store.saveError).toBe(false);
  });

  it('rolls back and reports when saving fails', async () => {
    const store = createLayoutStore({
      fetch: vi.fn(),
      save: vi.fn().mockRejectedValue(new Error('x')),
    });
    await store.save(custom);
    expect(store.layout.sort).toEqual(DEFAULT_LAYOUT.sort);
    expect(store.saveError).toBe(true);
  });

  it('sends overlapping saves in order and applies only the newest', async () => {
    const sent: WorkspaceLayout[] = [];
    const replies: Array<() => void> = [];
    const save = vi.fn((l: WorkspaceLayout) => {
      sent.push(l);
      return new Promise<WorkspaceLayout>(resolve => replies.push(() => resolve(l)));
    });
    const store = createLayoutStore({ fetch: vi.fn(), save });
    const sortBy = (column: string): WorkspaceLayout => ({
      ...DEFAULT_LAYOUT,
      sort: { column, direction: 'asc' },
    });
    const saves = [store.save(sortBy('lastSeen'))];
    await tick();
    saves.push(store.save(sortBy('species')));
    await tick();
    // The second request must not leave before the first is answered, or the server
    // could store them in the wrong order.
    expect(sent.map(l => l.sort.column)).toEqual(['lastSeen']);
    expect(store.layout.sort.column).toBe('species');
    replies[0]?.();
    await tick();
    expect(sent.map(l => l.sort.column)).toEqual(['lastSeen', 'species']);
    expect(store.saving).toBe(true);
    replies[1]?.();
    await Promise.all(saves);
    expect(store.layout.sort.column).toBe('species');
    expect(store.saving).toBe(false);
  });

  it('skips a queued save that a newer one replaced, and saves on after a failure', async () => {
    const first = deferred<WorkspaceLayout>();
    const save = vi.fn(async (l: WorkspaceLayout) => l).mockImplementationOnce(() => first.promise);
    const store = createLayoutStore({ fetch: vi.fn(), save });
    const saveSort = (column: string) =>
      store.save({ ...DEFAULT_LAYOUT, sort: { column, direction: 'asc' } });
    const saves = [saveSort('lastSeen')];
    await tick();
    saves.push(saveSort('total'), saveSort('species'));
    first.reject(new Error('x'));
    await Promise.all(saves);
    expect(save.mock.calls.map(([l]) => l.sort.column)).toEqual(['lastSeen', 'species']);
    expect(store.layout.sort.column).toBe('species');
    expect(store.saveError).toBe(false);
  });

  it('reset restores the default layout', async () => {
    const save = vi.fn(async (l: WorkspaceLayout) => l);
    const store = createLayoutStore({ fetch: vi.fn(), save });
    await store.save(custom);
    await store.reset();
    expect(store.layout).toEqual(DEFAULT_LAYOUT);
  });
});
