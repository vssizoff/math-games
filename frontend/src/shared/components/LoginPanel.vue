<script setup lang="ts">
import { ref } from 'vue';
import { authState, devLogin, oidcLogin } from '@/core/auth/auth';
import { errorMessage } from '@/core/api';

withDefaults(defineProps<{ compact?: boolean; title?: string }>(), {
  compact: false,
  title: 'Вход',
});

const username = ref('');
const displayName = ref('');
const admin = ref(false);
const busy = ref(false);
const error = ref('');
const devOpen = ref(false);

async function submitDev() {
  error.value = '';
  if (!username.value.trim()) {
    error.value = 'Введите имя пользователя';
    return;
  }
  busy.value = true;
  try {
    await devLogin(username.value.trim(), displayName.value.trim() || username.value.trim(), admin.value);
    window.location.reload();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <div v-if="compact" class="row login-compact" style="gap: 8px">
    <button v-if="authState.me?.oidc_enabled" class="btn small primary" @click="oidcLogin()">Войти</button>
    <template v-if="authState.me?.dev_auth">
      <button v-if="!devOpen" class="btn small" @click="devOpen = true">Dev-вход</button>
      <form v-else class="row login-compact-form" style="gap: 6px" @submit.prevent="submitDev">
        <input v-model="username" type="text" placeholder="Логин" style="width: 120px" :disabled="busy" />
        <label class="checkbox small"><input v-model="admin" type="checkbox" :disabled="busy" /> админ</label>
        <button class="btn small primary" type="submit" :disabled="busy">Войти</button>
        <button class="btn small ghost" type="button" @click="devOpen = false">×</button>
      </form>
    </template>
  </div>
  <div v-else class="card">
    <h2>{{ title }}</h2>
    <p class="muted">Войдите, чтобы продолжить.</p>
    <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>
    <div class="stack">
      <button v-if="authState.me?.oidc_enabled" class="btn primary" @click="oidcLogin()">Войти через OIDC</button>
      <form v-if="authState.me?.dev_auth" class="stack" @submit.prevent="submitDev">
        <div class="form-grid">
          <label class="field">
            Логин (dev)
            <input v-model="username" type="text" placeholder="например, presenter1" :disabled="busy" />
          </label>
          <label class="field">
            Отображаемое имя
            <input v-model="displayName" type="text" placeholder="необязательно" :disabled="busy" />
          </label>
        </div>
        <label class="checkbox"><input v-model="admin" type="checkbox" :disabled="busy" /> Администратор платформы (группа администраторов)</label>
        <div>
          <button class="btn primary" type="submit" :disabled="busy">{{ busy ? 'Входим…' : 'Войти (dev)' }}</button>
        </div>
        <p class="muted small" style="margin: 0">
          DEV_AUTH включён только для локальной разработки и тестов. В production используется OIDC (Authentik).
        </p>
      </form>
      <p v-if="!authState.me?.oidc_enabled && !authState.me?.dev_auth" class="muted">Способы входа не настроены на сервере.</p>
    </div>
  </div>
</template>
