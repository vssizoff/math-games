export interface MeUser {
  id: string;
  username: string;
  display_name: string;
  email?: string;
  is_admin: boolean;
}

export interface MeResponse {
  authenticated: boolean;
  user?: MeUser;
  dev_auth: boolean;
  oidc_enabled: boolean;
  is_admin: boolean;
  admin_group: string;
  server_time: string;
}

export interface GameTypePublic {
  id: string;
  name: string;
  description: string;
  version: string;
  scoring_mode: 'universal' | 'custom';
  quick_scores: number[];
  allow_failed: boolean;
  default_team_count: number;
  has_settings: boolean;
}

export interface AdminGameType {
  type_id: string;
  installed: boolean;
  registered: boolean;
  active: boolean;
  scoring_mode: 'universal' | 'custom';
  name: string;
  description: string;
  version: string;
  db_version: string;
  registered_at?: string;
  updated_at?: string;
}

export interface GameDTO {
  id: string;
  name: string;
  type_id: string;
  type_name: string;
  logic_version: string;
  scoring_mode: 'universal' | 'custom';
  quick_scores: number[];
  allow_failed: boolean;
  default_team_count: number;
  finished: boolean;
  finished_at?: string;
  created_at: string;
  team_count: number;
}

export interface GameListItem {
  id: string;
  name: string;
  type_id: string;
  type_name: string;
  finished: boolean;
  finished_at?: string;
  created_at: string;
  team_count: number;
  scoring_mode: 'universal' | 'custom';
}

export interface CreateGameResult {
  game: GameDTO;
  class_url: string;
  presenter_url: string;
  revision: number;
}

export interface ClassView {
  game: GameDTO;
  revision: number;
  lua_view: any;
  unavailable: boolean;
  server_time: string;
}

export interface CurrentUserInfo {
  id: string;
  username: string;
  display_name: string;
  is_creator: boolean;
}

export interface PresenterView {
  game: GameDTO;
  revision: number;
  lua_view: any;
  runtime_error: string | null;
  current_user: CurrentUserInfo;
  server_time: string;
}

export interface JoinRequestDTO {
  id: string;
  user_id?: string;
  username?: string;
  display_name?: string;
  status: string;
  created_at: string;
}

export interface AccessResult {
  is_presenter: boolean;
  is_creator: boolean;
  request: JoinRequestDTO | null;
  game: GameDTO;
  scoring_mode: string;
}

export interface TabPresence {
  user_id: string;
  username: string;
  display_name: string;
  tab_id: string;
  connected_at: string;
}

export interface PresenterDTO {
  user_id: string;
  username: string;
  display_name: string;
  role: string;
  is_creator: boolean;
  created_at: string;
  tabs: TabPresence[];
}

export interface PresentersResult {
  presenters: PresenterDTO[];
  requests: JoinRequestDTO[];
}

export interface TeamDTO {
  id: string;
  number: number;
  active: boolean;
}

export interface GroupDTO {
  id: string;
  name: string;
  is_default: boolean;
  created_at: string;
}

export interface TaskDTO {
  id: string;
  title: string;
  group_id: string;
  position: number;
  max_score: number;
  deleted_at?: string;
  created_at: string;
}

export interface TasksResult {
  groups: GroupDTO[];
  tasks: TaskDTO[];
}

export interface AttemptDTO {
  id: string;
  game_id: string;
  team_id: string;
  team_number: number;
  task_id: string;
  task_title: string;
  group_id: string;
  presenter_id: string;
  presenter_username: string;
  presenter_display_name: string;
  score: number;
  outcome: 'scored' | 'failed';
  payload: any;
  action_id: string;
  created_at: string;
  cancelled_at?: string;
  cancelled_by?: { id: string; username: string; display_name: string };
  cancel_reason?: string;
}

export interface AttemptResult {
  attempt: AttemptDTO;
  revision: number;
  created: boolean;
}

export interface HistoryItem {
  key: string;
  kind: 'attempt' | 'event';
  event_type: string;
  created_at: string;
  actor?: { id: string; username: string; display_name: string };
  audience?: string;
  revision?: number;
  event_id?: number;
  seq?: number;
  data?: any;
  attempt?: AttemptDTO;
}

export interface FileDTO {
  id: string;
  material_id: string;
  original_name: string;
  content_type: string;
  size_bytes: number;
  url: string;
  created_at: string;
}

export interface MaterialDTO {
  id: string;
  game_id: string;
  target_type: 'game' | 'group' | 'task';
  target_id: string | null;
  body: string;
  created_by?: { id: string; username: string; display_name: string };
  created_at: string;
  updated_at: string;
  files: FileDTO[];
}

export interface StateAuditDTO {
  id: number;
  author?: { id: string; username: string; display_name: string };
  reason: string;
  old_state: any;
  new_state: any;
  created_at: string;
}

export interface StateView {
  state: any;
  revision: number;
  runtime_error: string | null;
  audit: StateAuditDTO[];
}

export interface LockInfo {
  task_id: string;
  team_id: string;
  presenter_id: string;
  username: string;
  display_name?: string;
  tab_id: string;
}

export interface EventDTO {
  id: number;
  game_id: string;
  seq: number;
  revision: number;
  kind: string;
  event_type: string;
  audience: 'public' | 'presenters' | 'internal';
  data: any;
  actor_user_id?: string;
  created_at: string;
}
