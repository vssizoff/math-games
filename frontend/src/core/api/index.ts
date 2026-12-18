import { apiRequest, type RequestOptions } from './client';
import type {
  AccessResult,
  AdminGameType,
  AttemptDTO,
  AttemptResult,
  ClassView,
  CreateGameResult,
  FileDTO,
  GameDTO,
  GameListItem,
  GameTypePublic,
  GroupDTO,
  HistoryItem,
  JoinRequestDTO,
  MaterialDTO,
  MeResponse,
  PresenterView,
  PresentersResult,
  StateView,
  TaskDTO,
  TasksResult,
  TeamDTO,
} from './types';

const enc = encodeURIComponent;

export const api = {
  // auth
  me: () => apiRequest<MeResponse>('GET', '/api/auth/me'),
  logout: () => apiRequest<{ ok: boolean }>('POST', '/api/auth/logout', {}),
  devLogin: (username: string, displayName: string, admin: boolean) =>
    apiRequest<{ authenticated: boolean; user: any; is_admin: boolean }>('POST', '/api/auth/dev-login', {
      username,
      display_name: displayName,
      admin,
    }),

  // game types
  gameTypes: () => apiRequest<{ types: GameTypePublic[] }>('GET', '/api/game-types'),
  adminGameTypes: () => apiRequest<{ types: AdminGameType[] }>('GET', '/api/admin/game-types'),
  adminUpdateGameType: (typeId: string, scoring_mode: 'universal' | 'custom', active: boolean) =>
    apiRequest<{ type: AdminGameType }>('PUT', `/api/admin/game-types/${enc(typeId)}`, { scoring_mode, active }),

  // games
  listGames: (finished = false) => apiRequest<{ games: GameListItem[] }>('GET', '/api/games', undefined, { query: { finished } }),
  createGame: (payload: { name: string; type_id: string; team_count: number; settings: Record<string, any> }) =>
    apiRequest<CreateGameResult>('POST', '/api/games', payload),
  classView: (gameId: string) => apiRequest<ClassView>('GET', `/api/games/${enc(gameId)}/class-view`),
  presenterView: (gameId: string) => apiRequest<PresenterView>('GET', `/api/games/${enc(gameId)}/presenter-view`),
  access: (gameId: string) => apiRequest<AccessResult>('GET', `/api/games/${enc(gameId)}/access`),
  requestAccess: (gameId: string) =>
    apiRequest<{ already_presenter: boolean; request: JoinRequestDTO | null }>('POST', `/api/games/${enc(gameId)}/access/request`, {}),
  finishGame: (gameId: string) => apiRequest<{ finished: boolean; revision: number }>('POST', `/api/games/${enc(gameId)}/finish`, {}),
  deleteGame: (gameId: string) => apiRequest<{ ok: boolean }>('DELETE', `/api/games/${enc(gameId)}`),
  retryRuntime: (gameId: string) => apiRequest<{ ok: boolean; runtime_error: string | null }>('POST', `/api/games/${enc(gameId)}/runtime/retry`, {}),

  // presenters
  listPresenters: (gameId: string) => apiRequest<PresentersResult>('GET', `/api/games/${enc(gameId)}/presenters`),
  approveRequest: (gameId: string, requestId: string) =>
    apiRequest<{ ok: boolean }>('POST', `/api/games/${enc(gameId)}/presenters/requests/${enc(requestId)}/approve`, {}),
  rejectRequest: (gameId: string, requestId: string) =>
    apiRequest<{ ok: boolean }>('POST', `/api/games/${enc(gameId)}/presenters/requests/${enc(requestId)}/reject`, {}),
  removePresenter: (gameId: string, userId: string) =>
    apiRequest<{ ok: boolean }>('DELETE', `/api/games/${enc(gameId)}/presenters/${enc(userId)}`),

  // teams
  listTeams: (gameId: string) => apiRequest<{ teams: TeamDTO[] }>('GET', `/api/games/${enc(gameId)}/teams`),
  setTeamCount: (gameId: string, count: number) =>
    apiRequest<{ teams: TeamDTO[]; revision: number }>('PUT', `/api/games/${enc(gameId)}/teams/count`, { count }),

  // tasks & groups
  listTasks: (gameId: string, includeDeleted = false) =>
    apiRequest<TasksResult>('GET', `/api/games/${enc(gameId)}/tasks`, undefined, {
      query: { include_deleted: includeDeleted ? 'true' : undefined },
    }),
  createTask: (gameId: string, title: string, groupId?: string) =>
    apiRequest<{ task: TaskDTO; revision: number }>('POST', `/api/games/${enc(gameId)}/tasks`, {
      title,
      group_id: groupId || null,
    }),
  updateTask: (gameId: string, taskId: string, patch: { title?: string; group_id?: string }) =>
    apiRequest<{ task: TaskDTO }>('PATCH', `/api/games/${enc(gameId)}/tasks/${enc(taskId)}`, patch),
  deleteTask: (gameId: string, taskId: string) =>
    apiRequest<{ ok: boolean; revision: number }>('DELETE', `/api/games/${enc(gameId)}/tasks/${enc(taskId)}`),
  createGroup: (gameId: string, name: string) =>
    apiRequest<{ group: GroupDTO; revision: number }>('POST', `/api/games/${enc(gameId)}/groups`, { name }),
  renameGroup: (gameId: string, groupId: string, name: string) =>
    apiRequest<{ group: GroupDTO }>('PATCH', `/api/games/${enc(gameId)}/groups/${enc(groupId)}`, { name }),
  deleteGroup: (gameId: string, groupId: string) =>
    apiRequest<{ ok: boolean; revision: number }>('DELETE', `/api/games/${enc(gameId)}/groups/${enc(groupId)}`),

  // attempts
  createAttempt: (
    gameId: string,
    payload: { team_id: string; task_id: string; score: number; outcome: 'scored' | 'failed'; payload?: any; action_id: string },
  ) => apiRequest<AttemptResult>('POST', `/api/games/${enc(gameId)}/attempts`, payload),
  cancelAttempt: (gameId: string, attemptId: string, payload: { reason?: string; action_id: string }) =>
    apiRequest<AttemptResult>('POST', `/api/games/${enc(gameId)}/attempts/${enc(attemptId)}/cancel`, payload),

  // actions
  runAction: (gameId: string, payload: { type: string; payload?: Record<string, any>; action_id?: string }) =>
    apiRequest<{ ok: boolean; result?: any; revision: number; action_id?: string }>('POST', `/api/games/${enc(gameId)}/actions`, payload),

  // history
  history: (gameId: string, query: Record<string, string | number | undefined | null>) =>
    apiRequest<{ items: HistoryItem[] }>('GET', `/api/games/${enc(gameId)}/history`, undefined, { query }),

  // settings
  getSettings: (gameId: string) => apiRequest<{ settings: Record<string, any>; revision: number }>('GET', `/api/games/${enc(gameId)}/settings`),
  updateSettings: (gameId: string, settings: Record<string, any>) =>
    apiRequest<{ settings: Record<string, any>; revision: number }>('PUT', `/api/games/${enc(gameId)}/settings`, settings),

  // state
  getState: (gameId: string) => apiRequest<StateView>('GET', `/api/games/${enc(gameId)}/state`),
  editState: (gameId: string, state: any, reason: string) =>
    apiRequest<{ state: any; revision: number }>('PUT', `/api/games/${enc(gameId)}/state`, { state, reason }),

  // materials (presenter only; class never calls these)
  listMaterials: (gameId: string, targetType: 'game' | 'group' | 'task', targetId?: string | null) =>
    apiRequest<{ materials: MaterialDTO[] }>('GET', `/api/games/${enc(gameId)}/materials`, undefined, {
      query: { target_type: targetType, target_id: targetId || undefined },
    }),
  createMaterial: (gameId: string, payload: { target_type: 'game' | 'group' | 'task'; target_id?: string | null; body: string }) =>
    apiRequest<{ material: MaterialDTO }>('POST', `/api/games/${enc(gameId)}/materials`, payload),
  updateMaterial: (gameId: string, materialId: string, body: string) =>
    apiRequest<{ material: MaterialDTO }>('PUT', `/api/games/${enc(gameId)}/materials/${enc(materialId)}`, { body }),
  deleteMaterial: (gameId: string, materialId: string) =>
    apiRequest<{ ok: boolean }>('DELETE', `/api/games/${enc(gameId)}/materials/${enc(materialId)}`),
  uploadFiles: (gameId: string, materialId: string, files: File[]) => {
    const fd = new FormData();
    for (const f of files) fd.append('files', f, f.name);
    return apiRequest<{ files: FileDTO[] }>('POST', `/api/games/${enc(gameId)}/materials/${enc(materialId)}/files`, fd);
  },
  deleteFile: (gameId: string, fileId: string) =>
    apiRequest<{ ok: boolean }>('DELETE', `/api/games/${enc(gameId)}/files/${enc(fileId)}`),
  getJSON: <T>(path: string, opts?: RequestOptions) => apiRequest<T>('GET', path, undefined, opts),
};

export * from './types';
export { ApiError, errorMessage } from './client';
