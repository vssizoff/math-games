#!/usr/bin/env node
// Generates frontend/src/generated/game-types.ts from game-types/*/manifest.json.
// Validates manifests and existence of declared Lua/Vue files, mirroring the Go validator.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(__dirname, '..');
const typesDir = path.join(root, 'game-types');
const outFile = path.join(root, 'frontend', 'src', 'generated', 'game-types.ts');

const DEFAULT_TABS = ['game', 'scoring', 'history', 'presenters', 'settings', 'state'];
const ID_RE = /^[a-z0-9][a-z0-9-]{1,62}$/;

function fail(msg) {
  console.error('gen-frontend-registry: ' + msg);
  process.exit(1);
}

function checkRelPath(field, p, ext) {
  if (typeof p !== 'string' || p === '') fail(`${field} is required`);
  if (p.startsWith('/') || p.includes('\\')) fail(`${field} must be a relative forward-slash path`);
  const clean = path.posix.normalize(p);
  if (clean !== p || clean === '.' || clean.startsWith('../') || clean.includes('/../')) {
    fail(`${field} ${p} must be a clean relative path`);
  }
  if (!p.endsWith(ext)) fail(`${field} ${p} must end with ${ext}`);
}

function checkFile(dir, rel, label) {
  const abs = path.join(dir, rel);
  if (!fs.existsSync(abs) || !fs.statSync(abs).isFile()) fail(`${label}: file "${rel}" does not exist`);
  return abs;
}

function validateManifest(dir, dirName) {
  const manifestPath = path.join(dir, 'manifest.json');
  if (!fs.existsSync(manifestPath)) fail(`${dirName}: manifest.json not found`);
  let m;
  try {
    m = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
  } catch (e) {
    fail(`${dirName}: invalid manifest JSON: ${e.message}`);
  }
  const allowedTop = new Set(['id', 'name', 'version', 'description', 'logic', 'frontend', 'scoring']);
  for (const k of Object.keys(m)) if (!allowedTop.has(k)) fail(`${dirName}: unknown manifest field "${k}"`);
  if (!m.id || !ID_RE.test(m.id)) fail(`${dirName}: invalid id`);
  if (m.id !== dirName) fail(`directory ${dirName} does not match manifest id ${m.id}`);
  if (!m.name || !m.name.trim()) fail(`${dirName}: name is required`);
  if (!m.version || !m.version.trim()) fail(`${dirName}: version is required`);
  if (!m.logic || m.logic.runtime !== 'lua-5.1') fail(`${dirName}: logic.runtime must be "lua-5.1"`);
  checkRelPath(`${dirName}: logic.entrypoint`, m.logic.entrypoint, '.lua');
  if (!m.logic.entrypoint.startsWith('logic/')) fail(`${dirName}: logic.entrypoint must be inside logic/`);
  checkFile(dir, m.logic.entrypoint, `${dirName}: logic.entrypoint`);

  if (!m.frontend) fail(`${dirName}: frontend is required`);
  for (const f of ['class', 'presenter', 'settings']) {
    checkRelPath(`${dirName}: frontend.${f}`, m.frontend[f], '.vue');
    checkFile(dir, m.frontend[f], `${dirName}: frontend.${f}`);
  }
  const tabs = Array.isArray(m.frontend.tabs) ? m.frontend.tabs : [];
  const seen = new Set();
  const resolvedTabs = tabs.map((t, i) => {
    const prefix = `${dirName}: frontend.tabs[${i}]`;
    if (!t || !ID_RE.test(t.id || '')) fail(`${prefix}.id is invalid`);
    if (seen.has(t.id)) fail(`${prefix}.id is duplicated`);
    seen.add(t.id);
    if (!t.title || !String(t.title).trim()) fail(`${prefix}.title is required`);
    if (t.placement === 'append') {
      if (DEFAULT_TABS.includes(t.id)) fail(`${prefix}.id collides with a default tab`);
      if (t.target) fail(`${prefix}.target is only allowed for replace-default/remove-default`);
      checkRelPath(`${prefix}.component`, t.component, '.vue');
      checkFile(dir, t.component, `${prefix}.component`);
      return { id: t.id, title: t.title, placement: 'append', target: '', component: t.component };
    }
    if (t.placement === 'replace-default' || t.placement === 'remove-default') {
      if (!DEFAULT_TABS.includes(t.target)) fail(`${prefix}.target must be a default tab id`);
      if (t.id !== t.target) fail(`${prefix}.id must equal target for ${t.placement}`);
      if (t.placement === 'replace-default') {
        checkRelPath(`${prefix}.component`, t.component, '.vue');
        checkFile(dir, t.component, `${prefix}.component`);
        return { id: t.id, title: t.title, placement: t.placement, target: t.target, component: t.component };
      }
      if (t.component) fail(`${prefix}.component must be empty for remove-default`);
      return { id: t.id, title: t.title, placement: t.placement, target: t.target, component: '' };
    }
    fail(`${prefix}.placement is invalid`);
    return null;
  });

  const scoring = m.scoring || {};
  if (scoring.interface !== 'universal' && scoring.interface !== 'custom') {
    fail(`${dirName}: scoring.interface must be "universal" or "custom"`);
  }
  const quickScores = Array.isArray(scoring.quickScores) ? scoring.quickScores : [];
  for (const s of quickScores) {
    if (typeof s !== 'number' || !Number.isFinite(s)) fail(`${dirName}: scoring.quickScores must be finite numbers`);
  }
  const allowFailed = scoring.allowFailed === undefined ? true : !!scoring.allowFailed;
  let defaultTeamCount = scoring.defaultTeamCount === undefined ? 4 : scoring.defaultTeamCount;
  if (!Number.isInteger(defaultTeamCount) || defaultTeamCount < 1 || defaultTeamCount > 100) {
    fail(`${dirName}: scoring.defaultTeamCount must be 1..100`);
  }
  return {
    id: m.id,
    name: m.name,
    version: m.version,
    description: m.description || '',
    entrypoint: m.logic.entrypoint,
    frontend: m.frontend,
    tabs: resolvedTabs,
    scoringInterface: scoring.interface,
    quickScores,
    allowFailed,
    defaultTeamCount,
  };
}

if (!fs.existsSync(typesDir)) fail(`game-types directory not found: ${typesDir}`);
const dirs = fs.readdirSync(typesDir, { withFileTypes: true }).filter((e) => e.isDirectory()).map((e) => e.name).sort();
if (dirs.length === 0) fail('no game types found in game-types/');

const types = [];
const seenIds = new Set();
for (const d of dirs) {
  const m = validateManifest(path.join(typesDir, d), d);
  if (seenIds.has(m.id)) fail(`duplicate game type id ${m.id}`);
  seenIds.add(m.id);
  types.push(m);
}

const relFromGenerated = (absPath) => {
  let rel = path.relative(path.dirname(outFile), absPath).split(path.sep).join('/');
  if (!rel.startsWith('.')) rel = './' + rel;
  return rel;
};

const imports = [];
const entries = [];
types.forEach((t, ti) => {
  const dir = path.join(typesDir, t.id);
  const c = (name, rel) => `Type${ti}${name}`;
  imports.push(`import ${c('Class', '')} from '${relFromGenerated(path.join(dir, t.frontend.class))}';`);
  imports.push(`import ${c('Presenter', '')} from '${relFromGenerated(path.join(dir, t.frontend.presenter))}';`);
  imports.push(`import ${c('Settings', '')} from '${relFromGenerated(path.join(dir, t.frontend.settings))}';`);
  t.tabs.forEach((tab, i) => {
    if (tab.component) {
      imports.push(`import ${c('Tab' + i, '')} from '${relFromGenerated(path.join(dir, tab.component))}';`);
      tab.importName = c('Tab' + i, '');
    }
  });
  const tabsSrc = t.tabs.map((tab) => {
    const comp = tab.component ? tab.importName : 'undefined';
    return `      { id: ${JSON.stringify(tab.id)}, title: ${JSON.stringify(tab.title)}, placement: ${JSON.stringify(tab.placement)}, target: ${JSON.stringify(tab.target)}, component: ${comp} },`;
  }).join('\n');
  entries.push(`  ${JSON.stringify(t.id)}: {
    id: ${JSON.stringify(t.id)},
    name: ${JSON.stringify(t.name)},
    version: ${JSON.stringify(t.version)},
    description: ${JSON.stringify(t.description)},
    scoringInterface: ${JSON.stringify(t.scoringInterface)},
    quickScores: ${JSON.stringify(t.quickScores)},
    allowFailed: ${JSON.stringify(t.allowFailed)},
    defaultTeamCount: ${t.defaultTeamCount},
    Class: Type${ti}Class,
    Presenter: Type${ti}Presenter,
    Settings: Type${ti}Settings,
    tabs: [
${tabsSrc}
    ],
  },`);
});

const out = `// Code generated by scripts/gen-frontend-registry.mjs. DO NOT EDIT.
import type { GameTypeRegistry } from '../core/game-types/types';
${imports.join('\n')}

export const gameTypes: GameTypeRegistry = {
${entries.join('\n')}
};
`;
fs.mkdirSync(path.dirname(outFile), { recursive: true });
fs.writeFileSync(outFile, out, 'utf8');
console.log(`gen-frontend-registry: generated registry for ${types.length} type(s): ${types.map((t) => t.id).join(', ')}`);
