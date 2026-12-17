<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue';
import { api, errorMessage, type CreateGameResult, type GameTypePublic } from '@/core/api';
import { authState, loadMe } from '@/core/auth/auth';
import { getLocalGameType } from '@/core/game-types/registry';
import LoginPanel from '@/shared/components/LoginPanel.vue';

const origin = window.location.origin;
const types = ref<GameTypePublic[]>([]);
const loading = ref(true);
const error = ref('');
const name = ref('');
const typeId = ref('');
const teamCount = ref(4);
const settings = ref<Record<string, any>>({});
const creating = ref(false);
const created = ref<CreateGameResult | null>(null);
const rawSettingsText = ref('{}');

const selectedType = computed(() => types.value.find((t) => t.id === typeId.value) || null);
const localEntry = computed(() => (typeId.value ? getLocalGameType(typeId.value) : undefined));
const settingsComponent = computed(() => localEntry.value?.Settings || null);

async function loadTypes() {
  loading.value = true;
  error.value = '';
  try {
    const res = await api.gameTypes();
    types.value = res.types;
    if (res.types.length > 0) {
      typeId.value = res.types[0].id;
    }
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

watch(typeId, () => {
  const t = selectedType.value;
  if (t) {
    teamCount.value = t.default_team_count || 4;
  }
  settings.value = {};
  rawSettingsText.value = '{}';
  error.value = '';
});

onMounted(async () => {
  await loadMe();
  if (authState.me?.authenticated) {
    await loadTypes();
  } else {
    loading.value = false;
  }
});

async function submit() {
  error.value = '';
  if (!name.value.trim()) {
    error.value = 'Введите название игры';
    return;
  }
  if (!typeId.value) {
    error.value = 'Выберите тип игры';
    return;
  }
  const count = Number(teamCount.value);
  if (!Number.isInteger(count) || count < 1 || count > 100) {
    error.value = 'Количество команд должно быть целым числом от 1 до 100';
    return;
  }
  let settingsPayload: Record<string, any> = settings.value;
  if (!localEntry.value) {
    try {
      settingsPayload = JSON.parse(rawSettingsText.value || '{}');
    } catch {
      error.value = 'Настройки должны быть корректным JSON-объектом';
      return;
    }
  }
  creating.value = true;
  try {
    created.value = await api.createGame({
      name: name.value.trim(),
      type_id: typeId.value,
      team_count: count,
      settings: settingsPayload,
    });
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    creating.value = false;
  }
}
</script>

<template>
  <div class="container page">
    <h1>Создать игру</h1>

    <div v-if="!authState.loaded" class="muted">Проверка авторизации…</div>

    <template v-else-if="!authState.me?.authenticated">
      <p class="muted">Создавать игры могут только авторизованные пользователи.</p>
      <div style="max-width: 520px">
        <LoginPanel title="Вход для создания игры" />
      </div>
    </template>

    <template v-else-if="created">
      <div class="card">
        <h2>Игра «{{ created.game.name }}» создана</h2>
        <div class="stack">
          <div>
            <div class="muted small">Ссылка для экрана класса (можно открыть без авторизации):</div>
            <div class="row">
              <a class="mono break" :href="created.class_url" target="_blank">{{ origin + created.class_url }}</a>
            </div>
          </div>
          <div>
            <div class="muted small">Ссылка для ведущего:</div>
            <div class="mono break">{{ origin + created.presenter_url }}</div>
          </div>
          <div class="row">
            <RouterLink class="btn primary" :to="created.presenter_url">Открыть панель ведущего</RouterLink>
            <RouterLink class="btn" :to="created.class_url" target="_blank">Открыть экран класса</RouterLink>
            <button class="btn ghost" @click="created = null">Создать ещё одну</button>
          </div>
        </div>
      </div>
    </template>

    <template v-else>
      <div v-if="error" class="alert error" style="margin-bottom: 14px">{{ error }}</div>
      <div v-if="loading" class="muted">Загрузка типов игр…</div>
      <div v-else-if="types.length === 0" class="alert warning">
        Нет доступных активных типов игр. Обратитесь к администратору платформы.
      </div>
      <form v-else class="card" style="max-width: 720px" @submit.prevent="submit">
        <div class="stack">
          <label class="field">
            Название игры
            <input v-model="name" type="text" maxlength="200" placeholder="Например: ЗМШ 26 9 классы" :disabled="creating" />
          </label>
          <label class="field">
            Тип игры
            <select v-model="typeId" :disabled="creating">
              <option v-for="t in types" :key="t.id" :value="t.id">{{ t.name }} ({{ t.id }}, v{{ t.version }})</option>
            </select>
            <span v-if="selectedType?.description" class="hint">{{ selectedType.description }}</span>
          </label>
          <label class="field" style="max-width: 220px">
            Количество команд
            <input v-model.number="teamCount" type="number" min="1" max="100" step="1" :disabled="creating" />
            <span class="hint">Команды нумеруются 1..N, состав можно менять в ходе игры</span>
          </label>

          <div>
            <h3>Настройки игры</h3>
            <component
              :is="settingsComponent"
              v-if="settingsComponent"
              v-model="settings"
              mode="create"
            />
            <template v-else>
              <div class="alert warning" style="margin-bottom: 8px">
                У типа игры нет фронтенд-компонента настроек в этой сборке — введите JSON вручную (или оставьте {}).
              </div>
              <label class="field">
                Настройки (JSON-объект)
                <textarea v-model="rawSettingsText" rows="6"></textarea>
              </label>
            </template>
          </div>

          <div class="row">
            <button class="btn primary" type="submit" :disabled="creating">
              {{ creating ? 'Создание…' : 'Создать игру' }}
            </button>
            <RouterLink class="btn" to="/">Отмена</RouterLink>
          </div>
        </div>
      </form>
    </template>
  </div>
</template>
