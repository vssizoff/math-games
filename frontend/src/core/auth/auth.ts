import { reactive } from 'vue';
import { api, type MeResponse } from '@/core/api';

interface AuthState {
  loaded: boolean;
  me: MeResponse | null;
}

export const authState = reactive<AuthState>({ loaded: false, me: null });

export async function loadMe(force = false): Promise<MeResponse> {
  if (authState.loaded && !force && authState.me) return authState.me;
  try {
    authState.me = await api.me();
  } catch {
    authState.me = null;
  }
  authState.loaded = true;
  return authState.me as MeResponse;
}

export function isAuthenticated(): boolean {
  return !!authState.me?.authenticated;
}

export function isAdmin(): boolean {
  return !!authState.me?.authenticated && !!authState.me?.is_admin;
}

export function oidcLogin(redirect?: string): void {
  const target = redirect || window.location.pathname + window.location.search;
  window.location.href = '/api/auth/login?redirect=' + encodeURIComponent(target);
}

export async function devLogin(username: string, displayName: string, admin: boolean): Promise<void> {
  await api.devLogin(username, displayName || username, admin);
  await loadMe(true);
}

export async function logout(): Promise<void> {
  try {
    await api.logout();
  } finally {
    authState.me = null;
    authState.loaded = false;
    await loadMe(true);
  }
}
