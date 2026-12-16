import { createRouter, createWebHistory } from 'vue-router';
import GamesListPage from '@/pages/GamesListPage.vue';
import CompletedGamesPage from '@/pages/CompletedGamesPage.vue';
import CreateGamePage from '@/pages/CreateGamePage.vue';
import ClassPage from '@/pages/ClassPage.vue';
import PresenterPage from '@/pages/PresenterPage.vue';
import AdminPage from '@/pages/AdminPage.vue';

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'games', component: GamesListPage },
    { path: '/completed', name: 'completed', component: CompletedGamesPage },
    { path: '/create', name: 'create', component: CreateGamePage },
    { path: '/game/:id/class', name: 'class', component: ClassPage, meta: { plain: true } },
    { path: '/game/:id/host', name: 'presenter', component: PresenterPage },
    { path: '/admin', name: 'admin', component: AdminPage },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
  scrollBehavior() {
    return { top: 0 };
  },
});
