import { createApp } from 'vue';
import 'katex/dist/katex.min.css';
import '@/shared/styles/main.css';
import App from '@/app/App.vue';
import { router } from '@/app/router';
import { initTheme } from '@/core/theme';

initTheme();

createApp(App).use(router).mount('#app');
