<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { api, errorMessage, type GameListItem, type GameTypePublic } from '@/core/api';

const games = ref<GameListItem[]>([]);
const types = ref<GameTypePublic[]>([]);
const loading = ref(true);
const error = ref('');

async function load() {
  loading.value = true;
  error.value = '';
  try {
    const [g, t] = await Promise.all([api.listGames(false), api.gameTypes()]);
    games.value = g.games;
    types.value = t.types;
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

onMounted(() => {
  void load();
});
</script>

<template>
  <div class="container page">
    <div class="section-title">
      <div>
        <h1>Активные игры</h1>
        <p class="muted" style="margin: 0">Выберите игру, чтобы открыть экран класса или панель ведущего.</p>
      </div>
      <div class="row">
        <button class="btn small" :disabled="loading" @click="load">Обновить</button>
        <RouterLink class="btn primary" to="/create">Создать игру</RouterLink>
      </div>
    </div>

    <div v-if="error" class="alert error" style="margin-bottom: 14px">{{ error }}</div>

    <div v-if="types.length === 0 && !loading" class="alert warning" style="margin-bottom: 14px">
      Нет активных типов игр. Администратор должен зарегистрировать и активировать тип игры в разделе «Администрирование».
    </div>

    <div v-if="loading" class="muted">Загрузка игр…</div>
    <div v-else-if="games.length === 0" class="empty">
      Активных игр пока нет.
      <div style="margin-top: 10px"><RouterLink class="btn primary" to="/create">Создать первую игру</RouterLink></div>
    </div>
    <div v-else class="game-grid">
      <div v-for="g in games" :key="g.id" class="game-card">
        <div class="row between">
          <h3>{{ g.name }}</h3>
          <span class="badge">{{ g.type_name || g.type_id }}</span>
        </div>
        <div class="muted small">
          Команд: {{ g.team_count }} · создана {{ new Date(g.created_at).toLocaleString('ru-RU') }}
        </div>
        <div class="row" style="gap: 6px">
          <span class="badge accent">{{ g.scoring_mode === 'custom' ? 'custom-оценивание' : 'универсальное оценивание' }}</span>
          <span class="badge">{{ g.type_id }}</span>
        </div>
        <div class="actions">
          <RouterLink class="btn primary small" :to="`/game/${g.id}/class`">Экран класса</RouterLink>
          <RouterLink class="btn small" :to="`/game/${g.id}/host`">Панель ведущего</RouterLink>
        </div>
      </div>
    </div>
  </div>
</template>
