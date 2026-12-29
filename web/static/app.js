// HomeFS web frontend entry point.

import { t, lang, applyI18n } from './i18n.js';
import * as api from './api.js';
import {
  h, icon, hydrateIcons, formatSize, formatDate, formatDateLong, collator, joinPath, parentPath, isInside,
  displayPath, fileKind, previewKind, debounce, sleep, nameProblem,
} from './util.js';
import {
  showDialog, promptDialog, confirmDialog, conflictDialog, toast,
} from './ui.js';
import { UploadQueue } from './uploads.js';

const SORT_STORAGE_KEY = 'homefs.sort';
const TEXT_PREVIEW_LIMIT = 512 * 1024;

const state = {
  user: null, // {username, readOnly, maxUploadSize}
  // Name of the user whose files the UI state below belongs to. It survives
  // an expired session, so that signing in again as the same user keeps the
  // current folder, but signing in as someone else starts afresh.
  owner: null,
  path: '', // current directory
  entries: [],
  loaded: false,
  error: null,
  search: null, // {query, base, entries, truncated}
  selected: new Set(), // selected entry paths
  anchor: null, // last toggled path, for shift-click range selection
  sort: loadSort(),
  listSeq: 0,
  searchSeq: 0,
  busy: 0,
};

const el = {};

function byId(id) {
  return document.getElementById(id);
}

function cacheElements() {
  for (const [key, id] of Object.entries({
    boot: 'boot',
    loginView: 'login-view',
    loginForm: 'login-form',
    loginUser: 'login-username',
    loginPass: 'login-password',
    loginError: 'login-error',
    loginSubmit: 'login-submit',
    mainView: 'main-view',
    brandLink: 'brand-link',
    breadcrumbs: 'breadcrumbs',
    searchForm: 'search-form',
    searchInput: 'search-input',
    usage: 'usage',
    usageBar: 'usage-bar',
    usageText: 'usage-text',
    userName: 'user-name',
    logoutBtn: 'logout-btn',
    uploadFilesBtn: 'upload-files-btn',
    uploadFolderBtn: 'upload-folder-btn',
    mkdirBtn: 'mkdir-btn',
    refreshBtn: 'refresh-btn',
    fileInput: 'file-input',
    folderInput: 'folder-input',
    selectionBar: 'selection-bar',
    selectionCount: 'selection-count',
    selDownload: 'sel-download',
    selRename: 'sel-rename',
    selMove: 'sel-move',
    selDelete: 'sel-delete',
    selClear: 'sel-clear',
    searchBanner: 'search-banner',
    searchInfo: 'search-info',
    searchClear: 'search-clear',
    listSection: 'list-section',
    table: 'file-table',
    tbody: 'file-tbody',
    selectAll: 'select-all',
    listStatus: 'list-status',
    dropOverlay: 'drop-overlay',
    dropText: 'drop-text',
  })) {
    el[key] = byId(id);
  }
}

// ---------------------------------------------------------------------------
// Helpers

const canWrite = () => Boolean(state.user && !state.user.readOnly);

function loadSort() {
  try {
    const saved = JSON.parse(localStorage.getItem(SORT_STORAGE_KEY) || 'null');
    if (saved && ['name', 'size', 'date'].includes(saved.key) && ['asc', 'desc'].includes(saved.dir)) return saved;
  } catch {
    // Ignore unavailable or corrupt storage.
  }
  return { key: 'name', dir: 'asc' };
}

function saveSort() {
  try {
    localStorage.setItem(SORT_STORAGE_KEY, JSON.stringify(state.sort));
  } catch {
    // Storage may be disabled; sorting still works for this session.
  }
}

/** Localized, user-facing message for an API error. */
function errorMessage(err) {
  if (!(err instanceof api.APIError)) return t('errUnexpected');
  switch (err.status) {
    case 0: return t('errNetwork');
    case 400: return err.message ? t('errBadRequestDetail', err.message) : t('errBadRequest');
    case 401: return t('errUnauthorized');
    case 403: return t('errForbidden');
    case 404: return t('errNotFound');
    case 409: return t('errExists');
    case 413: return t('errTooLarge');
    case 429: return t('errTooMany');
    case 501: return t('errUnsupported');
    case 507: return t('errNoSpace');
    default: return err.status >= 500 ? t('errServer') : err.message || t('errUnexpected');
  }
}

function reportError(err, prefix) {
  if (err instanceof api.APIError && err.status === 401) return; // login screen is shown
  const message = errorMessage(err);
  toast(prefix ? `${prefix}: ${message}` : message, 'error');
}

function hashToPath() {
  const raw = location.hash.replace(/^#\/?/, '');
  return raw.split('/').filter(Boolean).map((segment) => {
    try {
      return decodeURIComponent(segment);
    } catch {
      return segment;
    }
  }).join('/');
}

function pathToHash(p) {
  return `#/${p.split('/').filter(Boolean).map(encodeURIComponent).join('/')}`;
}

/** Navigates to directory p (history entry via location.hash). */
function go(p) {
  clearSearch(false);
  if (hashToPath() === p) {
    loadDir(p);
  } else {
    location.hash = pathToHash(p);
  }
}

function setBusy(delta) {
  state.busy = Math.max(0, state.busy + delta);
  el.listSection.setAttribute('aria-busy', String(state.busy > 0));
}

function sortEntries(list) {
  const { key, dir } = state.sort;
  const factor = dir === 'asc' ? 1 : -1;
  return [...list].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    let c = 0;
    if (key === 'size') c = a.size - b.size;
    else if (key === 'date') c = Date.parse(a.modTime) - Date.parse(b.modTime);
    if (!c) c = collator.compare(a.name, b.name);
    return (c || 0) * factor;
  });
}

function visibleEntries() {
  return sortEntries(state.search ? state.search.entries : state.entries);
}

function selectedEntries() {
  return visibleEntries().filter((e) => state.selected.has(e.path));
}

function triggerDownload(entry) {
  const a = h('a', { href: api.downloadURL(entry.path), download: '', class: 'visually-hidden' });
  document.body.append(a);
  a.click();
  a.remove();
}

// ---------------------------------------------------------------------------
// Authentication

function showLogin(message) {
  state.user = null;
  el.boot.hidden = true;
  el.mainView.hidden = true;
  el.loginView.hidden = false;
  document.title = `${t('login')} – HomeFS`;
  el.loginError.hidden = !message;
  el.loginError.textContent = message || '';
  el.loginSubmit.disabled = false;
  for (const dlg of document.querySelectorAll('dialog[open]')) dlg.close();
  (el.loginUser.value ? el.loginPass : el.loginUser).focus();
}

async function handleLogin(ev) {
  ev.preventDefault();
  const username = el.loginUser.value.trim();
  const password = el.loginPass.value;
  if (!username || !password) {
    el.loginError.textContent = t('errLoginEmpty');
    el.loginError.hidden = false;
    (username ? el.loginPass : el.loginUser).focus();
    return;
  }
  el.loginSubmit.disabled = true;
  el.loginError.hidden = true;
  try {
    await api.login(username, password);
    el.loginPass.value = '';
    const me = await api.me();
    onLoggedIn(me);
  } catch (err) {
    let message;
    if (err instanceof api.APIError && err.status === 401) message = t('errLoginFailed');
    else if (err instanceof api.APIError && err.status === 429) message = t('errTooMany');
    else message = errorMessage(err);
    el.loginError.textContent = message;
    el.loginError.hidden = false;
    el.loginPass.select();
    el.loginPass.focus();
  } finally {
    el.loginSubmit.disabled = false;
  }
}

function onLoggedIn(me) {
  state.user = {
    username: String(me?.username ?? ''),
    readOnly: Boolean(me?.readOnly),
    maxUploadSize: Math.max(0, Number(me?.maxUploadSize) || 0),
  };
  // Each user has their own files: never show (or keep uploading) what
  // belonged to the previous user.
  if (state.owner !== null && state.owner !== state.user.username) resetUserState();
  state.owner = state.user.username;
  document.body.classList.toggle('read-only', state.user.readOnly);
  el.userName.textContent = state.user.username;
  el.userName.title = state.user.readOnly ? t('readOnlyUser') : '';
  el.userName.classList.toggle('is-read-only', state.user.readOnly);
  el.boot.hidden = true;
  el.loginView.hidden = true;
  el.mainView.hidden = false;
  loadDir(hashToPath());
  loadUsage();
  // Uploads queued before the session expired continue for the same user.
  uploads.pump();
}

async function handleLogout() {
  if (uploads.busy) {
    const ok = await confirmDialog({
      title: t('logout'), message: t('logoutUploading'), confirmLabel: t('logout'), danger: true,
    });
    if (!ok) return;
    uploads.cancelAll();
  }
  try {
    await api.logout();
  } catch {
    // The session is dropped client-side either way.
  }
  resetUserState();
  state.owner = null;
  showLogin();
}

/**
 * Forgets everything that belongs to the signed-in user's files: listing,
 * search, selection, current folder, usage and the upload queue. Pending
 * list and search responses are discarded.
 */
function resetUserState() {
  uploads.reset();
  state.listSeq++;
  state.searchSeq++;
  searchDebounced.cancel();
  state.path = '';
  state.entries = [];
  state.loaded = false;
  state.error = null;
  state.search = null;
  state.selected.clear();
  state.anchor = null;
  el.searchInput.value = '';
  el.tbody.replaceChildren();
  el.usage.hidden = true;
  // Drop the folder from the URL without triggering a hashchange.
  if (location.hash) history.replaceState(null, '', location.pathname + location.search);
}

// ---------------------------------------------------------------------------
// Directory listing and search

async function loadDir(p, { keepSelection = false } = {}) {
  const seq = ++state.listSeq;
  setBusy(1);
  try {
    const res = await api.list(p);
    if (seq !== state.listSeq) return;
    state.path = String(res?.path ?? p).replace(/^\/+|\/+$/g, '');
    state.entries = Array.isArray(res?.entries) ? res.entries : [];
    state.error = null;
    if (keepSelection) {
      const existing = new Set(state.entries.map((e) => e.path));
      for (const path of state.selected) if (!existing.has(path)) state.selected.delete(path);
    } else {
      state.selected.clear();
      state.anchor = null;
    }
  } catch (err) {
    if (seq !== state.listSeq) return;
    if (err instanceof api.APIError && err.status === 401) return;
    state.path = p;
    state.entries = [];
    state.error = err;
    state.selected.clear();
  } finally {
    setBusy(-1);
  }
  state.loaded = true;
  render();
}

function refresh() {
  if (state.search) return runSearch(state.search.query, { keepSelection: true });
  return loadDir(state.path, { keepSelection: true });
}

const scheduleRefresh = debounce(() => {
  if (state.user) refresh();
}, 400);

async function runSearch(query, { keepSelection = false } = {}) {
  const q = query.trim();
  if (!q) return;
  const seq = ++state.searchSeq;
  const base = state.search ? state.search.base : state.path;
  setBusy(1);
  try {
    const res = await api.search(base, q);
    if (seq !== state.searchSeq) return;
    state.search = {
      query: q, base, entries: Array.isArray(res?.entries) ? res.entries : [], truncated: Boolean(res?.truncated),
    };
    if (!keepSelection) {
      state.selected.clear();
      state.anchor = null;
    }
    render();
  } catch (err) {
    if (seq === state.searchSeq) reportError(err);
  } finally {
    setBusy(-1);
  }
}

const searchDebounced = debounce((q) => runSearch(q), 300);

function clearSearch(rerender = true) {
  state.searchSeq++;
  searchDebounced.cancel();
  el.searchInput.value = '';
  if (!state.search) return;
  state.search = null;
  state.selected.clear();
  state.anchor = null;
  if (rerender) render();
}

async function loadUsage() {
  try {
    const u = await api.usage();
    if (!u || !(u.total > 0)) {
      el.usage.hidden = true;
      return;
    }
    el.usage.hidden = false;
    el.usageBar.max = u.total;
    el.usageBar.value = Math.min(u.used, u.total);
    el.usageText.textContent = t('usageText', formatSize(u.used), formatSize(u.total));
    el.usage.title = t('usageFree', formatSize(u.free));
    el.usage.classList.toggle('warn', u.used / u.total > 0.9);
  } catch {
    el.usage.hidden = true; // 501 on unsupported platforms, or any other failure
  }
}

// ---------------------------------------------------------------------------
// Rendering

function render() {
  renderBreadcrumbs();
  renderSearchBanner();
  renderList();
  const name = state.path ? state.path.slice(state.path.lastIndexOf('/') + 1) : t('home');
  document.title = state.search ? `${t('searchTitle', state.search.query)} – HomeFS` : `${name} – HomeFS`;
}

function renderBreadcrumbs() {
  const parts = state.path ? state.path.split('/') : [];
  const crumbs = [{ path: '', label: t('home'), home: true }];
  parts.forEach((name, i) => crumbs.push({ path: parts.slice(0, i + 1).join('/'), label: name }));
  const ol = h('ol', {}, crumbs.map((c, i) => {
    const content = [c.home ? icon('home') : null, h('span', { class: 'crumb-label' }, c.label)];
    const last = i === crumbs.length - 1;
    if (last && !state.search) {
      return h('li', {}, h('span', { class: 'crumb current', 'aria-current': 'page' }, content));
    }
    return h('li', {}, h('a', {
      class: 'crumb',
      href: pathToHash(c.path),
      onclick: (ev) => {
        ev.preventDefault();
        go(c.path);
      },
    }, content));
  }));
  el.breadcrumbs.replaceChildren(ol);
  el.breadcrumbs.scrollLeft = el.breadcrumbs.scrollWidth;
}

function renderSearchBanner() {
  el.searchBanner.hidden = !state.search;
  if (!state.search) return;
  const {
    query, base, entries, truncated,
  } = state.search;
  const key = truncated ? 'searchInfoLimited' : 'searchInfo';
  el.searchInfo.textContent = t(key, entries.length, query, displayPath(base));
}

function renderList() {
  const list = visibleEntries();
  el.tbody.replaceChildren(...list.map(renderRow));
  el.table.classList.toggle('searching', Boolean(state.search));
  el.table.hidden = list.length === 0;
  renderStatus(list.length);
  renderSortHeaders();
  updateSelectionUI();
}

function renderStatus(count) {
  const box = el.listStatus;
  box.replaceChildren();
  box.hidden = true;
  if (state.error && !state.search) {
    box.hidden = false;
    box.append(
      icon('alert', 'status-icon'),
      h('p', { class: 'status-title' }, errorMessage(state.error)),
      h('div', { class: 'status-actions' },
        h('button', { type: 'button', class: 'btn', onclick: () => refresh() }, icon('refresh'), t('retry')),
        state.path ? h('button', { type: 'button', class: 'btn ghost', onclick: () => go('') }, icon('home'), t('goHome')) : null),
    );
  } else if (count === 0 && state.loaded) {
    box.hidden = false;
    if (state.search) {
      box.append(icon('search', 'status-icon'), h('p', { class: 'status-title' }, t('noResults')));
    } else {
      box.append(
        icon('folder', 'status-icon'),
        h('p', { class: 'status-title' }, t('emptyFolder')),
        canWrite() ? h('p', { class: 'status-hint' }, t('emptyFolderHint')) : null,
      );
    }
  }
}

function renderSortHeaders() {
  for (const th of el.table.querySelectorAll('th[data-sort-col]')) {
    const key = th.dataset.sortCol;
    const active = key === state.sort.key;
    th.setAttribute('aria-sort', active ? (state.sort.dir === 'asc' ? 'ascending' : 'descending') : 'none');
    const ind = th.querySelector('.sort-ind');
    ind.textContent = active ? (state.sort.dir === 'asc' ? '▲' : '▼') : '';
  }
}

function renderRow(entry) {
  const kind = fileKind(entry.name, entry.isDir);
  const sizeText = entry.isDir ? '—' : formatSize(entry.size);
  const dateText = formatDate(entry.modTime);
  const meta = [entry.isDir ? null : sizeText, dateText].filter(Boolean).join(' · ');
  const location = parentPath(entry.path);

  const checkbox = h('input', {
    type: 'checkbox',
    class: 'row-check',
    'aria-label': t('selectItem', entry.name),
    onclick: (ev) => {
      ev.stopPropagation();
      toggleSelect(entry, ev.shiftKey);
    },
  });

  const nameButton = h('button', {
    type: 'button',
    class: 'name-btn',
    title: entry.name,
    onclick: (ev) => {
      ev.stopPropagation();
      openEntry(entry);
    },
  }, entry.name);

  const actions = [
    rowAction('download', t('downloadItem', entry.name), () => triggerDownload(entry)),
  ];
  if (canWrite()) {
    actions.push(
      rowAction('edit', t('renameItem', entry.name), () => renameEntry(entry)),
      rowAction('move', t('moveItem', entry.name), () => moveEntries([entry])),
      rowAction('trash', t('deleteItem', entry.name), () => deleteEntries([entry]), 'danger'),
    );
  }

  const tr = h('tr', {
    class: entry.isDir ? 'is-dir' : 'is-file',
    dataset: { path: entry.path },
    onclick: (ev) => {
      if (ev.target.closest('button, a, input')) return;
      if (ev.detail > 1) return; // double click opens instead
      toggleSelect(entry, ev.shiftKey);
    },
    ondblclick: (ev) => {
      if (ev.target.closest('button, a, input')) return;
      openEntry(entry);
    },
  },
  h('td', { class: 'col-check' }, checkbox),
  h('td', { class: 'col-icon' }, h('span', { class: `file-icon kind-${kind}` }, icon(kind))),
  h('td', { class: 'col-name' },
    nameButton,
    h('div', { class: 'row-meta' },
      state.search ? h('a', {
        class: 'row-location',
        href: pathToHash(location),
        title: t('openLocation'),
        onclick: (ev) => {
          ev.preventDefault();
          ev.stopPropagation();
          go(location);
        },
      }, displayPath(location)) : null,
      h('span', { class: 'row-meta-compact' }, meta))),
  h('td', { class: 'col-size' }, sizeText),
  h('td', { class: 'col-date', title: formatDateLong(entry.modTime) }, dateText),
  h('td', { class: 'col-actions' }, h('div', { class: 'row-actions' }, actions)));
  return tr;
}

function rowAction(iconName, label, handler, extraClass = '') {
  return h('button', {
    type: 'button',
    class: `icon-btn small ${extraClass}`.trim(),
    'aria-label': label,
    title: label,
    onclick: (ev) => {
      ev.stopPropagation();
      handler();
    },
  }, icon(iconName));
}

// ---------------------------------------------------------------------------
// Selection

function toggleSelect(entry, extend) {
  const list = visibleEntries();
  if (extend && state.anchor && state.anchor !== entry.path) {
    const a = list.findIndex((e) => e.path === state.anchor);
    const b = list.findIndex((e) => e.path === entry.path);
    if (a >= 0 && b >= 0) {
      const [from, to] = a < b ? [a, b] : [b, a];
      for (let i = from; i <= to; i++) state.selected.add(list[i].path);
      updateSelectionUI();
      return;
    }
  }
  if (state.selected.has(entry.path)) state.selected.delete(entry.path);
  else state.selected.add(entry.path);
  state.anchor = entry.path;
  updateSelectionUI();
}

function selectAll(on) {
  state.selected.clear();
  if (on) for (const e of visibleEntries()) state.selected.add(e.path);
  state.anchor = null;
  updateSelectionUI();
}

function updateSelectionUI() {
  for (const tr of el.tbody.rows) {
    const selected = state.selected.has(tr.dataset.path);
    tr.classList.toggle('selected', selected);
    const cb = tr.querySelector('.row-check');
    if (cb) cb.checked = selected;
  }
  const total = el.tbody.rows.length;
  const n = state.selected.size;
  el.selectAll.checked = n > 0 && n === total;
  el.selectAll.indeterminate = n > 0 && n < total;
  el.selectAll.disabled = total === 0;
  el.selectionBar.hidden = n === 0;
  el.selectionCount.textContent = t('selectedCount', n);
  el.selRename.hidden = n !== 1 || !canWrite();
}

// ---------------------------------------------------------------------------
// Actions

function openEntry(entry) {
  if (entry.isDir) {
    go(entry.path);
  } else if (previewKind(entry.name)) {
    openPreview(entry);
  } else {
    triggerDownload(entry);
  }
}

async function downloadEntries(entries) {
  if (entries.length > 1) toast(t('downloadingMany', entries.length));
  for (const [i, entry] of entries.entries()) {
    if (i > 0) await sleep(700); // browsers drop rapid successive downloads
    triggerDownload(entry);
  }
}

async function createFolder() {
  if (!canWrite()) return;
  const name = await promptDialog({
    title: t('newFolder'),
    label: t('folderName'),
    confirmLabel: t('create'),
    validate: (v) => (nameProblem(v, true) ? t(nameProblem(v, true)) : ''),
  });
  if (!name) return;
  const target = joinPath(state.path, name);
  try {
    await api.mkdir(target);
    toast(t('folderCreated', name), 'success');
    if (state.search) clearSearch(false);
    await loadDir(state.path);
    const first = target.split('/').slice(0, state.path ? state.path.split('/').length + 1 : 1).join('/');
    if (state.entries.some((e) => e.path === first)) {
      state.selected.add(first);
      updateSelectionUI();
    }
  } catch (err) {
    reportError(err);
  }
}

async function renameEntry(entry) {
  if (!canWrite()) return;
  const name = await promptDialog({
    title: t('renameTitle', entry.name),
    label: t('newName'),
    value: entry.name,
    confirmLabel: t('rename'),
    selectStem: !entry.isDir,
    validate: (v) => (nameProblem(v, false) ? t(nameProblem(v, false)) : ''),
  });
  if (!name || name === entry.name) return;
  const to = joinPath(parentPath(entry.path), name);
  try {
    await api.move(entry.path, to);
    toast(t('renamed', entry.name, name), 'success');
    state.selected.clear();
    if (!state.search) state.selected.add(to);
    await refresh();
  } catch (err) {
    reportError(err);
  }
}

async function moveEntries(entries) {
  if (!canWrite() || !entries.length) return;
  const dest = await pickFolder({
    title: entries.length === 1 ? t('moveTitleOne', entries[0].name) : t('moveTitleMany', entries.length),
    start: state.search ? state.search.base : state.path,
    exclude: entries.filter((e) => e.isDir).map((e) => e.path),
  });
  if (dest === null) return;
  let moved = 0;
  for (const entry of entries) {
    if (parentPath(entry.path) === dest) continue;
    try {
      await api.move(entry.path, joinPath(dest, entry.name));
      moved++;
    } catch (err) {
      reportError(err, entry.name);
    }
  }
  if (moved) toast(t('movedCount', moved, displayPath(dest)), 'success');
  state.selected.clear();
  await refresh();
}

async function deleteEntries(entries) {
  if (!canWrite() || !entries.length) return;
  const one = entries.length === 1;
  const ok = await confirmDialog({
    title: t('deleteTitle'),
    message: one ? t(entries[0].isDir ? 'deleteFolderOne' : 'deleteOne', entries[0].name) : t('deleteMany', entries.length),
    confirmLabel: t('delete'),
    danger: true,
  });
  if (!ok) return;
  try {
    await api.remove(entries.map((e) => e.path));
    toast(one ? t('deletedOne', entries[0].name) : t('deletedMany', entries.length), 'success');
  } catch (err) {
    reportError(err);
  }
  state.selected.clear();
  await refresh();
  loadUsage();
}

/** Lets the user browse to a destination folder. Resolves to its path or null. */
function pickFolder({ title, start, exclude }) {
  return new Promise((resolve) => {
    let current = start;
    let result = null;
    let seq = 0;
    const blocked = (p) => exclude.some((x) => isInside(p, x));
    const locationEl = h('div', { class: 'picker-location', 'aria-live': 'polite' });
    const upBtn = h('button', {
      type: 'button', class: 'icon-btn', 'aria-label': t('parentFolder'), title: t('parentFolder'), onclick: () => load(parentPath(current)),
    }, icon('up'));
    const homeBtn = h('button', {
      type: 'button', class: 'icon-btn', 'aria-label': t('home'), title: t('home'), onclick: () => load(''),
    }, icon('home'));
    const listEl = h('ul', { class: 'picker-list', 'aria-label': t('subfolders') });
    const confirmBtn = h('button', { type: 'submit', class: 'btn primary' }, t('moveHere'));
    const note = h('p', { class: 'field-error', role: 'alert' });

    async function load(p) {
      const my = ++seq;
      current = p;
      locationEl.textContent = displayPath(p);
      upBtn.disabled = p === '';
      const isBlocked = blocked(p);
      confirmBtn.disabled = isBlocked;
      note.textContent = isBlocked ? t('errMoveInside') : '';
      listEl.replaceChildren(h('li', { class: 'picker-empty' }, t('loading')));
      try {
        const res = await api.list(p);
        if (my !== seq) return;
        const dirs = (res?.entries || []).filter((e) => e.isDir).sort((a, b) => collator.compare(a.name, b.name));
        if (!dirs.length) {
          listEl.replaceChildren(h('li', { class: 'picker-empty' }, t('noSubfolders')));
          return;
        }
        listEl.replaceChildren(...dirs.map((d) => h('li', {}, h('button', {
          type: 'button',
          class: 'picker-item',
          disabled: blocked(d.path),
          onclick: () => load(d.path),
        }, icon('folder'), h('span', { class: 'picker-name' }, d.name), icon('chevronRight', 'picker-chevron')))));
        const firstItem = listEl.querySelector('button:not([disabled])');
        if (firstItem && dlg.contains(document.activeElement) && document.activeElement.closest('.picker-list')) firstItem.focus();
      } catch (err) {
        if (my !== seq) return;
        listEl.replaceChildren(h('li', { class: 'picker-empty error' }, errorMessage(err)));
      }
    }

    const dlg = showDialog({
      title,
      className: 'dialog-picker',
      body: [
        h('div', { class: 'picker-bar' }, homeBtn, upBtn, locationEl),
        listEl,
        note,
      ],
      actions: [
        h('button', { type: 'button', class: 'btn ghost', onclick: () => dlg.close() }, t('cancel')),
        confirmBtn,
      ],
      onSubmit: () => {
        if (blocked(current)) return;
        result = current;
        dlg.close();
      },
      onClose: () => resolve(result),
      initialFocus: confirmBtn,
    });
    load(start);
  });
}

// ---------------------------------------------------------------------------
// Preview

function openPreview(entry) {
  const items = visibleEntries().filter((e) => !e.isDir && previewKind(e.name));
  let index = Math.max(0, items.findIndex((e) => e.path === entry.path));
  let seq = 0;

  const stage = h('div', { class: 'preview-stage' });
  const counter = h('span', { class: 'preview-counter', 'aria-live': 'polite' });
  const download = h('a', {
    class: 'icon-btn', download: '', 'aria-label': t('download'), title: t('download'),
  }, icon('download'));
  const external = h('a', {
    class: 'icon-btn', target: '_blank', rel: 'noopener noreferrer', 'aria-label': t('openNewTab'), title: t('openNewTab'),
  }, icon('external'));
  const prev = h('button', {
    type: 'button', class: 'preview-nav prev', 'aria-label': t('previous'), title: t('previous'), onclick: () => show(index - 1),
  }, icon('chevronLeft'));
  const next = h('button', {
    type: 'button', class: 'preview-nav next', 'aria-label': t('next'), title: t('next'), onclick: () => show(index + 1),
  }, icon('chevronRight'));
  const titleText = h('span', { class: 'preview-title' });

  const dlg = showDialog({
    title: titleText,
    className: 'dialog-preview',
    headerExtras: [counter, external, download],
    body: [h('div', { class: 'preview-wrap' }, prev, stage, next)],
  });

  dlg.addEventListener('keydown', (ev) => {
    const tag = ev.target.tagName;
    if (tag === 'VIDEO' || tag === 'AUDIO' || tag === 'INPUT') return;
    if (ev.key === 'ArrowLeft') {
      ev.preventDefault();
      show(index - 1);
    } else if (ev.key === 'ArrowRight') {
      ev.preventDefault();
      show(index + 1);
    }
  });

  function show(i) {
    if (i < 0 || i >= items.length) return;
    index = i;
    const my = ++seq;
    const item = items[i];
    const kind = previewKind(item.name);
    const url = api.inlineURL(item.path);
    titleText.textContent = item.name;
    titleText.title = item.name;
    counter.textContent = items.length > 1 ? `${i + 1} / ${items.length}` : '';
    download.href = api.downloadURL(item.path);
    external.href = url;
    prev.disabled = i === 0;
    next.disabled = i === items.length - 1;
    prev.hidden = next.hidden = items.length < 2;
    stage.dataset.kind = kind;

    const fallback = () => {
      if (my !== seq) return;
      stage.replaceChildren(previewFallback(item, t('previewFailed')));
    };
    switch (kind) {
      case 'image': {
        const img = h('img', { src: url, alt: item.name, decoding: 'async' });
        img.addEventListener('error', fallback);
        stage.replaceChildren(img);
        break;
      }
      case 'video': {
        const video = h('video', { src: url, controls: true, preload: 'metadata', playsinline: true });
        video.addEventListener('error', fallback);
        stage.replaceChildren(video);
        break;
      }
      case 'audio': {
        const audio = h('audio', { src: url, controls: true, preload: 'metadata' });
        audio.addEventListener('error', fallback);
        stage.replaceChildren(h('div', { class: 'preview-audio' }, icon('audio', 'preview-audio-icon'), audio));
        break;
      }
      case 'pdf':
        // Embedding is blocked by X-Frame-Options/CSP; offer a new tab instead.
        stage.replaceChildren(previewFallback(item, t('pdfHint'), true));
        break;
      default: {
        const pre = h('pre', { class: 'preview-text', tabindex: '0' }, t('loading'));
        stage.replaceChildren(pre);
        api.fetchText(item.path, item.size, TEXT_PREVIEW_LIMIT).then(({ text, truncated }) => {
          if (my !== seq) return;
          pre.textContent = text;
          if (truncated) stage.append(h('p', { class: 'preview-note' }, t('previewTruncated', formatSize(TEXT_PREVIEW_LIMIT))));
        }).catch((err) => {
          if (my !== seq) return;
          stage.replaceChildren(previewFallback(item, errorMessage(err)));
        });
      }
    }
  }

  show(index);
}

function previewFallback(item, message, openLink = false) {
  return h('div', { class: 'preview-fallback' },
    icon(fileKind(item.name, false), 'status-icon'),
    h('p', {}, message),
    h('div', { class: 'status-actions' },
      openLink ? h('a', {
        class: 'btn primary', href: api.inlineURL(item.path), target: '_blank', rel: 'noopener noreferrer',
      }, icon('external'), t('openNewTab')) : null,
      h('a', { class: 'btn', href: api.downloadURL(item.path), download: '' }, icon('download'), t('download'))));
}

// ---------------------------------------------------------------------------
// Uploads and drag & drop

const uploads = new UploadQueue({
  askConflict: (item) => conflictDialog(item.relPath),
  onUploaded: () => scheduleRefresh(),
  onIdle: () => {
    scheduleRefresh();
    loadUsage();
  },
  errorMessage,
  maxUploadSize: () => state.user?.maxUploadSize || 0,
  canStart: () => state.user !== null,
});

function enqueue(files) {
  if (!canWrite() || !files.length) return;
  uploads.add(files, state.search ? state.search.base : state.path);
}

function onFilesChosen(input, useRelative) {
  const files = Array.from(input.files || []).map((file) => ({
    file,
    relPath: (useRelative && file.webkitRelativePath) || file.name,
  }));
  input.value = '';
  enqueue(files);
}

const hasFiles = (ev) => Boolean(ev.dataTransfer && Array.from(ev.dataTransfer.types || []).includes('Files'));

function readEntries(reader) {
  return new Promise((resolve, reject) => reader.readEntries(resolve, reject));
}

async function walkEntry(entry, prefix, out) {
  if (entry.isFile) {
    try {
      const file = await new Promise((resolve, reject) => entry.file(resolve, reject));
      out.files.push({ file, relPath: prefix + entry.name });
    } catch {
      out.failed++;
    }
    return;
  }
  if (!entry.isDirectory) return;
  const dirPath = prefix + entry.name;
  const reader = entry.createReader();
  const children = [];
  try {
    // readEntries returns results in batches; call until it yields nothing.
    for (;;) {
      const batch = await readEntries(reader);
      if (!batch.length) break;
      children.push(...batch);
    }
  } catch {
    out.failed++;
    return;
  }
  if (!children.length) out.emptyDirs.push(dirPath);
  for (const child of children) await walkEntry(child, `${dirPath}/`, out);
}

async function collectDropped(dataTransfer) {
  const out = { files: [], emptyDirs: [], failed: 0 };
  // Capture everything synchronously: the DataTransfer is emptied after the event.
  const items = Array.from(dataTransfer.items || []).filter((item) => item.kind === 'file');
  const captured = items.map((item) => ({
    entry: typeof item.webkitGetAsEntry === 'function' ? item.webkitGetAsEntry() : null,
    file: item.getAsFile(),
  }));
  if (!captured.length) {
    for (const file of Array.from(dataTransfer.files || [])) out.files.push({ file, relPath: file.name });
    return out;
  }
  for (const { entry, file } of captured) {
    if (entry) await walkEntry(entry, '', out);
    else if (file) out.files.push({ file, relPath: file.name });
  }
  return out;
}

async function handleDrop(ev) {
  const dir = state.search ? state.search.base : state.path;
  const { files, emptyDirs, failed } = await collectDropped(ev.dataTransfer);
  if (failed) toast(t('dropReadFailed', failed), 'error');
  for (const d of emptyDirs) {
    try {
      await api.mkdir(joinPath(dir, d));
    } catch (err) {
      if (!(err instanceof api.APIError && err.status === 409)) reportError(err, d);
    }
  }
  if (files.length) uploads.add(files, dir);
  else if (emptyDirs.length) scheduleRefresh();
}

function setupDragAndDrop() {
  let depth = 0;
  const hide = () => {
    depth = 0;
    el.dropOverlay.hidden = true;
  };
  window.addEventListener('dragenter', (ev) => {
    if (!hasFiles(ev)) return;
    ev.preventDefault();
    if (!canWrite() || document.querySelector('dialog[open]')) return;
    depth++;
    el.dropText.textContent = t('dropHere', displayPath(state.search ? state.search.base : state.path));
    el.dropOverlay.hidden = false;
  });
  window.addEventListener('dragover', (ev) => {
    if (!hasFiles(ev)) return;
    ev.preventDefault(); // also stops the browser from opening dropped files
    ev.dataTransfer.dropEffect = canWrite() && !el.dropOverlay.hidden ? 'copy' : 'none';
  });
  window.addEventListener('dragleave', (ev) => {
    if (!hasFiles(ev)) return;
    depth--;
    if (depth <= 0) hide();
  });
  window.addEventListener('drop', (ev) => {
    if (!hasFiles(ev)) return;
    ev.preventDefault();
    const active = !el.dropOverlay.hidden;
    hide();
    if (active && canWrite()) handleDrop(ev);
  });
}

// ---------------------------------------------------------------------------
// Keyboard

function isTypingTarget(target) {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  if (target.tagName === 'TEXTAREA' || target.tagName === 'SELECT') return true;
  return target.tagName === 'INPUT' && !['checkbox', 'radio', 'button'].includes(target.type);
}

function handleKeydown(ev) {
  if (!state.user || el.mainView.hidden) return;
  if (document.querySelector('dialog[open]')) return; // dialogs handle their own keys
  if (isTypingTarget(ev.target)) return;
  const selection = selectedEntries();
  const mod = ev.ctrlKey || ev.metaKey;
  if (ev.key === 'Delete' || (ev.key === 'Backspace' && ev.metaKey)) {
    if (selection.length && canWrite()) {
      ev.preventDefault();
      deleteEntries(selection);
    }
  } else if (ev.key === 'F2') {
    if (selection.length === 1 && canWrite()) {
      ev.preventDefault();
      renameEntry(selection[0]);
    }
  } else if (ev.key === 'Escape') {
    if (state.selected.size) selectAll(false);
    else if (state.search) clearSearch();
  } else if (mod && ev.key.toLowerCase() === 'a') {
    ev.preventDefault();
    selectAll(true);
  } else if (ev.key === '/' && !mod) {
    ev.preventDefault();
    el.searchInput.focus();
  }
}

// ---------------------------------------------------------------------------
// Wiring

function bindEvents() {
  el.loginForm.addEventListener('submit', handleLogin);
  el.logoutBtn.addEventListener('click', handleLogout);
  // Go through go() like the breadcrumbs: when the hash already is "#/",
  // following the link fires no hashchange and would not clear a search.
  el.brandLink.addEventListener('click', (ev) => {
    if (ev.button !== 0 || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return;
    ev.preventDefault();
    go('');
  });

  el.uploadFilesBtn.addEventListener('click', () => el.fileInput.click());
  el.uploadFolderBtn.addEventListener('click', () => el.folderInput.click());
  if (!('webkitdirectory' in el.folderInput)) el.uploadFolderBtn.hidden = true;
  el.fileInput.addEventListener('change', () => onFilesChosen(el.fileInput, false));
  el.folderInput.addEventListener('change', () => onFilesChosen(el.folderInput, true));
  el.mkdirBtn.addEventListener('click', createFolder);
  el.refreshBtn.addEventListener('click', () => {
    refresh();
    loadUsage();
  });

  el.selDownload.addEventListener('click', () => downloadEntries(selectedEntries()));
  el.selRename.addEventListener('click', () => {
    const [entry] = selectedEntries();
    if (entry) renameEntry(entry);
  });
  el.selMove.addEventListener('click', () => moveEntries(selectedEntries()));
  el.selDelete.addEventListener('click', () => deleteEntries(selectedEntries()));
  el.selClear.addEventListener('click', () => selectAll(false));
  el.selectAll.addEventListener('change', () => selectAll(el.selectAll.checked));

  for (const btn of el.table.querySelectorAll('.sort-btn')) {
    btn.addEventListener('click', () => {
      const key = btn.dataset.sort;
      if (state.sort.key === key) {
        state.sort = { key, dir: state.sort.dir === 'asc' ? 'desc' : 'asc' };
      } else {
        state.sort = { key, dir: key === 'name' ? 'asc' : 'desc' };
      }
      saveSort();
      renderList();
    });
  }

  el.searchForm.addEventListener('submit', (ev) => {
    ev.preventDefault();
    searchDebounced.cancel();
    const q = el.searchInput.value.trim();
    if (q) runSearch(q);
  });
  el.searchInput.addEventListener('input', () => {
    const q = el.searchInput.value.trim();
    if (!q) {
      if (state.search) clearSearch();
      else searchDebounced.cancel();
      return;
    }
    searchDebounced(q);
  });
  el.searchInput.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape') {
      ev.preventDefault();
      clearSearch();
      el.searchInput.blur();
    }
  });
  el.searchClear.addEventListener('click', () => clearSearch());

  window.addEventListener('hashchange', () => {
    if (!state.user) return;
    clearSearch(false);
    loadDir(hashToPath());
  });
  document.addEventListener('keydown', handleKeydown);
  setupDragAndDrop();
}

async function boot() {
  document.documentElement.lang = lang;
  cacheElements();
  applyI18n(document);
  hydrateIcons(document);
  bindEvents();
  api.onUnauthorized(() => {
    if (state.user) showLogin(t('sessionExpired'));
  });
  try {
    onLoggedIn(await api.me());
  } catch (err) {
    showLogin(err instanceof api.APIError && err.status === 401 ? '' : errorMessage(err));
  }
}

boot();
