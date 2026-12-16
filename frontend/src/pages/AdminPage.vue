<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue';
import { api, errorMessage, type AdminGameType } from '@/core/api';
import { authState, loadMe } from '@/core/auth/auth';
import LoginPanel from '@/shared/components/LoginPanel.vue';

const loading = ref(true);
const error = ref('');
const success = ref('');
const types = ref<AdminGameType[]>([]);
const edits = reactive<Record<string, { scoring_mode: 'universal' | 'custom'; active: boolean }>>({});
const saving = ref<string | null>(null);

function syncEdits(list: AdminGameType[]) {
  for (const k of Object.keys(edits)) delete edits[k];
  for (const t of list) {
    edits[t.type_id] = {
      scoring_mode: t.scoring_mode === 'custom' ? 'custom' : 'universal',
      active: !!t.active,
    };
  }
}

async function load() {
  loading.value = true;
  error.value = '';
  try {
    const res = await api.adminGameTypes();
    types.value = res.types;
    syncEdits(res.types);
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

onMounted(async () => {
  await loadMe();
  if (authState.me?.authenticated && authState.me?.is_admin) {
    await load();
  } else {
    loading.value = false;
  }
});

async function save(t: AdminGameType) {
  const edit = edits[t.type_id];
  if (!edit) return;
  saving.value = t.type_id;
  error.value = '';
  success.value = '';
  try {
    const res = await api.adminUpdateGameType(t.type_id, edit.scoring_mode, edit.active);
    const idx = types.value.findIndex((x) => x.type_id === t.type_id);
    if (idx >= 0) types.value[idx] = res.type;
    edits[t.type_id] = {
      scoring_mode: res.type.scoring_mode === 'custom' ? 'custom' : 'universal',
      active: !!res.type.active,
    };
    success.value = `Тип «${t.type_id}» сохранён: ${edit.active ? 'активен' : 'неактивен'}, scoring_mode = ${edit.scoring_mode}`;
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    saving.value = null;
  }
}
</script>

<template>
  <div class="container page">
    <h1>Администрирование типов игр</h1>

    <template v-if="!authState.loaded || loading">
      <div class="muted">Загрузка…</div>
    </template>

    <template v-else-if="!authState.me?.authenticated">
      <p class="muted">Раздел доступен только администраторам платформы.</p>
      <div style="max-width: 520px">
        <LoginPanel title="Вход администратора" />
      </div>
    </template>

    <template v-else-if="!authState.me?.is_admin">
      <div class="alert warning">
        Требуются права администратора (членство в группе «{{ authState.me.admin_group || 'admin' }}»).
      </div>
    </template>

    <template v-else>
      <p class="muted">
        Типы игр встраиваются в сборку backend и frontend. Здесь тип регистрируется в базе, включается/отключается и получает
        режим оценивания (universal/custom). Удаление типов не поддерживается; при несовместимом состоянии после обновления
        логики состояние игры не затирается — игра показывает диагностику и допускает ручное восстановление.
      </p>
      <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>
      <div v-if="success" class="alert success" style="margin-bottom: 12px">{{ success }}</div>

      <div class="card">
        <div class="section-title">
          <h2 style="margin: 0">Установленные типы игр</h2>
          <button class="btn small" :disabled="loading" @click="load">Обновить</button>
        </div>
        <div v-if="types.length === 0" class="empty">В сборке нет установленных типов игр.</div>
        <div v-else class="table-wrap">
          <table class="table">
            <thead>
              <tr>
                <th>Тип</th>
                <th>Статус</th>
                <th>Версия</th>
                <th>scoring_mode</th>
                <th>Активен</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="t in types" :key="t.type_id">
                <td>
                  <strong>{{ t.name || t.type_id }}</strong>
                  <div class="muted small mono">{{ t.type_id }}</div>
                  <div v-if="t.description" class="muted small" style="max-width: 420px">{{ t.description }}</div>
                </td>
                <td>
                  <span class="badge" :class="t.installed ? 'success' : 'danger'">{{ t.installed ? 'в сборке' : 'нет в сборке' }}</span>
                  <div style="margin-top: 4px">
                    <span class="badge" :class="t.registered ? 'accent' : ''">{{ t.registered ? 'зарегистрирован' : 'не зарегистрирован' }}</span>
                  </div>
                </td>
                <td class="mono">{{ t.version || t.db_version || '—' }}</td>
                <td>
                  <select v-if="t.installed && edits[t.type_id]" v-model="edits[t.type_id].scoring_mode" style="min-width: 130px">
                    <option value="universal">universal</option>
                    <option value="custom">custom</option>
                  </select>
                  <span v-else>{{ t.scoring_mode }}</span>
                </td>
                <td>
                  <label v-if="t.installed && edits[t.type_id]" class="checkbox">
                    <input v-model="edits[t.type_id].active" type="checkbox" />
                    {{ edits[t.type_id].active ? 'да' : 'нет' }}
                  </label>
                  <span v-else>{{ t.active ? 'да' : 'нет' }}</span>
                </td>
                <td style="text-align: right">
                  <button
                    v-if="t.installed && edits[t.type_id]"
                    class="btn small primary"
                    :disabled="saving === t.type_id"
                    @click="save(t)"
                  >
                    {{ saving === t.type_id ? '…' : t.registered ? 'Сохранить' : 'Зарегистрировать' }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </template>
  </div>
</template>
