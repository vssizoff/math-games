import type { Component } from 'vue';
import { gameTypes } from '@/generated/game-types';
import type { GameTypeEntry, GeneratedTab } from './types';

export function getLocalGameType(typeId: string): GameTypeEntry | undefined {
  return gameTypes[typeId];
}

export function installedGameTypes(): GameTypeEntry[] {
  return Object.values(gameTypes);
}

export interface ResolvedTab {
  id: string;
  title: string;
  component: Component | null;
  default: boolean;
}

const DEFAULT_TABS: ResolvedTab[] = [
  { id: 'game', title: 'Игра', component: null, default: true },
  { id: 'scoring', title: 'Оценивание', component: null, default: true },
  { id: 'history', title: 'История', component: null, default: true },
  { id: 'presenters', title: 'Ведущие', component: null, default: true },
  { id: 'settings', title: 'Настройки', component: null, default: true },
  { id: 'state', title: 'Состояние', component: null, default: true },
];

/**
 * Applies manifest tabs to the default presenter tabs:
 * remove-default removes, replace-default substitutes, append adds at the end.
 */
export function resolveTabs(typeEntry: GameTypeEntry): ResolvedTab[] {
  const tabs: GeneratedTab[] = typeEntry.tabs || [];
  const removed = new Set(tabs.filter((t) => t.placement === 'remove-default').map((t) => t.target || t.id));
  const replaced = new Map(tabs.filter((t) => t.placement === 'replace-default').map((t) => [t.target || t.id, t]));
  const out: ResolvedTab[] = [];
  for (const def of DEFAULT_TABS) {
    if (removed.has(def.id)) continue;
    const rep = replaced.get(def.id);
    if (rep) {
      out.push({ id: def.id, title: rep.title, component: rep.component || null, default: true });
    } else {
      out.push({ ...def });
    }
  }
  for (const t of tabs) {
    if (t.placement === 'append') {
      out.push({ id: t.id, title: t.title, component: t.component || null, default: false });
    }
  }
  return out;
}
