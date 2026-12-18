<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { useRoute } from 'vue-router';
import { api, ApiError, errorMessage, type AccessResult } from '@/core/api';
import { authState, loadMe } from '@/core/auth/auth';
import LoginPanel from '@/shared/components/LoginPanel.vue';
import PresenterShell from '@/shared/components/PresenterShell.vue';

const route = useRoute();
const gameId = computed(() => String(route.params.id || ''));

const checking = ref(true);
const access = ref<AccessResult | null>(null);
const error = ref('');
const notFound = ref(false);
const requesting = ref(false);
const requestError = ref('');
let pollTimer: number | null = null;
let unmounted = false;

function stopPoll() {
  if (pollTimer !== null) {
    window.clearInterval(pollTimer);
    pollTimer = null;
  }
}

function startPoll() {
  if (pollTimer !== null) return;
  pollTimer = window.setInterval(() => {
    void checkAccess(true);
  }, 4000);
}

async function checkAccess(silent = false) {
  if (unmounted) return;
  if (!authState.me?.authenticated) {
    checking.value = false;
    return;
  }
  try {
    const res = await api.access(gameId.value);
    if (unmounted) return;
    access.value = res;
    error.value = '';
    notFound.value = false;
    if (res.is_presenter) {
      stopPoll();
    } else {
      startPoll();
    }
  } catch (e) {
    if (unmounted) return;
    if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
      // Session may have expired — refresh auth state and show login again.
      await loadMe(true);
      access.value = null;
      if (!authState.me?.authenticated) {
        stopPoll();
      } else if (!silent) {
        error.value = e.message;
      }
      return;
    }
    if (e instanceof ApiError && e.status === 404) {
      notFound.value = true;
      stopPoll();
    }
    if (!silent) {
      if (e instanceof ApiError && e.status === 404) {
        error.value = e.message || 'Игра не найдена';
      } else {
        error.value = errorMessage(e);
      }
    }
  } finally {
    if (!unmounted) checking.value = false;
  }
}

onMounted(async () => {
  await loadMe();
  await checkAccess();
});

onBeforeUnmount(() => {
  unmounted = true;
  stopPoll();
});

async function requestAccess() {
  requestError.value = '';
  requesting.value = true;
  try {
    const res = await api.requestAccess(gameId.value);
    if (res.already_presenter) {
      await checkAccess();
    } else {
      await checkAccess();
    }
  } catch (e) {
    requestError.value = errorMessage(e);
  } finally {
    requesting.value = false;
  }
}

const pending = computed(() => access.value?.request?.status === 'pending');
const rejected = computed(() => access.value?.request?.status === 'rejected');
</script>

<template>
  <PresenterShell v-if="access?.is_presenter && authState.me?.authenticated && !notFound" :key="gameId" :game-id="gameId" />
  <div v-else class="container page">
    <div v-if="checking && !access && !error" class="muted">Проверка доступа…</div>

    <template v-else-if="notFound">
      <div class="card">
        <h2>Игра не найдена</h2>
        <div class="alert error" style="margin-bottom: 12px">{{ error || 'Игра с таким идентификатором не существует.' }}</div>
        <RouterLink class="btn" to="/">К списку игр</RouterLink>
      </div>
    </template>

    <template v-else-if="!authState.me?.authenticated">
      <div class="presenter-login-layout">
        <div>
          <LoginPanel title="Вход для ведущего" />
        </div>
        <div class="card">
          <h3>Доступ к панели ведущего</h3>
          <p class="muted">
            Панель ведущего требует входа. После входа, если вы ещё не являетесь ведущим этой игры, можно запросить доступ —
            создатель игры увидит заявку и сможет её одобрить.
          </p>
          <RouterLink class="btn" :to="`/game/${gameId}/class`">Открыть экран класса (без входа)</RouterLink>
        </div>
      </div>
    </template>

    <template v-else-if="access">
      <div class="card" style="max-width: 620px">
        <h2>{{ access.game?.name || 'Игра' }}</h2>
        <div class="muted small" style="margin-bottom: 12px">Тип игры: {{ access.game?.type_name || access.game?.type_id }}</div>
        <div v-if="requestError" class="alert error" style="margin-bottom: 12px">{{ requestError }}</div>
        <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>

        <template v-if="pending">
          <div class="alert info" style="margin-bottom: 12px">
            Заявка на доступ ведущего отправлена. Ожидайте подтверждения создателя игры — страница обновится автоматически.
          </div>
          <div class="row">
            <span class="badge warning">ожидает одобрения</span>
            <RouterLink class="btn small" :to="`/game/${gameId}/class`">Экран класса</RouterLink>
          </div>
        </template>
        <template v-else>
          <div v-if="rejected" class="alert warning" style="margin-bottom: 12px">
            Предыдущая заявка была отклонена. Вы можете запросить доступ повторно.
          </div>
          <div v-else class="alert info" style="margin-bottom: 12px">
            У вас пока нет прав ведущего этой игры. Запросите доступ — создатель игры или другой ведущий сможет одобрить заявку.
          </div>
          <div class="row">
            <button class="btn primary" :disabled="requesting" @click="requestAccess">
              {{ requesting ? 'Отправка…' : rejected ? 'Запросить доступ снова' : 'Запросить доступ ведущего' }}
            </button>
            <RouterLink class="btn" :to="`/game/${gameId}/class`">Экран класса</RouterLink>
            <RouterLink class="btn ghost" to="/">К списку игр</RouterLink>
          </div>
        </template>
      </div>
    </template>

    <template v-else>
      <div class="card">
        <h2>Не удалось открыть панель ведущего</h2>
        <div class="alert error" style="margin-bottom: 12px">{{ error || 'Неизвестная ошибка' }}</div>
        <div class="row">
          <button class="btn" @click="checkAccess()">Повторить</button>
          <RouterLink class="btn ghost" to="/">К списку игр</RouterLink>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
.presenter-login-layout {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 300px), 1fr));
  gap: 12px;
  align-items: start;
  max-width: 940px;
}
</style>
