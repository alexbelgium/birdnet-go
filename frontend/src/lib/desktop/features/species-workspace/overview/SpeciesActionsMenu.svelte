<!-- Per-species actions: toggle confirmed / include / exclude, delete. -->
<script lang="ts">
  /* global ResizeObserver */
  import { EllipsisVertical, Trash2 } from '@lucide/svelte';
  import { t } from '$lib/i18n';
  import { portal } from '$lib/utils/portal';
  import { computeAnchorPosition, applyAnchorPosition } from '$lib/utils/anchorPosition';
  import { toastActions } from '$lib/stores/toast';
  import type { MembershipKind } from '../types';
  import type { WorkspaceData } from '../workspaceData.svelte';
  import type { SpeciesRow } from './rows';

  interface Props {
    row: SpeciesRow;
    data: WorkspaceData;
    onDelete: (_row: SpeciesRow) => void;
  }

  let { row, data, onDelete }: Props = $props();

  let open = $state(false);
  let trigger: HTMLButtonElement | undefined = $state();
  let menu: HTMLUListElement | undefined = $state();
  const menuId = `species-actions-${Math.random().toString(36).slice(2, 10)}`;

  /** Gap in px between the trigger and the menu. */
  const MENU_OFFSET = 4;
  const KINDS: MembershipKind[] = ['confirmed', 'included', 'excluded'];
  const loaded = $derived(data.status.memberships === 'ready');

  async function toggle(kind: MembershipKind) {
    const member = data.isMember(kind, row.scientificName);
    if (member === null) return;
    open = false;
    trigger?.focus();
    try {
      await data.setMembership(kind, row.scientificName, !member);
    } catch {
      toastActions.error(
        t('speciesWorkspace.actions.updateFailed', {
          list: t(`speciesWorkspace.membership.${kind}`),
          species: row.displayName,
        })
      );
    }
  }

  // The table scrolls sideways, which would clip a menu inside it, so the menu lives in
  // the body and is anchored to its trigger, like the shared ActionMenu.
  function place() {
    if (!trigger || !menu) return;
    applyAnchorPosition(
      menu,
      computeAnchorPosition({
        triggerRect: trigger.getBoundingClientRect(),
        floatingHeight: menu.offsetHeight,
        floatingWidth: menu.offsetWidth,
        offset: MENU_OFFSET,
        align: 'end',
      })
    );
  }

  // In the body the menu no longer follows its trigger in the tab order, so focus moves
  // into it on open, the arrow keys walk it, and Tab leaves from the trigger.
  function onMenuKeydown(event: KeyboardEvent) {
    if (event.key === 'Tab') {
      trigger?.focus();
      open = false;
      return;
    }
    const items = [...(menu?.querySelectorAll<HTMLButtonElement>('button') ?? [])];
    const current = items.findIndex(item => item === document.activeElement);
    const targets = new Map([
      ['ArrowDown', (current + 1) % items.length],
      ['ArrowUp', (Math.max(current, 0) - 1 + items.length) % items.length],
      ['Home', 0],
      ['End', items.length - 1],
    ]);
    const target = targets.get(event.key);
    if (target === undefined) return;
    event.preventDefault();
    items.at(target)?.focus();
  }

  $effect(() => {
    if (!open || !menu) return;
    // The menu is not placed yet, so focusing it must not scroll the page.
    menu.querySelector('button')?.focus({ preventScroll: true });
    const onClick = (event: MouseEvent) => {
      const target = event.target;
      if (target instanceof Node && !trigger?.contains(target) && !menu?.contains(target)) {
        open = false;
      }
    };
    const onKeydown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      open = false;
      trigger?.focus();
    };
    // Also places it the first time, and again when a loading row comes or goes.
    const observer = new ResizeObserver(place);
    observer.observe(menu);
    document.addEventListener('click', onClick);
    document.addEventListener('keydown', onKeydown);
    window.addEventListener('resize', place);
    window.addEventListener('scroll', place, true);
    return () => {
      observer.disconnect();
      document.removeEventListener('click', onClick);
      document.removeEventListener('keydown', onKeydown);
      window.removeEventListener('resize', place);
      window.removeEventListener('scroll', place, true);
    };
  });
</script>

<div class="inline-block">
  <button
    bind:this={trigger}
    type="button"
    class="btn btn-ghost btn-xs btn-square"
    aria-haspopup="menu"
    aria-expanded={open}
    aria-controls={menuId}
    aria-label={t('speciesWorkspace.actions.menu', { species: row.displayName })}
    onclick={() => (open = !open)}
  >
    <EllipsisVertical class="size-4" />
  </button>
  {#if open}
    <ul
      bind:this={menu}
      use:portal
      id={menuId}
      role="menu"
      tabindex="-1"
      onkeydown={onMenuKeydown}
      class="fixed z-[1100] w-56 rounded-lg border border-[var(--color-base-300)] bg-[var(--color-base-100)] p-1 shadow-lg"
    >
      {#each KINDS as kind (kind)}
        {@const member = data.isMember(kind, row.scientificName)}
        {@const pending = data.togglePending.has(`${kind}:${row.scientificName}`)}
        <li role="none">
          <button
            type="button"
            role="menuitemcheckbox"
            aria-checked={member === true}
            aria-disabled={!loaded || pending}
            title={!loaded ? t('speciesWorkspace.states.membershipLoading') : undefined}
            class="flex w-full items-center justify-between rounded-md px-3 py-2 text-left text-sm hover:bg-[var(--color-base-200)] aria-disabled:opacity-50"
            onclick={() => loaded && !pending && toggle(kind)}
          >
            <span>
              {t(`speciesWorkspace.actions.toggle.${kind}`, { species: row.displayName })}
            </span>
            {#if member}<span class="badge badge-primary badge-xs">
                {t('speciesWorkspace.membership.yes')}
              </span>{/if}
          </button>
        </li>
      {/each}
      {#if !loaded}
        <li role="none" class="px-3 py-1 text-xs opacity-60">
          {data.status.memberships === 'error'
            ? t('speciesWorkspace.states.loadFailed', {
                what: t('speciesWorkspace.groups.memberships'),
              })
            : t('speciesWorkspace.states.membershipLoading')}
        </li>
      {/if}
      <li role="none" class="my-1 border-t border-[var(--color-base-300)]"></li>
      <li role="none">
        <button
          type="button"
          role="menuitem"
          class="flex w-full items-center gap-2 rounded-md px-3 py-2 text-left text-sm text-[var(--text-error)] hover:bg-[var(--color-base-200)]"
          onclick={() => {
            open = false;
            trigger?.focus();
            onDelete(row);
          }}
        >
          <Trash2 class="size-4" />
          {t('speciesWorkspace.actions.delete', { species: row.displayName })}
        </button>
      </li>
    </ul>
  {/if}
</div>
