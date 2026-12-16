<script setup lang="ts">
import { onMounted } from 'vue';
import { RouterLink, useRouter } from 'vue-router';
import { authState, loadMe, logout } from '@/core/auth/auth';
import LoginPanel from './LoginPanel.vue';
import ThemeToggle from './ThemeToggle.vue';

const router = useRouter();

onMounted(() => {
  void loadMe();
});

async function doLogout() {
  await logout();
  await router.push('/');
}
</script>

<template>
  <header class="app-header">
    <div class="container inner">
      <RouterLink class="brand" to="/">∑ Математические игры</RouterLink>
      <nav class="nav">
        <RouterLink to="/" exact-active-class="router-link-exact-active">Игры</RouterLink>
        <RouterLink to="/completed">Завершённые</RouterLink>
        <RouterLink to="/create">Создать игру</RouterLink>
        <RouterLink v-if="authState.me?.is_admin" to="/admin">Администрирование</RouterLink>
      </nav>
      <div class="user-box">
        <ThemeToggle />
        <template v-if="authState.me?.authenticated && authState.me.user">
          <span class="small">
            <strong>{{ authState.me.user.display_name || authState.me.user.username }}</strong>
            <span v-if="authState.me.is_admin" class="badge accent" style="margin-left: 6px">админ</span>
          </span>
          <button class="btn small" @click="doLogout">Выйти</button>
        </template>
        <LoginPanel v-else compact />
      </div>
    </div>
  </header>
  <main>
    <slot />
  </main>
</template>
