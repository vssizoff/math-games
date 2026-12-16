<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { api, errorMessage, type StateAuditDTO } from '@/core/api';
import { usePresenterContext } from '@/core/tabs/contracts';
import ConfirmDialog from './ConfirmDialog.vue';

const ctx = usePresenterContext();

const loading = ref(false);
const saving = ref(false);
const retrying = ref(false);
const error = ref('');
const success = ref('');
const editorText = ref('{}');
const reason = ref('');
const revision = ref(0);
const runtimeError = ref<string | null>(null);
const audit = ref<StateAuditDTO[]>([]);
const confirmOpen = ref(false);

const parsedState = computed<{ ok: boolean; value?: any; error?: string }>(() => {
  try {
    const v = JSON.parse(editorText.value);
    if (v === null || typeof v !== 'object' || Array.isArray(v)) {
      return { ok: false, error: 'Состояние должно быть JSON-объектом' };
    }
    return { ok: true, value: v };
  } catch (e) {
    return { ok: false, error: 'Некорректный JSON: ' + (e instanceof Error ? e.message : String(e)) };
  }
});

async function load() {
  loading.value = true;
  error.value = '';
  try {
    const res = await api.getState(ctx.gameId);
    editorText.value = JSON.stringify(res.state ?? {}, null, 2);
    revision.value = res.revision;
    runtimeError.value = res.runtime_error;
    audit.value = res.audit || [];
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

onMounted(() => {
  void load();
});

function askSave() {
  error.value = '';
  success.value = '';
  if (!parsedState.value.ok) {
    error.value = parsedState.value.error || 'Некорректное состояние';
    return;
  }
  if (!reason.value.trim()) {
    error.value = 'Укажите причину ручного редактирования состояния';
    return;
  }
  confirmOpen.value = true;
}

async function doSave() {
  if (!parsedState.value.ok) return;
  saving.value = true;
  error.value = '';
  success.value = '';
  try {
    const res = await api.editState(ctx.gameId, parsedState.value.value, reason.value.trim());
    revision.value = res.revision;
    reason.value = '';
    confirmOpen.value = false;
    success.value = 'Состояние сохранено, runtime перезапущен';
    ctx.notify('success', 'Состояние игры обновлено');
    await load();
    await ctx.refreshView();
  } catch (e) {
    confirmOpen.value = false;
    error.value = errorMessage(e);
  } finally {
    saving.value = false;
  }
}

async function retryRuntime() {
  retrying.value = true;
  error.value = '';
  success.value = '';
  try {
    const res = await api.retryRuntime(ctx.gameId);
    runtimeError.value = res.runtime_error;
    if (res.ok) {
      success.value = 'Runtime пересоздан, on_restore выполнен успешно';
      ctx.notify('success', 'Runtime игры восстановлен');
    } else {
      error.value = 'Не удалось восстановить runtime: ' + (res.runtime_error || 'неизвестная ошибка');
    }
    await load();
    await ctx.refreshView();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    retrying.value = false;
  }
}

function pretty(v: any): string {
  try {
    return JSON.stringify(v, null, 2);
  } catch {
    return String(v);
  }
}
</script>

<template>
  <div class="stack">
    <div v-if="runtimeError || ctx.runtimeError.value" class="card">
      <div class="alert error" style="margin-bottom: 12px">
        <strong>Runtime игры недоступен.</strong> {{ runtimeError || ctx.runtimeError.value }}
        <div class="small" style="margin-top: 4px">Состояние не изменено. Исправьте state вручную или пересоздайте runtime (повторный on_restore).</div>
      </div>
      <button class="btn primary" :disabled="retrying" @click="retryRuntime">
        {{ retrying ? 'Восстановление…' : 'Пересоздать runtime (on_restore)' }}
      </button>
    </div>

    <div class="card">
      <div class="section-title">
        <div>
          <h2 style="margin: 0">Состояние игры (plugin_state)</h2>
          <div class="muted small">Ручное редактирование сохраняется в аудит (старое/новое состояние, автор, причина) и увеличивает state_revision.</div>
        </div>
        <button class="btn small" :disabled="loading" @click="load">Обновить</button>
      </div>

      <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>
      <div v-if="success" class="alert success" style="margin-bottom: 12px">{{ success }}</div>
      <div v-if="loading" class="muted">Загрузка состояния…</div>

      <template v-else>
        <label class="field">
          JSON состояния
          <textarea v-model="editorText" rows="16" spellcheck="false"></textarea>
          <span v-if="!parsedState.ok" class="hint" style="color: var(--danger)">{{ parsedState.error }}</span>
        </label>
        <label class="field" style="margin-top: 10px">
          Причина изменения (обязательно)
          <input v-model="reason" type="text" maxlength="500" placeholder="Например: исправление счёта команды 2 после сбоя" />
        </label>
        <div class="row" style="margin-top: 12px">
          <button class="btn primary" :disabled="saving || !parsedState.ok" @click="askSave">Сохранить состояние</button>
          <span class="muted small">Ревизия: {{ revision }}</span>
        </div>
      </template>
    </div>

    <div class="card">
      <h2>Аудит изменений состояния</h2>
      <div v-if="audit.length === 0" class="muted small">Ручных изменений состояния ещё не было.</div>
      <div v-for="a in audit" :key="a.id" class="history-item">
        <div class="meta">
          <span class="badge accent">{{ a.author?.display_name || a.author?.username || '—' }}</span>
          <span>{{ new Date(a.created_at).toLocaleString('ru-RU') }}</span>
          <span v-if="a.reason">· {{ a.reason }}</span>
        </div>
        <div class="row top" style="gap: 10px">
          <details class="json-details grow">
            <summary>было</summary>
            <pre class="json">{{ pretty(a.old_state) }}</pre>
          </details>
          <details class="json-details grow">
            <summary>стало</summary>
            <pre class="json">{{ pretty(a.new_state) }}</pre>
          </details>
        </div>
      </div>
    </div>

    <ConfirmDialog
      :open="confirmOpen"
      title="Перезаписать состояние игры?"
      message="Текущее plugin_state будет заменено вручную. Runtime будет перезапущен, активные таймеры пересозданы через on_restore."
      confirm-label="Сохранить состояние"
      danger
      :busy="saving"
      @confirm="doSave"
      @cancel="confirmOpen = false"
    />
  </div>
</template>
