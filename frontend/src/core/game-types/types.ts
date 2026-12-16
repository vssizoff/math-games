import type { Component } from 'vue';

export type ScoringInterface = 'universal' | 'custom';
export type TabPlacement = 'append' | 'replace-default' | 'remove-default';

export interface GeneratedTab {
  id: string;
  title: string;
  placement: TabPlacement;
  target?: string;
  component?: Component;
}

export interface GameTypeEntry {
  id: string;
  name: string;
  version: string;
  description: string;
  scoringInterface: ScoringInterface;
  quickScores: number[];
  allowFailed: boolean;
  defaultTeamCount: number;
  Class: Component;
  Presenter: Component;
  Settings: Component;
  tabs: GeneratedTab[];
}

export type GameTypeRegistry = Record<string, GameTypeEntry>;
