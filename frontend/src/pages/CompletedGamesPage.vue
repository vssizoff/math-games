<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { api, errorMessage, type GameListItem } from '@/core/api';
import { authState, loadMe } from '@/core/auth/auth';

const games = ref<GameListItem[]>([]);
const loading = ref(true);
const error = ref('');
const notice = ref('');
const deletingId = ref<string | null>(null);

async function load() {
  loading.value = true;
  error.value = '';
  try {
    const res = await api.listGames(true);
    games.value = res.games;
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

async function removeGame(g: GameListItem) {
  if (!window.confirm(`Удалить завершённую игру «${g.name}»? Это действие необратимо.`)) return;
  deletingId.value = g.id;
  error.value = '';
  notice.value = '';
  try {
    await api.deleteGame(g.id);
    games.value = games.value.filter((item) => item.id !== g.id);
    notice.value = `Игра «${g.name}» удалена.`;
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    deletingId.value = null;
  }
}

onMounted(() => {
  void load();
  void loadMe();
});
</script>

<template>
  <div class="container page">
    <div class="section-title">
      <div>
        <h1>Завершённые игры</h1>
        <p class="muted" style="margin: 0">Завершённые игры доступны только для просмотра: экран класса и панель ведущего в режиме чтения.</p>
      </div>
      <button class="btn small" :disabled="loading" @click="load">Обновить</button>
    </div>

    <div v-if="error" class="alert error" style="margin-bottom: 14px">{{ error }}</div>
    <div v-if="notice" class="alert success" style="margin-bottom: 14px">{{ notice }}</div>
    <div v-if="loading" class="muted">Загрузка…</div>
    <div v-else-if="games.length === 0" class="empty">Завершённых игр пока нет.</div>
    <div v-else class="game-grid">
      <div v-for="g in games" :key="g.id" class="game-card">
        <div class="row between">
          <h3>{{ g.name }}</h3>
          <span class="badge accent">завершена</span>
        </div>
        <div class="muted small">
          {{ g.type_name || g.type_id }} · команд: {{ g.team_count }}
        </div>
        <div class="muted small">
          Создана {{ new Date(g.created_at).toLocaleString('ru-RU') }}
          <span v-if="g.finished_at"> · завершена {{ new Date(g.finished_at).toLocaleString('ru-RU') }}</span>
        </div>
        <div class="actions">
          <RouterLink class="btn primary small" :to="`/game/${g.id}/class`">Экран класса</RouterLink>
          <RouterLink class="btn small" :to="`/game/${g.id}/host`">Панель ведущего</RouterLink>
          <button
            v-if="authState.me?.is_admin"
            class="btn danger small"
            :disabled="deletingId === g.id"
            @click="removeGame(g)"
          >
            {{ deletingId === g.id ? 'Удаление…' : 'Удалить' }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
