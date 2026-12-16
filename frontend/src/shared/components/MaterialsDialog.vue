<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { api, errorMessage, type MaterialDTO } from '@/core/api';
import { renderMarkdownWithMath } from '@/core/utils/markdown';
import ConfirmDialog from './ConfirmDialog.vue';

const props = defineProps<{
  open: boolean;
  gameId: string;
  targetType: 'game' | 'group' | 'task';
  targetId?: string | null;
  title?: string;
}>();
const emit = defineEmits<{ (e: 'close'): void }>();

const materials = ref<MaterialDTO[]>([]);
const loading = ref(false);
const error = ref('');
const newBody = ref('');
const creating = ref(false);
const editingId = ref<string | null>(null);
const editingBody = ref('');
const savingId = ref<string | null>(null);
const deletingId = ref<string | null>(null);
const uploadingId = ref<string | null>(null);
const confirmDeleteMaterial = ref<MaterialDTO | null>(null);

const heading = computed(() => props.title || 'Материалы');

async function load() {
  if (!props.open) return;
  loading.value = true;
  error.value = '';
  try {
    const res = await api.listMaterials(props.gameId, props.targetType, props.targetId || null);
    materials.value = res.materials;
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

watch(
  () => [props.open, props.gameId, props.targetType, props.targetId] as const,
  () => {
    if (props.open) {
      editingId.value = null;
      newBody.value = '';
      void load();
    }
  },
  { immediate: true },
);

async function createMaterial() {
  if (!newBody.value.trim()) {
    error.value = 'Введите текст материала (Markdown или LaTeX)';
    return;
  }
  creating.value = true;
  error.value = '';
  try {
    await api.createMaterial(props.gameId, {
      target_type: props.targetType,
      target_id: props.targetId || null,
      body: newBody.value,
    });
    newBody.value = '';
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    creating.value = false;
  }
}

function startEdit(m: MaterialDTO) {
  editingId.value = m.id;
  editingBody.value = m.body;
}

async function saveEdit(id: string) {
  savingId.value = id;
  error.value = '';
  try {
    await api.updateMaterial(props.gameId, id, editingBody.value);
    editingId.value = null;
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    savingId.value = null;
  }
}

async function doDeleteMaterial() {
  const m = confirmDeleteMaterial.value;
  if (!m) return;
  deletingId.value = m.id;
  error.value = '';
  try {
    await api.deleteMaterial(props.gameId, m.id);
    confirmDeleteMaterial.value = null;
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    deletingId.value = null;
  }
}

async function onFilesChosen(materialId: string, ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  if (files.length === 0) return;
  uploadingId.value = materialId;
  error.value = '';
  try {
    await api.uploadFiles(props.gameId, materialId, files);
    input.value = '';
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    uploadingId.value = null;
  }
}

async function removeFile(materialId: string, fileId: string) {
  error.value = '';
  try {
    await api.deleteFile(props.gameId, fileId);
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  }
}

function render(body: string): string {
  try {
    return renderMarkdownWithMath(body);
  } catch {
    return '';
  }
}
</script>

<template>
  <div v-if="open" class="modal-backdrop nested" @click.self="emit('close')">
    <div class="modal wide" role="dialog" aria-modal="true">
      <div class="modal-header">
        <div>
          <h2>{{ heading }}</h2>
          <div class="muted small">Материалы видны только ведущим и не передаются в class API/WebSocket.</div>
        </div>
        <button class="btn small ghost" @click="emit('close')">✕</button>
      </div>

      <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>

      <div class="stack">
        <div v-if="loading" class="muted">Загрузка материалов…</div>
        <div v-else-if="materials.length === 0" class="empty">Материалов для этой цели пока нет.</div>

        <div v-for="m in materials" :key="m.id" class="material-card">
          <template v-if="editingId === m.id">
            <label class="field">
              Текст материала (Markdown + LaTeX)
              <textarea v-model="editingBody" rows="8"></textarea>
            </label>
            <div class="row" style="margin-top: 8px">
              <button class="btn primary small" :disabled="savingId === m.id" @click="saveEdit(m.id)">
                {{ savingId === m.id ? 'Сохранение…' : 'Сохранить' }}
              </button>
              <button class="btn small" @click="editingId = null">Отмена</button>
            </div>
          </template>
          <template v-else>
            <div class="material-view markdown-body" v-html="render(m.body || '*Текст не заполнен*')"></div>
            <div class="row between" style="margin-top: 8px">
              <span class="muted small">
                {{ m.created_by?.display_name || m.created_by?.username || '—' }} ·
                {{ new Date(m.updated_at).toLocaleString('ru-RU') }}
              </span>
              <div class="row" style="gap: 6px">
                <button class="btn small" @click="startEdit(m)">Редактировать</button>
                <button class="btn small danger" @click="confirmDeleteMaterial = m">Удалить</button>
              </div>
            </div>

            <div style="margin-top: 10px">
              <div class="row between" style="margin-bottom: 6px">
                <strong class="small">Изображения ({{ m.files?.length || 0 }})</strong>
                <label class="btn small" :class="{ disabled: uploadingId === m.id }">
                  {{ uploadingId === m.id ? 'Загрузка…' : 'Добавить изображения' }}
                  <input
                    type="file"
                    accept="image/png,image/jpeg,image/webp"
                    multiple
                    style="display: none"
                    :disabled="uploadingId === m.id"
                    @change="onFilesChosen(m.id, $event)"
                  />
                </label>
              </div>
              <div v-if="m.files && m.files.length > 0" class="materials-grid">
                <div v-for="f in m.files" :key="f.id" class="material-image">
                  <img :src="f.url" :alt="f.original_name" loading="lazy" />
                  <div class="caption">
                    <span class="break" :title="f.original_name">{{ f.original_name }}</span>
                    <button class="btn small ghost" title="Удалить изображение" @click="removeFile(m.id, f.id)">✕</button>
                  </div>
                </div>
              </div>
              <div v-else class="muted small">Изображения не загружены. Поддерживаются PNG, JPEG, WebP.</div>
            </div>
          </template>
        </div>

        <div class="material-card" style="background: var(--surface)">
          <h3>Новый материал</h3>
          <label class="field">
            Текст (Markdown, формулы LaTeX: $...$, $$...$$, \(...\), \[...\])
            <textarea v-model="newBody" rows="5" placeholder="Например: **Задача 1.** Найдите $x$ из уравнения $x^2 = 4$."></textarea>
          </label>
          <div class="row" style="margin-top: 8px">
            <button class="btn primary" :disabled="creating" @click="createMaterial">
              {{ creating ? 'Создание…' : 'Добавить материал' }}
            </button>
            <span class="muted small">После создания можно загрузить изображения.</span>
          </div>
        </div>
      </div>

      <div class="modal-footer">
        <button class="btn" @click="emit('close')">Закрыть</button>
      </div>
    </div>

    <ConfirmDialog
      :open="!!confirmDeleteMaterial"
      title="Удалить материал?"
      message="Материал и все его изображения будут удалены без возможности восстановления."
      confirm-label="Удалить"
      danger
      :busy="!!deletingId"
      @confirm="doDeleteMaterial"
      @cancel="confirmDeleteMaterial = null"
    />
  </div>
</template>
