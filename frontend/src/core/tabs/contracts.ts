import { inject, type InjectionKey, type Ref } from 'vue';
import type {
  AttemptDTO,
  CurrentUserInfo,
  EventDTO,
  GameDTO,
  GroupDTO,
  LockInfo,
  PresentersResult,
  TaskDTO,
  TeamDTO,
  TabPresence,
} from '@/core/api';
import type { ConnectionStatus, GameSocket, LockResult } from '@/core/websocket/client';

export interface CreateAttemptPayload {
  team_id: string;
  task_id: string;
  score: number;
  outcome: 'scored' | 'failed';
  payload?: any;
  action_id?: string;
}

export interface ToastNotice {
  id: number;
  kind: 'info' | 'success' | 'error';
  message: string;
}

export interface PresenterContext {
  gameId: string;
  tabId: string;
  socket: GameSocket | null;
  game: Ref<GameDTO | null>;
  view: Ref<any>;
  revision: Ref<number>;
  runtimeError: Ref<string | null>;
  currentUser: Ref<CurrentUserInfo | null>;
  teams: Ref<TeamDTO[]>;
  groups: Ref<GroupDTO[]>;
  tasks: Ref<TaskDTO[]>;
  presenters: Ref<PresentersResult | null>;
  events: Ref<EventDTO[]>;
  locks: Ref<LockInfo[]>;
  presenceTabs: Ref<TabPresence[]>;
  connection: Ref<ConnectionStatus>;
  refreshView: () => Promise<void>;
  refreshData: () => Promise<void>;
  refreshPresenters: () => Promise<void>;
  runAction: (type: string, payload?: Record<string, any>) => Promise<any>;
  createAttempt: (payload: CreateAttemptPayload) => Promise<AttemptDTO>;
  cancelAttempt: (attemptId: string, reason?: string) => Promise<AttemptDTO>;
  acquireLock: (taskId: string, teamId: string) => Promise<LockResult>;
  releaseLock: (taskId: string, teamId: string) => void;
  notify: (kind: ToastNotice['kind'], message: string) => void;
}

export const PRESENTER_CONTEXT_KEY: InjectionKey<PresenterContext> = Symbol('presenter-context');

export function usePresenterContext(): PresenterContext {
  const ctx = inject(PRESENTER_CONTEXT_KEY);
  if (!ctx) {
    throw new Error('PresenterContext is not provided');
  }
  return ctx;
}
