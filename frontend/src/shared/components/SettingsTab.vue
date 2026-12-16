<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue';
import { api, errorMessage } from '@/core/api';
import { usePresenterContext } from '@/core/tabs/contracts';

const ctx = usePresenterContext();
const props = defineProps<{ settingsComponent?: any }>();

const loading = ref(false);
const saving = ref(false);
const error = ref('');
const success = ref('');
const original = ref<Record<string, any>>({});
const draft = ref<Record<string, any>>({});
const rawText = ref('');
const revision = ref(0);

const dirty = computed(() => JSON.stringify(original.value) !== JSON.stringify(draft.value));

async function load() {
  loading.value = true;
  error.value = '';
  success.value = '';
  try {
    const res = await api.getSettings(ctx.gameId);
    const obj = res.settings && typeof res.settings === 'object' && !Array.isArray(res.settings) ? res.settings : {};
    original.value = JSON.parse(JSON.stringify(obj));
    draft.value = JSON.parse(JSON.stringify(obj));
    rawText.value = JSON.stringify(obj, null, 2);
    revision.value = res.revision;
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

watch(
  () => draft.value,
  (v) => {
    rawText.value = JSON.stringify(v, null, 2);
  },
  { deep: true },
);

function onRawInput(ev: Event) {
  const text = (ev.target as HTMLTextAreaElement).value;
  rawText.value = text;
  try {
    const parsed = JSON.parse(text);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      draft.value = parsed;
    }
  } catch {
    // keep raw text until valid JSON
  }
}

onMounted(() => {
  void load();
});

function reset() {
  draft.value = JSON.parse(JSON.stringify(original.value));
  rawText.value = JSON.stringify(original.value, null, 2);
  error.value = '';
  success.value = '';
}

async function save() {
  error.value = '';
  success.value = '';
  let payload: Record<string, any>;
  if (!props.settingsComponent) {
    try {
      payload = JSON.parse(rawText.value);
    } catch {
      error.value = 'Некорректный JSON настроек';
      return;
    }
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
      error.value = 'Настройки должны быть JSON-объектом';
      return;
    }
  } else {
    payload = draft.value;
  }
  saving.value = true;
  try {
    const res = await api.updateSettings(ctx.gameId, payload);
    const obj = res.settings && typeof res.settings === 'object' && !Array.isArray(res.settings) ? res.settings : payload;
    original.value = JSON.parse(JSON.stringify(obj));
    draft.value = JSON.parse(JSON.stringify(obj));
    rawText.value = JSON.stringify(obj, null, 2);
    revision.value = res.revision;
    success.value = 'Настройки сохранены';
    ctx.notify('success', 'Настройки сохранены');
    await ctx.refreshView();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <div class="card">
    <div class="section-title">
      <div>
        <h2 style="margin: 0">Настройки игры</h2>
        <div class="muted small">Изменения проходят через Lua-обработчик on_settings_change и валидируются логикой типа игры.</div>
      </div>
      <button class="btn small" :disabled="loading" @click="load">Обновить</button>
    </div>

    <div v-if="ctx.game.value?.finished" class="alert info" style="margin-bottom: 12px">Игра завершена — настройки доступны только для просмотра.</div>
    <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>
    <div v-if="success" class="alert success" style="margin-bottom: 12px">{{ success }}</div>
    <div v-if="loading" class="muted">Загрузка настроек…</div>

    <template v-else>
      <component
        :is="props.settingsComponent"
        v-if="props.settingsComponent"
        v-model="draft"
        :game-id="ctx.gameId"
        mode="edit"
      />
      <label v-else class="field">
        Настройки (JSON-объект)
        <textarea :value="rawText" rows="10" @input="onRawInput"></textarea>
      </label>

      <div class="row" style="margin-top: 14px">
        <button class="btn primary" :disabled="saving || !dirty || !!ctx.game.value?.finished" @click="save">
          {{ saving ? 'Сохранение…' : 'Сохранить настройки' }}
        </button>
        <button class="btn" :disabled="saving || !dirty" @click="reset">Сбросить изменения</button>
        <span class="muted small">Ревизия: {{ revision }}<span v-if="dirty"> · есть несохранённые изменения</span></span>
      </div>
    </template>
  </div>
</template>
