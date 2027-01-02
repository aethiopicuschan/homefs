// HomeFS web frontend entry point.

import * as api from "./api.js";
import { applyI18n, lang, t } from "./i18n.js";
import { openLicensesDialog } from "./licenses.js";
import {
	actionSheet,
	confirmDialog,
	conflictDialog,
	promptDialog,
	showDialog,
	toast,
} from "./ui.js";
import {
	announceUpdate,
	refreshVersion,
	restartServer,
	setupUpdates,
	updateRestarting,
} from "./update.js";
import { UploadQueue } from "./uploads.js";
import {
	baseName,
	collator,
	copyText,
	debounce,
	displayPath,
	fileKind,
	formatDate,
	formatDateLong,
	formatRelative,
	formatSize,
	h,
	hydrateIcons,
	icon,
	isInside,
	joinPath,
	nameProblem,
	parentPath,
	previewKind,
	sleep,
} from "./util.js";

const SORT_STORAGE_KEY = "homefs.sort";
const SORT_CHOICES = [
	{ key: "name", dir: "asc", label: "sortNameAsc" },
	{ key: "name", dir: "desc", label: "sortNameDesc" },
	{ key: "size", dir: "desc", label: "sortSizeDesc" },
	{ key: "size", dir: "asc", label: "sortSizeAsc" },
	{ key: "date", dir: "desc", label: "sortDateDesc" },
	{ key: "date", dir: "asc", label: "sortDateAsc" },
];
const SORT_COLUMN_LABELS = { name: "name", size: "size", date: "modified" };
const TEXT_PREVIEW_LIMIT = 512 * 1024;
// Keep in sync with the media query of .preview-actions in style.css.
const PREVIEW_TOUCH_LAYOUT = "(max-width: 760px), (pointer: coarse)";
const DAY = 24 * 3600;
const SHARE_EXPIRY_CHOICES = [
	{ seconds: DAY, label: "expiry1d" },
	{ seconds: 7 * DAY, label: "expiry7d", default: true },
	{ seconds: 30 * DAY, label: "expiry30d" },
	{ seconds: 0, label: "expiryNever" },
];
const SHARE_MAX_DOWNLOADS = 1_000_000;
const PASSWORD_MAX_BYTES = 72; // bcrypt limit, for accounts and share links

const state = {
	// {username, readOnly, maxUploadSize, publicURL, publicEnabled,
	// trashEnabled, trashRetentionDays}
	user: null,
	// Name of the user whose files the UI state below belongs to. It survives
	// an expired session, so that signing in again as the same user keeps the
	// current folder, but signing in as someone else starts afresh.
	owner: null,
	path: "", // current directory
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
	shares: [], // active share links of the home (ShareView objects)
	sharesSeq: 0,
	pendingSelect: null, // path to select once its folder has been listed
	spaceDismissed: false, // the low space banner was closed this session
	// The banner about [[users]] left in the configuration was closed.
	configUsersDismissed: false,
};

const el = {};

function byId(id) {
	return document.getElementById(id);
}

function cacheElements() {
	for (const [key, id] of Object.entries({
		boot: "boot",
		loginView: "login-view",
		loginForm: "login-form",
		loginUser: "login-username",
		loginPass: "login-password",
		loginError: "login-error",
		loginSubmit: "login-submit",
		loginLicensesBtn: "login-licenses-btn",
		mainView: "main-view",
		brandLink: "brand-link",
		versionBtn: "version-btn",
		licensesBtn: "licenses-btn",
		breadcrumbs: "breadcrumbs",
		searchForm: "search-form",
		searchInput: "search-input",
		usage: "usage",
		usageBar: "usage-bar",
		usageText: "usage-text",
		userName: "user-name",
		userReadOnly: "user-read-only",
		uploadFilesBtn: "upload-files-btn",
		uploadFolderBtn: "upload-folder-btn",
		mkdirBtn: "mkdir-btn",
		refreshBtn: "refresh-btn",
		fileInput: "file-input",
		folderInput: "folder-input",
		selectionBar: "selection-bar",
		selectionCount: "selection-count",
		selDownload: "sel-download",
		selShare: "sel-share",
		sharesBtn: "shares-btn",
		trashBtn: "trash-btn",
		spaceBanner: "space-banner",
		spaceInfo: "space-info",
		spaceOpenTrash: "space-open-trash",
		spaceDismiss: "space-dismiss",
		configUsersBanner: "config-users-banner",
		configUsersInfo: "config-users-info",
		configUsersDismiss: "config-users-dismiss",
		accountBtn: "account-btn",
		configUsersRestart: "config-users-restart",
		selRename: "sel-rename",
		selMove: "sel-move",
		selDelete: "sel-delete",
		selClear: "sel-clear",
		searchBanner: "search-banner",
		searchInfo: "search-info",
		searchClear: "search-clear",
		listSection: "list-section",
		table: "file-table",
		tbody: "file-tbody",
		selectAll: "select-all",
		sortMenuBtn: "sort-menu-btn",
		uploadsPanel: "uploads",
		listStatus: "list-status",
		dropOverlay: "drop-overlay",
		dropText: "drop-text",
	})) {
		el[key] = byId(id);
	}
}

// ---------------------------------------------------------------------------
// Helpers

const canWrite = () => Boolean(state.user && !state.user.readOnly);
const isTouch = () => matchMedia("(pointer: coarse)").matches;

/**
 * Keeps the CSS variable name set to the height of element (0 while it is
 * hidden), for layouts that depend on it: the sticky selection bar sits
 * below the top bar, whose height changes when it wraps.
 */
function trackHeight(element, name) {
	if (!element || typeof ResizeObserver !== "function") return;
	new ResizeObserver(([entry]) => {
		const height =
			entry.borderBoxSize?.[0]?.blockSize ?? entry.contentRect.height;
		document.documentElement.style.setProperty(name, `${height}px`);
	}).observe(element);
}

function loadSort() {
	try {
		const saved = JSON.parse(localStorage.getItem(SORT_STORAGE_KEY) || "null");
		if (
			saved &&
			["name", "size", "date"].includes(saved.key) &&
			["asc", "desc"].includes(saved.dir)
		)
			return saved;
	} catch {
		// Ignore unavailable or corrupt storage.
	}
	return { key: "name", dir: "asc" };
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
	if (!(err instanceof api.APIError)) return t("errUnexpected");
	switch (err.status) {
		case 0:
			return t("errNetwork");
		case 400:
			return err.message
				? t("errBadRequestDetail", err.message)
				: t("errBadRequest");
		case 401:
			return t("errUnauthorized");
		case 403:
			return t("errForbidden");
		case 404:
			return t("errNotFound");
		case 409:
			return t("errExists");
		case 413:
			return t("errTooLarge");
		case 429:
			return t("errTooMany");
		case 501:
			return t("errUnsupported");
		case 507:
			return t("errNoSpace");
		default:
			return err.status >= 500
				? t("errServer")
				: err.message || t("errUnexpected");
	}
}

function reportError(err, prefix) {
	if (err instanceof api.APIError && err.status === 401) return; // login screen is shown
	const message = errorMessage(err);
	toast(prefix ? `${prefix}: ${message}` : message, "error");
}

function hashToPath() {
	const raw = location.hash.replace(/^#\/?/, "");
	return raw
		.split("/")
		.filter(Boolean)
		.map((segment) => {
			try {
				return decodeURIComponent(segment);
			} catch {
				return segment;
			}
		})
		.join("/");
}

function pathToHash(p) {
	return `#/${p.split("/").filter(Boolean).map(encodeURIComponent).join("/")}`;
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
	el.listSection.setAttribute("aria-busy", String(state.busy > 0));
}

function sortEntries(list) {
	const { key, dir } = state.sort;
	const factor = dir === "asc" ? 1 : -1;
	return [...list].sort((a, b) => {
		if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
		let c = 0;
		if (key === "size") c = a.size - b.size;
		else if (key === "date") c = Date.parse(a.modTime) - Date.parse(b.modTime);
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
	const a = h("a", {
		href: api.downloadURL(entry.path),
		download: "",
		class: "visually-hidden",
	});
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
	document.title = `${t("login")} – HomeFS`;
	el.loginError.hidden = !message;
	el.loginError.textContent = message || "";
	el.loginSubmit.disabled = false;
	for (const dlg of document.querySelectorAll("dialog[open]")) dlg.close();
	(el.loginUser.value ? el.loginPass : el.loginUser).focus();
}

async function handleLogin(ev) {
	ev.preventDefault();
	const username = el.loginUser.value.trim();
	const password = el.loginPass.value;
	if (!username || !password) {
		el.loginError.textContent = t("errLoginEmpty");
		el.loginError.hidden = false;
		(username ? el.loginPass : el.loginUser).focus();
		return;
	}
	el.loginSubmit.disabled = true;
	el.loginError.hidden = true;
	try {
		await api.login(username, password);
		el.loginPass.value = "";
		const me = await api.me();
		onLoggedIn(me);
	} catch (err) {
		let message;
		if (err instanceof api.APIError && err.status === 401)
			message = t("errLoginFailed");
		else if (err instanceof api.APIError && err.status === 429)
			message = t("errTooMany");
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
		username: String(me?.username ?? ""),
		readOnly: Boolean(me?.readOnly),
		maxUploadSize: Math.max(0, Number(me?.maxUploadSize) || 0),
		publicURL: typeof me?.publicURL === "string" ? me.publicURL : "",
		publicEnabled: Boolean(me?.publicEnabled),
		trashEnabled: Boolean(me?.trashEnabled),
		trashRetentionDays: Math.max(0, Number(me?.trashRetentionDays) || 0),
		configUsers: typeof me?.configUsers === "string" ? me.configUsers : "",
		admin: Boolean(me?.admin),
		restart: Boolean(me?.restart),
		restartUnavailable:
			typeof me?.restartUnavailable === "string" ? me.restartUnavailable : "",
	};
	// Each user has their own files: never show (or keep uploading) what
	// belonged to the previous user.
	if (state.owner !== null && state.owner !== state.user.username)
		resetUserState();
	state.owner = state.user.username;
	document.body.classList.toggle("read-only", state.user.readOnly);
	// The running version and, when there is one, the newer release.
	refreshVersion(me);
	el.userName.textContent = state.user.username;
	// The name may be truncated.
	el.userName.title = state.user.username;
	el.userReadOnly.hidden = !state.user.readOnly;
	showConfigUsersBanner();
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
			title: t("logout"),
			message: t("logoutUploading"),
			confirmLabel: t("logout"),
			danger: true,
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
 * Tells admins that the configuration file still has [[users]] entries,
 * which are ignored since the users moved to the users file.
 */
function showConfigUsersBanner() {
	const path = state.user?.configUsers ?? "";
	const restart = Boolean(state.user?.restart);
	el.configUsersInfo.textContent = path
		? t(restart ? "configUsersBannerRestart" : "configUsersBanner", path)
		: "";
	el.configUsersRestart.hidden = !restart;
	el.configUsersBanner.hidden = !path || state.configUsersDismissed;
}

/** Restarts the server after asking (admins only). */
function requestRestart() {
	restartServer({ uploading: uploads.busy });
}

/**
 * Opens the account menu of the signed-in user: change the password, restart
 * the server (admins) and log out.
 */
function openAccountMenu() {
	const u = state.user;
	if (!u) return;
	const items = [
		{
			icon: "key",
			label: t("changePassword"),
			run: () => openPasswordDialog(),
		},
	];
	if (u.admin && u.restart)
		items.push({
			icon: "power",
			label: t("restartServer"),
			run: requestRestart,
		});
	items.push({ icon: "logout", label: t("logout"), run: handleLogout });
	let meta = u.readOnly ? t("readOnlyUser") : "";
	if (u.admin && !u.restart && u.restartUnavailable)
		meta = t("restartUnavailable", u.restartUnavailable);
	actionSheet({ title: u.username, meta, items });
}

/**
 * Asks for the current and a new password (twice) and changes the password
 * of the signed-in user. The server ends the user's other sessions and
 * gives this one a new cookie.
 */
function openPasswordDialog() {
	const ids = {
		current: uid("password-current"),
		next: uid("password-new"),
		hint: uid("password-new-hint"),
		confirm: uid("password-confirm"),
		show: uid("password-show"),
		error: uid("password-error"),
	};
	const field = (id, autocomplete, describedBy) =>
		h("input", {
			id,
			class: "input",
			type: "password",
			autocomplete,
			spellcheck: "false",
			autocapitalize: "off",
			"aria-describedby": describedBy,
		});
	const current = field(ids.current, "current-password");
	const next = field(ids.next, "new-password", ids.hint);
	const confirm = field(ids.confirm, "new-password");
	const inputs = [current, next, confirm];
	// Lets password managers tell which account the new password is for.
	const username = h("input", {
		class: "visually-hidden",
		type: "text",
		autocomplete: "username",
		value: state.user?.username ?? "",
		readonly: true,
		tabindex: "-1",
		"aria-hidden": "true",
	});
	const show = h("input", {
		id: ids.show,
		type: "checkbox",
		onchange: () => {
			for (const input of inputs)
				input.type = show.checked ? "text" : "password";
		},
	});
	const error = h("p", { id: ids.error, class: "field-error", role: "alert" });
	const submit = h(
		"button",
		{ type: "submit", class: "btn primary" },
		t("changePassword"),
	);
	for (const input of inputs)
		input.addEventListener("input", () => {
			error.textContent = "";
			input.removeAttribute("aria-invalid");
		});
	const fail = (input, message) => {
		error.textContent = message;
		if (input) {
			input.setAttribute("aria-invalid", "true");
			input.focus();
			input.select();
		}
	};

	let busy = false;
	const dlg = showDialog({
		title: t("changePassword"),
		className: "dialog-small",
		body: [
			username,
			h(
				"div",
				{ class: "field" },
				h("label", { for: ids.current }, t("currentPassword")),
				current,
			),
			h(
				"div",
				{ class: "field" },
				h("label", { for: ids.next }, t("newPassword")),
				next,
				h("p", { id: ids.hint, class: "field-hint" }, t("newPasswordHint")),
			),
			h(
				"div",
				{ class: "field" },
				h("label", { for: ids.confirm }, t("confirmNewPassword")),
				confirm,
			),
			h(
				"label",
				{ class: "checkbox", for: ids.show },
				show,
				h("span", {}, t("showPasswords")),
			),
			error,
		],
		actions: [
			h(
				"button",
				{ type: "button", class: "btn ghost", onclick: () => dlg.close() },
				t("cancel"),
			),
			submit,
		],
		onSubmit: async () => {
			if (busy) return;
			if (!current.value) return fail(current, t("errCurrentPasswordRequired"));
			if (!next.value) return fail(next, t("errNewPasswordRequired"));
			if (new TextEncoder().encode(next.value).length > PASSWORD_MAX_BYTES)
				return fail(next, t("errPasswordTooLong"));
			if (next.value === current.value)
				return fail(next, t("errPasswordUnchanged"));
			if (confirm.value !== next.value)
				return fail(confirm, t("errPasswordMismatch"));
			busy = true;
			submit.disabled = true;
			error.textContent = "";
			try {
				await api.changePassword(current.value, next.value);
				dlg.close();
				toast(t("passwordChanged"), "success");
			} catch (err) {
				if (!(err instanceof api.APIError))
					return fail(null, errorMessage(err));
				switch (err.status) {
					case 401:
						// The session ended; the login screen is shown.
						dlg.close();
						return;
					case 403:
						return fail(current, t("errCurrentPasswordWrong"));
					case 409:
						return fail(null, t("errPasswordChangedMeanwhile"));
					case 429:
						return fail(null, t("errTooMany"));
					default:
						return fail(null, errorMessage(err));
				}
			} finally {
				busy = false;
				submit.disabled = false;
			}
		},
		initialFocus: current,
	});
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
	state.path = "";
	state.entries = [];
	state.loaded = false;
	state.error = null;
	state.search = null;
	state.selected.clear();
	state.anchor = null;
	state.sharesSeq++;
	state.shares = [];
	state.pendingSelect = null;
	el.searchInput.value = "";
	el.tbody.replaceChildren();
	el.usage.hidden = true;
	el.spaceBanner.hidden = true;
	state.spaceDismissed = false;
	el.configUsersBanner.hidden = true;
	state.configUsersDismissed = false;
	// Drop the folder from the URL without triggering a hashchange.
	if (location.hash)
		history.replaceState(null, "", location.pathname + location.search);
}

// ---------------------------------------------------------------------------
// Directory listing and search

async function loadDir(p, { keepSelection = false } = {}) {
	const seq = ++state.listSeq;
	loadShares();
	setBusy(1);
	try {
		const res = await api.list(p);
		if (seq !== state.listSeq) return;
		state.path = String(res?.path ?? p).replace(/^\/+|\/+$/g, "");
		state.entries = Array.isArray(res?.entries) ? res.entries : [];
		state.error = null;
		if (keepSelection) {
			const existing = new Set(state.entries.map((e) => e.path));
			for (const path of state.selected)
				if (!existing.has(path)) state.selected.delete(path);
		} else {
			state.selected.clear();
			state.anchor = null;
		}
		const pending = state.pendingSelect;
		state.pendingSelect = null;
		if (pending && state.entries.some((e) => e.path === pending)) {
			state.selected.add(pending);
			state.anchor = pending;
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
	if (state.search) {
		loadShares();
		return runSearch(state.search.query, { keepSelection: true });
	}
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
			query: q,
			base,
			entries: Array.isArray(res?.entries) ? res.entries : [],
			truncated: Boolean(res?.truncated),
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
	el.searchInput.value = "";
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
			el.spaceBanner.hidden = true;
			return;
		}
		el.usage.hidden = false;
		el.usageBar.max = u.total;
		el.usageBar.value = Math.min(u.used, u.total);
		el.usageText.textContent = t(
			"usageText",
			formatSize(u.used),
			formatSize(u.total),
		);
		el.usage.title = t("usageFree", formatSize(u.free));
		el.usage.classList.toggle("warn", u.used / u.total > 0.9);
		// Nearly full while the trash holds files: emptying it helps.
		const trashItems = Number(u.trashItems) || 0;
		const showBanner =
			Boolean(u.low) && trashItems > 0 && !state.spaceDismissed;
		el.spaceBanner.hidden = !showBanner;
		if (showBanner)
			el.spaceInfo.textContent = t(
				"lowSpace",
				formatSize(u.free),
				trashItems,
				formatSize(Number(u.trashSize) || 0),
			);
	} catch {
		// 501 on unsupported platforms, or any other failure
		el.usage.hidden = true;
		el.spaceBanner.hidden = true;
	}
}

// ---------------------------------------------------------------------------
// Rendering

function render() {
	renderBreadcrumbs();
	renderSearchBanner();
	renderList();
	const name = state.path
		? state.path.slice(state.path.lastIndexOf("/") + 1)
		: t("home");
	document.title = state.search
		? `${t("searchTitle", state.search.query)} – HomeFS`
		: `${name} – HomeFS`;
}

function renderBreadcrumbs() {
	const parts = state.path ? state.path.split("/") : [];
	const crumbs = [
		{ path: "", label: t("home"), home: true },
		...parts.map((name, i) => ({
			path: parts.slice(0, i + 1).join("/"),
			label: name,
		})),
	];
	const ol = h(
		"ol",
		{},
		crumbs.map((c, i) => {
			const content = [
				c.home ? icon("home") : null,
				h("span", { class: "crumb-label" }, c.label),
			];
			const last = i === crumbs.length - 1;
			if (last && !state.search) {
				return h(
					"li",
					{},
					h(
						"span",
						{ class: "crumb current", "aria-current": "page" },
						content,
					),
				);
			}
			return h(
				"li",
				{},
				h(
					"a",
					{
						class: "crumb",
						href: pathToHash(c.path),
						onclick: (ev) => {
							ev.preventDefault();
							go(c.path);
						},
					},
					content,
				),
			);
		}),
	);
	el.breadcrumbs.replaceChildren(ol);
	el.breadcrumbs.scrollLeft = el.breadcrumbs.scrollWidth;
	updateCrumbFades();
}

/**
 * Fades the edges of the breadcrumbs where more of the path is scrolled out
 * of view, as overlay scrollbars do not show that the strip scrolls.
 */
function updateCrumbFades() {
	const bc = el.breadcrumbs;
	const hidden = bc.scrollWidth - bc.clientWidth;
	bc.classList.toggle("fade-start", hidden > 1 && bc.scrollLeft > 1);
	bc.classList.toggle("fade-end", hidden > 1 && bc.scrollLeft < hidden - 1);
}

function renderSearchBanner() {
	el.searchBanner.hidden = !state.search;
	if (!state.search) return;
	const { query, base, entries, truncated } = state.search;
	const key = truncated ? "searchInfoLimited" : "searchInfo";
	el.searchInfo.textContent = t(key, entries.length, query, displayPath(base));
}

function renderList() {
	const list = visibleEntries();
	el.tbody.replaceChildren(...list.map(renderRow));
	el.table.classList.toggle("searching", Boolean(state.search));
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
			icon("alert", "status-icon"),
			h("p", { class: "status-title" }, errorMessage(state.error)),
			h(
				"div",
				{ class: "status-actions" },
				h(
					"button",
					{ type: "button", class: "btn", onclick: () => refresh() },
					icon("refresh"),
					t("retry"),
				),
				state.path
					? h(
							"button",
							{ type: "button", class: "btn ghost", onclick: () => go("") },
							icon("home"),
							t("goHome"),
						)
					: null,
			),
		);
	} else if (count === 0 && state.loaded) {
		box.hidden = false;
		if (state.search) {
			box.append(
				icon("search", "status-icon"),
				h("p", { class: "status-title" }, t("noResults")),
			);
		} else {
			box.append(
				icon("folder", "status-icon"),
				h("p", { class: "status-title" }, t("emptyFolder")),
			);
			// Read-only users cannot add anything, so they get no hint.
			if (canWrite())
				box.append(
					h(
						"p",
						{ class: "status-hint" },
						// Touch screens have no drag and drop of files.
						t(isTouch() ? "emptyFolderHintTouch" : "emptyFolderHint"),
					),
				);
		}
	}
}

function renderSortHeaders() {
	for (const th of el.table.querySelectorAll("th[data-sort-col]")) {
		const key = th.dataset.sortCol;
		const active = key === state.sort.key;
		th.setAttribute(
			"aria-sort",
			active ? (state.sort.dir === "asc" ? "ascending" : "descending") : "none",
		);
		const ind = th.querySelector(".sort-ind");
		ind.textContent = active ? (state.sort.dir === "asc" ? "▲" : "▼") : "";
	}
	const current = SORT_CHOICES.find(
		(c) => c.key === state.sort.key && c.dir === state.sort.dir,
	);
	el.sortMenuBtn.querySelector(".sort-menu-text").textContent = t(
		SORT_COLUMN_LABELS[state.sort.key],
	);
	el.sortMenuBtn.querySelector(".sort-ind").textContent =
		state.sort.dir === "asc" ? "▲" : "▼";
	el.sortMenuBtn.setAttribute(
		"aria-label",
		t("sortCurrent", t(current?.label || "sortBy")),
	);
}

/** Lets the user pick the sort order on small screens. */
function openSortSheet() {
	actionSheet({
		title: t("sortBy"),
		items: SORT_CHOICES.map((c) => ({
			icon: "sort",
			label: t(c.label),
			selected: c.key === state.sort.key && c.dir === state.sort.dir,
			run: () => setSort({ key: c.key, dir: c.dir }),
		})),
	});
}

function setSort(sort) {
	state.sort = sort;
	saveSort();
	renderList();
}

function renderRow(entry) {
	const kind = fileKind(entry.name, entry.isDir);
	const sizeText = entry.isDir ? "—" : formatSize(entry.size);
	const dateText = formatDate(entry.modTime);
	const meta = [entry.isDir ? null : sizeText, dateText]
		.filter(Boolean)
		.join(" · ");
	const location = parentPath(entry.path);

	const checkbox = h("input", {
		type: "checkbox",
		class: "row-check",
		"aria-label": t("selectItem", entry.name),
		onclick: (ev) => {
			ev.stopPropagation();
			toggleSelect(entry, ev.shiftKey);
		},
	});

	const nameButton = h(
		"button",
		{
			type: "button",
			class: "name-btn",
			title: entry.name,
			onclick: (ev) => {
				ev.stopPropagation();
				openEntry(entry);
			},
		},
		entry.name,
	);

	const actions = [
		rowAction("download", t("download"), t("downloadItem", entry.name), () =>
			triggerDownload(entry),
		),
	];
	if (canWrite() && !entry.isDir)
		actions.push(
			rowAction("link", t("share"), t("shareItem", entry.name), () =>
				shareEntry(entry),
			),
		);
	if (canWrite()) {
		actions.push(
			rowAction("edit", t("rename"), t("renameItem", entry.name), () =>
				renameEntry(entry),
			),
			rowAction("move", t("move"), t("moveItem", entry.name), () =>
				moveEntries([entry]),
			),
			rowAction(
				"trash",
				t("delete"),
				t("deleteItem", entry.name),
				() => deleteEntries([entry]),
				"danger",
			),
		);
	}

	// Where the buttons do not fit, "more" replaces them (see style.css).
	const more =
		actions.length > 1
			? h(
					"button",
					{
						type: "button",
						class: "icon-btn row-more has-tooltip",
						"aria-label": t("moreActionsFor", entry.name),
						"aria-haspopup": "dialog",
						"data-tooltip": t("moreActions"),
						onclick: (ev) => {
							ev.stopPropagation();
							openRowSheet(entry);
						},
					},
					icon("more"),
				)
			: null;

	const tr = h(
		"tr",
		{
			class: entry.isDir ? "is-dir" : "is-file",
			dataset: { path: entry.path },
			onclick: (ev) => {
				if (ev.target.closest("button, a, input")) return;
				if (ev.detail > 1) return; // double click opens instead
				toggleSelect(entry, ev.shiftKey);
			},
			ondblclick: (ev) => {
				if (ev.target.closest("button, a, input")) return;
				openEntry(entry);
			},
		},
		h("td", { class: "col-check" }, checkbox),
		h(
			"td",
			{ class: "col-icon" },
			h("span", { class: `file-icon kind-${kind}` }, icon(kind)),
		),
		h(
			"td",
			{ class: "col-name" },
			h("div", { class: "name-line" }, nameButton, shareBadge(entry)),
			h(
				"div",
				{ class: "row-meta" },
				state.search
					? h(
							"a",
							{
								class: "row-location",
								href: pathToHash(location),
								title: t("openLocation"),
								onclick: (ev) => {
									ev.preventDefault();
									ev.stopPropagation();
									go(location);
								},
							},
							displayPath(location),
						)
					: null,
				h("span", { class: "row-meta-compact" }, meta),
			),
		),
		h("td", { class: "col-size" }, sizeText),
		h(
			"td",
			{ class: "col-date", title: formatDateLong(entry.modTime) },
			dateText,
		),
		h(
			"td",
			{ class: "col-actions" },
			h(
				"div",
				{ class: `row-actions${more ? " has-more" : ""}` },
				actions,
				more,
			),
		),
	);
	return tr;
}

/** Badge shown next to files with active share links, or null. */
function shareBadge(entry) {
	if (entry.isDir || !state.shares.some((s) => s.path === entry.path))
		return null;
	return h(
		"button",
		{
			type: "button",
			class: "share-badge",
			"aria-label": `${t("hasShares")}: ${entry.name}`,
			title: t("hasShares"),
			onclick: (ev) => {
				ev.stopPropagation();
				openSharesDialog(entry);
			},
		},
		icon("link"),
	);
}

/** Adds or removes share badges in the rendered rows without re-rendering. */
function updateShareBadges() {
	const byPath = new Map(visibleEntries().map((e) => [e.path, e]));
	for (const tr of el.tbody.rows) {
		const line = tr.querySelector(".name-line");
		const entry = byPath.get(tr.dataset.path);
		if (!line || !entry) continue;
		const badge = shareBadge(entry);
		const current = line.querySelector(".share-badge");
		if (current && !badge) current.remove();
		else if (!current && badge) line.append(badge);
	}
}

/** Every action of a row, with the full name and details of the entry. */
function openRowSheet(entry) {
	const meta = [
		entry.isDir ? null : formatSize(entry.size),
		formatDateLong(entry.modTime),
		state.search ? displayPath(parentPath(entry.path)) : null,
	]
		.filter(Boolean)
		.join(" · ");
	const items = [
		{
			icon: "download",
			label: t("download"),
			run: () => triggerDownload(entry),
		},
	];
	if (canWrite()) {
		if (!entry.isDir)
			items.push({
				icon: "link",
				label: t("share"),
				run: () => shareEntry(entry),
			});
		items.push(
			{ icon: "edit", label: t("rename"), run: () => renameEntry(entry) },
			{ icon: "move", label: t("move"), run: () => moveEntries([entry]) },
			{
				icon: "trash",
				label: t("delete"),
				danger: true,
				run: () => deleteEntries([entry]),
			},
		);
	}
	actionSheet({ title: entry.name, meta, items });
}

// name is the short function name shown as a tooltip on hover and keyboard
// focus; label (which names the item) is the accessible name. There is no
// title attribute, so browsers do not show a second, native tooltip.
function rowAction(iconName, name, label, handler, extraClass = "") {
	return h(
		"button",
		{
			type: "button",
			class: `icon-btn small has-tooltip ${extraClass}`.trim(),
			"aria-label": label,
			"data-tooltip": name,
			onclick: (ev) => {
				ev.stopPropagation();
				handler();
			},
		},
		icon(iconName),
	);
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
		tr.classList.toggle("selected", selected);
		const cb = tr.querySelector(".row-check");
		if (cb) cb.checked = selected;
	}
	const total = el.tbody.rows.length;
	const n = state.selected.size;
	el.selectAll.checked = n > 0 && n === total;
	el.selectAll.indeterminate = n > 0 && n < total;
	el.selectAll.disabled = total === 0;
	el.selectionBar.hidden = n === 0;
	el.selectionCount.textContent = t("selectedCount", n);
	el.selRename.hidden = n !== 1 || !canWrite();
	const [single] = n === 1 ? selectedEntries() : [];
	el.selShare.hidden = !single || single.isDir || !canWrite();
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
	if (entries.length > 1) toast(t("downloadingMany", entries.length));
	for (const [i, entry] of entries.entries()) {
		if (i > 0) await sleep(700); // browsers drop rapid successive downloads
		triggerDownload(entry);
	}
}

async function createFolder() {
	if (!canWrite()) return;
	const name = await promptDialog({
		title: t("newFolder"),
		label: t("folderName"),
		confirmLabel: t("create"),
		validate: (v) => (nameProblem(v, true) ? t(nameProblem(v, true)) : ""),
	});
	if (!name) return;
	const target = joinPath(state.path, name);
	try {
		await api.mkdir(target);
		toast(t("folderCreated", name), "success");
		if (state.search) clearSearch(false);
		await loadDir(state.path);
		const first = target
			.split("/")
			.slice(0, state.path ? state.path.split("/").length + 1 : 1)
			.join("/");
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
		title: t("renameTitle", entry.name),
		label: t("newName"),
		value: entry.name,
		confirmLabel: t("rename"),
		selectStem: !entry.isDir,
		validate: (v) => (nameProblem(v, false) ? t(nameProblem(v, false)) : ""),
	});
	if (!name || name === entry.name) return;
	const to = joinPath(parentPath(entry.path), name);
	try {
		await api.move(entry.path, to);
		toast(t("renamed", entry.name, name), "success");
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
		title:
			entries.length === 1
				? t("moveTitleOne", entries[0].name)
				: t("moveTitleMany", entries.length),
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
	if (moved) toast(t("movedCount", moved, displayPath(dest)), "success");
	state.selected.clear();
	await refresh();
}

async function deleteEntries(entries) {
	if (!canWrite() || !entries.length) return;
	const one = entries.length === 1;
	const toTrash = state.user.trashEnabled;
	let message;
	if (toTrash)
		message = one
			? t(entries[0].isDir ? "trashFolderOne" : "trashOne", entries[0].name)
			: t("trashMany", entries.length);
	else
		message = one
			? t(entries[0].isDir ? "deleteFolderOne" : "deleteOne", entries[0].name)
			: t("deleteMany", entries.length);
	const ok = await confirmDialog({
		title: toTrash ? t("moveToTrash") : t("deleteTitle"),
		message,
		confirmLabel: toTrash ? t("moveToTrash") : t("delete"),
		danger: !toTrash,
	});
	if (!ok) return;
	try {
		const res = await api.remove(entries.map((e) => e.path));
		const trashed = Array.isArray(res?.items) ? res.items : null;
		if (trashed) {
			toast(
				one
					? t("trashedOne", entries[0].name)
					: t("trashedMany", entries.length),
				"success",
				trashed.length
					? { action: { label: t("undo"), run: () => restoreItems(trashed) } }
					: {},
			);
		} else {
			toast(
				one
					? t("deletedOne", entries[0].name)
					: t("deletedMany", entries.length),
				"success",
			);
		}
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
		const locationEl = h("div", {
			class: "picker-location",
			"aria-live": "polite",
		});
		const upBtn = h(
			"button",
			{
				type: "button",
				class: "icon-btn",
				"aria-label": t("parentFolder"),
				title: t("parentFolder"),
				onclick: () => load(parentPath(current)),
			},
			icon("up"),
		);
		const homeBtn = h(
			"button",
			{
				type: "button",
				class: "icon-btn",
				"aria-label": t("home"),
				title: t("home"),
				onclick: () => load(""),
			},
			icon("home"),
		);
		const listEl = h("ul", {
			class: "picker-list",
			"aria-label": t("subfolders"),
		});
		const confirmBtn = h(
			"button",
			{ type: "submit", class: "btn primary" },
			t("moveHere"),
		);
		const note = h("p", { class: "field-error", role: "alert" });

		async function load(p) {
			const my = ++seq;
			current = p;
			locationEl.textContent = displayPath(p);
			upBtn.disabled = p === "";
			const isBlocked = blocked(p);
			confirmBtn.disabled = isBlocked;
			note.textContent = isBlocked ? t("errMoveInside") : "";
			listEl.replaceChildren(h("li", { class: "picker-empty" }, t("loading")));
			try {
				const res = await api.list(p);
				if (my !== seq) return;
				const dirs = (res?.entries || [])
					.filter((e) => e.isDir)
					.sort((a, b) => collator.compare(a.name, b.name));
				if (!dirs.length) {
					listEl.replaceChildren(
						h("li", { class: "picker-empty" }, t("noSubfolders")),
					);
					return;
				}
				listEl.replaceChildren(
					...dirs.map((d) =>
						h(
							"li",
							{},
							h(
								"button",
								{
									type: "button",
									class: "picker-item",
									disabled: blocked(d.path),
									onclick: () => load(d.path),
								},
								icon("folder"),
								h("span", { class: "picker-name" }, d.name),
								icon("chevronRight", "picker-chevron"),
							),
						),
					),
				);
				const firstItem = listEl.querySelector("button:not([disabled])");
				if (
					firstItem &&
					dlg.contains(document.activeElement) &&
					document.activeElement.closest(".picker-list")
				)
					firstItem.focus();
			} catch (err) {
				if (my !== seq) return;
				listEl.replaceChildren(
					h("li", { class: "picker-empty error" }, errorMessage(err)),
				);
			}
		}

		const dlg = showDialog({
			title,
			className: "dialog-picker",
			body: [
				h("div", { class: "picker-bar" }, homeBtn, upBtn, locationEl),
				listEl,
				note,
			],
			actions: [
				h(
					"button",
					{ type: "button", class: "btn ghost", onclick: () => dlg.close() },
					t("cancel"),
				),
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
// Share links

let uidSeq = 0;
const uid = (prefix) => `${prefix}-${++uidSeq}`;

/** Reloads the share links of the home and updates the badges in the list. */
async function loadShares() {
	if (!state.user) return;
	const seq = ++state.sharesSeq;
	let shares = [];
	try {
		const res = await api.listShares();
		if (Array.isArray(res?.shares)) shares = res.shares;
		if (state.user && typeof res?.publicURL === "string")
			state.user.publicURL = res.publicURL;
	} catch {
		// Badges are a convenience: hide them when the list is unavailable.
	}
	if (seq !== state.sharesSeq) return;
	state.shares = shares;
	updateShareBadges();
}

/**
 * Absolute link for a share. The server returns an absolute URL when
 * [public] url is configured and a path ("/share/<id>") otherwise; the latter
 * is resolved against the UI's own address and only works on the LAN.
 */
function shareLink(share) {
	const url = String(share?.url ?? "");
	if (/^https?:\/\//i.test(url)) return { href: url, local: false };
	try {
		// Relative to the document so a reverse-proxy path prefix is kept.
		return {
			href: new URL(url.replace(/^\/+/, ""), document.baseURI).href,
			local: true,
		};
	} catch {
		return { href: url, local: true };
	}
}

/** A read-only field holding a share link plus its copy button. */
function shareLinkField(share, { id, compact = false } = {}) {
	const { href } = shareLink(share);
	const input = h("input", {
		id,
		class: `input share-url${compact ? " compact" : ""}`,
		type: "text",
		value: href,
		readonly: true,
		spellcheck: "false",
		"aria-label": compact ? t("shareLink") : null,
		onfocus: (ev) => ev.target.select(),
	});
	const status = h("p", { class: "field-hint", role: "status" });
	let timer = 0;
	const label = h("span", { class: "label" }, t("copyLink"));
	const button = h(
		"button",
		{
			type: "button",
			class: compact ? "icon-btn small" : "btn",
			"aria-label": t("copyLink"),
			title: t("copyLink"),
			onclick: async () => {
				const ok = await copyText(href, input);
				clearTimeout(timer);
				status.textContent = ok ? t("copied") : t("copyFailed");
				button.classList.toggle("copied", ok);
				timer = setTimeout(() => {
					status.textContent = "";
					button.classList.remove("copied");
				}, 2500);
			},
		},
		icon("copy"),
		compact ? null : label,
	);
	// The share sheet of the system, the usual way to send a link from a
	// phone or tablet (navigator.share is only available on some devices).
	// Not on desktops, where it would leave too little room for the link.
	const shareButton =
		!compact &&
		typeof navigator.share === "function" &&
		matchMedia("(pointer: coarse)").matches
			? h(
					"button",
					{
						type: "button",
						class: "btn",
						onclick: async () => {
							try {
								await navigator.share({ url: href });
							} catch {
								// Cancelled by the user, or not allowed.
							}
						},
					},
					icon("share"),
					h("span", { class: "label" }, t("shareVia")),
				)
			: null;
	return {
		input,
		button,
		node: h(
			"div",
			{
				class: `share-link${compact ? " compact" : ""}${shareButton ? " has-share" : ""}`,
			},
			h("div", { class: "input-group" }, input, button, shareButton),
			status,
		),
	};
}

function lanOnlyHint() {
	return h(
		"p",
		{ class: "share-hint" },
		icon("info"),
		h("span", {}, t("shareLanOnly")),
	);
}

/** Expiry, password and download-limit summary of a share. */
function shareSummary(share) {
	const max = Number(share.maxDownloads) || 0;
	return h(
		"ul",
		{ class: "share-summary" },
		h(
			"li",
			{ title: share.expiresAt ? formatDateLong(share.expiresAt) : null },
			icon("info"),
			share.expiresAt
				? t("shareExpiresIn", formatDate(share.expiresAt))
				: t("shareNoExpiry"),
		),
		h(
			"li",
			{},
			icon("lock"),
			share.hasPassword ? t("shareProtected") : t("shareNoPassword"),
		),
		h(
			"li",
			{},
			icon("download"),
			max > 0 ? t("shareMaxSummary", max) : t("shareUnlimited"),
		),
	);
}

/** Asks for share options and creates a link to a single file. */
function shareEntry(entry) {
	if (!canWrite() || !entry || entry.isDir) return;
	const ids = {
		expiry: uid("share-expiry"),
		password: uid("share-password"),
		passwordHint: uid("share-password-hint"),
		max: uid("share-max"),
		maxHint: uid("share-max-hint"),
		error: uid("share-error"),
	};
	const expiry = h(
		"select",
		{ id: ids.expiry, class: "input" },
		SHARE_EXPIRY_CHOICES.map((c) =>
			h(
				"option",
				{ value: String(c.seconds), selected: Boolean(c.default) },
				t(c.label),
			),
		),
	);
	const password = h("input", {
		id: ids.password,
		class: "input",
		type: "password",
		autocomplete: "new-password",
		spellcheck: "false",
		"aria-describedby": ids.passwordHint,
	});
	const toggle = h(
		"button",
		{
			type: "button",
			class: "icon-btn small",
			"aria-label": t("showPassword"),
			"aria-pressed": "false",
			title: t("showPassword"),
			onclick: () => {
				const show = password.type === "password";
				password.type = show ? "text" : "password";
				toggle.setAttribute("aria-pressed", String(show));
				toggle.title = show ? t("hidePassword") : t("showPassword");
				toggle.replaceChildren(icon(show ? "eyeOff" : "eye"));
			},
		},
		icon("eye"),
	);
	const max = h("input", {
		id: ids.max,
		class: "input",
		type: "text",
		inputmode: "numeric",
		autocomplete: "off",
		placeholder: t("unlimited"),
		"aria-describedby": ids.maxHint,
	});
	const error = h("p", { id: ids.error, class: "field-error", role: "alert" });
	const submit = h(
		"button",
		{ type: "submit", class: "btn primary" },
		t("createLink"),
	);
	for (const input of [password, max])
		input.addEventListener("input", () => {
			error.textContent = "";
			input.removeAttribute("aria-invalid");
		});

	const fail = (input, message) => {
		error.textContent = message;
		if (input) {
			input.setAttribute("aria-invalid", "true");
			input.focus();
		}
	};

	let busy = false;
	const dlg = showDialog({
		title: t("shareTitle", entry.name),
		className: "dialog-share",
		body: [
			h(
				"div",
				{ class: "field" },
				h("label", { for: ids.expiry }, t("shareExpiry")),
				expiry,
			),
			h(
				"div",
				{ class: "field" },
				h("label", { for: ids.password }, t("sharePassword")),
				h("div", { class: "input-group" }, password, toggle),
				h(
					"p",
					{ id: ids.passwordHint, class: "field-hint" },
					t("sharePasswordHint"),
				),
			),
			h(
				"div",
				{ class: "field" },
				h("label", { for: ids.max }, t("shareMaxDownloads")),
				max,
				h(
					"p",
					{ id: ids.maxHint, class: "field-hint" },
					t("shareMaxDownloadsHint"),
				),
			),
			error,
		],
		actions: [
			h(
				"button",
				{ type: "button", class: "btn ghost", onclick: () => dlg.close() },
				t("cancel"),
			),
			submit,
		],
		onSubmit: async () => {
			if (busy) return;
			const pw = password.value;
			if (new TextEncoder().encode(pw).length > PASSWORD_MAX_BYTES)
				return fail(password, t("errPasswordTooLong"));
			const rawMax = max.value.trim();
			let maxDownloads = 0;
			if (rawMax) {
				maxDownloads = /^\d+$/.test(rawMax) ? Number(rawMax) : 0;
				if (maxDownloads < 1 || maxDownloads > SHARE_MAX_DOWNLOADS)
					return fail(max, t("errMaxDownloads"));
			}
			busy = true;
			submit.disabled = true;
			error.textContent = "";
			try {
				const res = await api.createShare({
					path: entry.path,
					expiresIn: Number(expiry.value) || 0,
					password: pw,
					maxDownloads,
				});
				dlg.close();
				if (res?.share) showShareCreated(res.share);
				loadShares();
			} catch (err) {
				if (err instanceof api.APIError && err.status === 401) return;
				// 409 here means the home has too many links, not that
				// something already exists.
				fail(
					null,
					err instanceof api.APIError && err.status === 409
						? t("shareTooMany")
						: errorMessage(err),
				);
			} finally {
				busy = false;
				submit.disabled = false;
			}
		},
		initialFocus: expiry,
	});
}

/** Shows a freshly created link with a copy button. */
function showShareCreated(share) {
	const id = uid("share-url");
	const field = shareLinkField(share, { id });
	const done = h("button", { type: "submit", class: "btn primary" }, t("done"));
	const dlg = showDialog({
		title: t("shareCreatedTitle"),
		className: "dialog-share",
		body: [
			h(
				"div",
				{ class: "field" },
				h("label", { for: id }, t("shareLink")),
				field.node,
			),
			shareLink(share).local ? lanOnlyHint() : null,
			shareSummary(share),
		],
		actions: [done],
		onSubmit: () => dlg.close(),
		initialFocus: field.button,
	});
}

/**
 * Lists the share links of the home, or only those of entry. Every user of
 * the home sees them; read-only users cannot revoke.
 */
function openSharesDialog(entry = null) {
	let seq = 0;
	const listEl = h("ul", {
		class: "share-list",
		tabindex: "-1",
		"aria-busy": "true",
	});
	const hintEl = h("div", { class: "share-list-hint" });
	const actions =
		entry && canWrite()
			? [
					h(
						"button",
						{
							type: "button",
							class: "btn primary",
							onclick: () => {
								dlg.close();
								shareEntry(entry);
							},
						},
						icon("link"),
						t("createLink"),
					),
				]
			: [];
	const dlg = showDialog({
		title: entry ? t("sharedLinksFor", entry.name) : t("sharedLinks"),
		className: "dialog-shares",
		body: [hintEl, listEl],
		actions,
	});

	async function load({ focus = false } = {}) {
		const my = ++seq;
		listEl.setAttribute("aria-busy", "true");
		if (!listEl.children.length)
			listEl.replaceChildren(h("li", { class: "share-empty" }, t("loading")));
		let shares;
		try {
			const res = await api.listShares(entry ? entry.path : null);
			shares = Array.isArray(res?.shares) ? res.shares : [];
		} catch (err) {
			if (my !== seq) return;
			listEl.setAttribute("aria-busy", "false");
			listEl.replaceChildren(
				h("li", { class: "share-empty error" }, errorMessage(err)),
			);
			return;
		}
		if (my !== seq) return;
		if (entry) shares = shares.filter((s) => s.path === entry.path);
		listEl.setAttribute("aria-busy", "false");
		hintEl.replaceChildren(
			shares.some((s) => shareLink(s).local) ? lanOnlyHint() : "",
		);
		if (!shares.length) {
			listEl.replaceChildren(
				h(
					"li",
					{ class: "share-empty" },
					icon("link", "status-icon"),
					h("p", { class: "status-title" }, t("noShares")),
					canWrite() && !entry
						? h("p", { class: "status-hint" }, t("noSharesHint"))
						: null,
				),
			);
		} else {
			listEl.replaceChildren(...shares.map(renderShareItem));
		}
		if (focus) listEl.focus();
	}

	function renderShareItem(share) {
		const name = baseName(share.path);
		const max = Number(share.maxDownloads) || 0;
		const downloads = Number(share.downloads) || 0;
		const pathBtn = h(
			"button",
			{
				type: "button",
				class: "share-path",
				title: t("openLocation"),
				onclick: () => {
					dlg.close();
					state.pendingSelect = share.path;
					go(parentPath(share.path));
				},
			},
			icon(fileKind(name, false)),
			h("span", { class: "share-path-text" }, displayPath(share.path)),
		);
		const lock = share.hasPassword
			? h(
					"span",
					{ class: "share-lock", title: t("shareProtected") },
					icon("lock"),
					h("span", { class: "share-lock-text" }, t("shareProtected")),
				)
			: null;
		const expires = share.expiresAt
			? h(
					"span",
					{ title: formatDateLong(share.expiresAt) },
					// The exact date too: the tooltip is not shown on touch.
					`${t("shareExpiresIn", formatRelative(share.expiresAt))} (${formatDate(share.expiresAt)})`,
				)
			: h("span", {}, t("shareNoExpiry"));
		const field = shareLinkField(share, { compact: true });
		const revoke = canWrite()
			? h(
					"button",
					{
						type: "button",
						class: "btn small danger",
						"aria-label": t("revokeItem", name),
						title: t("revokeItem", name),
						onclick: async () => {
							const ok = await confirmDialog({
								title: t("revokeTitle"),
								message: t("revokeMessage", name),
								confirmLabel: t("revoke"),
								danger: true,
							});
							if (!ok) return;
							try {
								await api.revokeShare(share.id);
								toast(t("revoked"), "success");
							} catch (err) {
								reportError(err);
							}
							loadShares();
							if (dlg.open) load({ focus: true });
						},
					},
					t("revoke"),
				)
			: null;
		return h(
			"li",
			{ class: "share-item" },
			h("div", { class: "share-item-head" }, pathBtn, lock),
			h(
				"div",
				{ class: "share-meta" },
				h(
					"span",
					{ title: formatDateLong(share.createdAt) },
					t("shareCreated", formatDate(share.createdAt)),
				),
				expires,
				h(
					"span",
					{},
					t("shareDownloads", max > 0 ? `${downloads} / ${max}` : downloads),
				),
				share.exhausted
					? h(
							"span",
							{ class: "share-used-up", title: t("shareUsedUpHint") },
							t("shareUsedUp"),
						)
					: null,
			),
			h("div", { class: "share-item-actions" }, field.node, revoke),
		);
	}

	load();
}

// ---------------------------------------------------------------------------
// Trash

const TRASH_DAY_MS = DAY * 1000;

/**
 * Moves trash items back to where they were deleted from, one by one, so
 * that an item whose location is taken by now is reported by name while the
 * others are still restored. Resolves to the number restored.
 */
async function restoreItems(items) {
	const restored = [];
	const conflicts = [];
	for (const item of items) {
		try {
			await api.restoreTrash([item.id]);
			restored.push(item);
		} catch (err) {
			if (err instanceof api.APIError && err.status === 409)
				conflicts.push(item);
			else if (!(err instanceof api.APIError && err.status === 404)) {
				// 404: restored or deleted elsewhere meanwhile.
				reportError(err);
				break;
			}
		}
	}
	if (restored.length)
		toast(
			restored.length === 1
				? t("restoredOne", restored[0].name)
				: t("restoredMany", restored.length),
			"success",
		);
	for (const item of conflicts) toast(t("restoreConflict", item.name), "error");
	if (restored.length) {
		const last = restored[restored.length - 1];
		if (parentPath(last.path) === state.path && !state.search)
			state.pendingSelect = last.path;
		await refresh();
		loadUsage();
	}
	return restored.length;
}

function trashRetentionHint(data) {
	if (!data.enabled) return t("trashDisabled");
	const days = Number(data.retentionDays) || 0;
	if (days <= 0) return t("trashKept");
	return days === 1 ? t("trashRetentionDay") : t("trashRetention", days);
}

function openTrashDialog() {
	let seq = 0;
	let current = { items: [], size: 0, retentionDays: 0 };
	const hintEl = h("p", { class: "trash-hint" });
	const listEl = h("ul", {
		class: "trash-list",
		tabindex: "-1",
		"aria-busy": "true",
	});
	const summaryEl = h("span", { class: "trash-summary" });
	const emptyBtn = canWrite()
		? h(
				"button",
				{
					type: "button",
					class: "btn danger",
					disabled: true,
					onclick: () => emptyAll(),
				},
				icon("trash"),
				t("emptyTrash"),
			)
		: null;
	const dlg = showDialog({
		title: t("trash"),
		className: "dialog-trash",
		body: [hintEl, listEl],
		actions: [summaryEl, emptyBtn].filter(Boolean),
	});

	async function load({ focus = false } = {}) {
		const my = ++seq;
		listEl.setAttribute("aria-busy", "true");
		if (!listEl.children.length)
			listEl.replaceChildren(h("li", { class: "trash-empty" }, t("loading")));
		let data;
		try {
			data = await api.trash();
		} catch (err) {
			if (my !== seq) return;
			listEl.setAttribute("aria-busy", "false");
			listEl.replaceChildren(
				h("li", { class: "trash-empty error" }, errorMessage(err)),
			);
			return;
		}
		if (my !== seq) return;
		const items = Array.isArray(data?.items) ? data.items : [];
		current = {
			items,
			size: Number(data?.size) || 0,
			retentionDays: Number(data?.retentionDays) || 0,
		};
		listEl.setAttribute("aria-busy", "false");
		hintEl.textContent = trashRetentionHint(data || {});
		summaryEl.textContent = items.length
			? t("trashSummary", items.length, formatSize(current.size))
			: "";
		if (emptyBtn) emptyBtn.disabled = !items.length;
		if (!items.length) {
			listEl.replaceChildren(
				h(
					"li",
					{ class: "trash-empty" },
					icon("trash", "status-icon"),
					h("p", { class: "status-title" }, t("trashEmpty")),
					data?.enabled
						? h("p", { class: "status-hint" }, t("trashEmptyHint"))
						: null,
				),
			);
		} else {
			listEl.replaceChildren(...items.map(renderItem));
		}
		if (focus) listEl.focus();
	}

	// Reloads the trash after a change, keeping the focus in the dialog.
	async function changed() {
		loadUsage();
		if (dlg.open) await load({ focus: true });
	}

	function renderItem(item) {
		const name = String(item.name ?? "");
		const meta = [
			h(
				"span",
				{ title: formatDateLong(item.deletedAt) },
				t("trashDeletedAt", formatDate(item.deletedAt)),
			),
			h(
				"span",
				{ class: "trash-from" },
				t("trashFrom", displayPath(parentPath(item.path))),
			),
		];
		if (!item.isDir || item.size > 0)
			meta.push(h("span", {}, formatSize(Number(item.size) || 0)));
		if (current.retentionDays > 0) {
			const expires = new Date(
				new Date(item.deletedAt).getTime() +
					current.retentionDays * TRASH_DAY_MS,
			);
			if (!Number.isNaN(expires.getTime()))
				meta.push(
					h(
						"span",
						{ title: formatDateLong(expires) },
						t("trashExpiresIn", formatRelative(expires)),
					),
				);
		}
		const actions = canWrite()
			? h(
					"div",
					{ class: "trash-item-actions" },
					h(
						"button",
						{
							type: "button",
							class: "btn small",
							"aria-label": t("restoreItem", name),
							title: t("restoreItem", name),
							onclick: async () => {
								await restoreItems([item]);
								changed();
							},
						},
						icon("restore"),
						t("restore"),
					),
					h(
						"button",
						{
							type: "button",
							class: "btn small danger",
							"aria-label": t("deleteForeverItem", name),
							title: t("deleteForeverItem", name),
							onclick: async () => {
								const ok = await confirmDialog({
									title: t("deleteForever"),
									message: t("deleteForeverOne", name),
									confirmLabel: t("deleteForever"),
									danger: true,
								});
								if (!ok) return;
								try {
									await api.deleteTrash([item.id]);
									toast(t("deletedForeverOne", name), "success");
								} catch (err) {
									reportError(err);
								}
								changed();
							},
						},
						t("deleteForever"),
					),
				)
			: null;
		return h(
			"li",
			{ class: "trash-item" },
			h(
				"div",
				{ class: "trash-item-head" },
				icon(fileKind(name, Boolean(item.isDir))),
				h("span", { class: "trash-name", title: displayPath(item.path) }, name),
			),
			h("div", { class: "trash-meta" }, meta),
			actions,
		);
	}

	async function emptyAll() {
		const count = current.items.length;
		if (!count) return;
		const ok = await confirmDialog({
			title: t("emptyTrash"),
			message: t("emptyTrashMessage", count, formatSize(current.size)),
			confirmLabel: t("emptyTrash"),
			danger: true,
		});
		if (!ok) return;
		try {
			await api.emptyTrash();
			toast(t("trashEmptied"), "success");
		} catch (err) {
			reportError(err);
		}
		changed();
	}

	load();
}

// ---------------------------------------------------------------------------
// Preview

function openPreview(entry) {
	const items = visibleEntries().filter((e) => !e.isDir && previewKind(e.name));
	let index = Math.max(
		0,
		items.findIndex((e) => e.path === entry.path),
	);
	let seq = 0;

	const stage = h("div", { class: "preview-stage" });
	const counter = h("span", {
		class: "preview-counter",
		"aria-live": "polite",
	});
	const infoId = uid("preview-info");
	const info = h("dl", { id: infoId, class: "preview-info", hidden: true });
	const infoBtn = h(
		"button",
		{
			type: "button",
			class: "icon-btn preview-info-btn",
			"aria-label": t("details"),
			"aria-controls": infoId,
			"aria-expanded": "false",
			title: t("details"),
			onclick: () => {
				info.hidden = !info.hidden;
				infoBtn.setAttribute("aria-expanded", String(!info.hidden));
			},
		},
		icon("info"),
	);
	const shareBtn = canWrite()
		? h(
				"button",
				{
					type: "button",
					class: "icon-btn",
					"aria-label": t("share"),
					title: t("share"),
					onclick: () => shareEntry(items[index]),
				},
				icon("link"),
			)
		: null;
	const download = h(
		"a",
		{
			class: "icon-btn",
			download: "",
			"aria-label": t("download"),
			title: t("download"),
		},
		icon("download"),
	);
	const external = h(
		"a",
		{
			class: "icon-btn",
			target: "_blank",
			rel: "noopener noreferrer",
			"aria-label": t("openNewTab"),
			title: t("openNewTab"),
		},
		icon("external"),
	);
	const prev = h(
		"button",
		{
			type: "button",
			class: "preview-nav prev",
			"aria-label": t("previous"),
			title: t("previous"),
			onclick: () => show(index - 1),
		},
		icon("chevronLeft"),
	);
	const next = h(
		"button",
		{
			type: "button",
			class: "preview-nav next",
			"aria-label": t("next"),
			title: t("next"),
			onclick: () => show(index + 1),
		},
		icon("chevronRight"),
	);
	const titleText = h("span", { class: "preview-title" });
	// On touch screens the buttons go into a bar under the file, between
	// previous and next (see style.css), leaving the header to the name.
	const actionButtons = [infoBtn, shareBtn, external, download].filter(Boolean);
	const footActions = h("div", { class: "preview-actions" });
	const touchLayout = matchMedia(PREVIEW_TOUCH_LAYOUT);
	const placeActions = () => {
		if (touchLayout.matches) footActions.append(...actionButtons);
		else counter.after(...actionButtons);
	};

	// Browser back (also the edge swipe on phones) closes the preview, as
	// it looks like a page of its own, instead of changing the folder
	// behind it.
	let closedByHistory = false;
	const onPopState = () => {
		closedByHistory = true;
		// Also the dialogs opened from the preview (such as sharing).
		for (const d of [...document.querySelectorAll("dialog[open]")].reverse()) {
			if (d === dlg) break;
			d.close();
		}
		dlg.close();
	};
	history.pushState({ homefsPreview: true }, "");
	window.addEventListener("popstate", onPopState);

	const dlg = showDialog({
		title: titleText,
		className: "dialog-preview",
		headerExtras: [counter],
		body: [
			h("div", { class: "preview-wrap" }, prev, stage, footActions, next, info),
		],
		onClose: () => {
			touchLayout.removeEventListener("change", placeActions);
			window.removeEventListener("popstate", onPopState);
			if (!closedByHistory && history.state?.homefsPreview) history.back();
		},
	});

	placeActions();
	touchLayout.addEventListener("change", placeActions);

	// Swipe left or right to change the file. Touch events, as they are
	// delivered even when the browser pans. Not while zoomed in (the swipe
	// then pans), nor on media controls.
	let swipe = null;
	stage.addEventListener(
		"touchstart",
		(ev) => {
			const touch = ev.touches.length === 1 ? ev.touches[0] : null;
			swipe =
				touch && !ev.target.closest("video, audio")
					? { x: touch.clientX, y: touch.clientY }
					: null;
		},
		{ passive: true },
	);
	stage.addEventListener(
		"touchend",
		(ev) => {
			const start = swipe;
			swipe = null;
			const touch = ev.changedTouches[0];
			if (!start || !touch || ev.touches.length) return;
			if ((window.visualViewport?.scale ?? 1) > 1.01) return;
			const dx = touch.clientX - start.x;
			const dy = touch.clientY - start.y;
			if (Math.abs(dx) < 60 || Math.abs(dx) < 1.5 * Math.abs(dy)) return;
			const pre = stage.querySelector(".preview-text");
			if (pre && pre.scrollWidth > pre.clientWidth) return;
			show(index + (dx < 0 ? 1 : -1));
		},
		{ passive: true },
	);
	stage.addEventListener("touchcancel", () => {
		swipe = null;
	});

	dlg.addEventListener("keydown", (ev) => {
		const tag = ev.target.tagName;
		if (tag === "VIDEO" || tag === "AUDIO" || tag === "INPUT") return;
		if (ev.key === "ArrowLeft") {
			ev.preventDefault();
			show(index - 1);
		} else if (ev.key === "ArrowRight") {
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
		counter.textContent = items.length > 1 ? `${i + 1} / ${items.length}` : "";
		info.replaceChildren(
			h("dt", {}, t("name")),
			h("dd", {}, item.name),
			h("dt", {}, t("size")),
			h("dd", {}, formatSize(item.size)),
			h("dt", {}, t("modified")),
			h("dd", {}, formatDateLong(item.modTime)),
			h("dt", {}, t("folder")),
			h("dd", {}, displayPath(parentPath(item.path))),
		);
		download.href = api.downloadURL(item.path);
		external.href = url;
		prev.disabled = i === 0;
		next.disabled = i === items.length - 1;
		prev.hidden = next.hidden = items.length < 2;
		stage.dataset.kind = kind;

		const fallback = () => {
			if (my !== seq) return;
			stage.replaceChildren(previewFallback(item, t("previewFailed")));
		};
		switch (kind) {
			case "image": {
				const img = h("img", { src: url, alt: item.name, decoding: "async" });
				img.addEventListener("error", fallback);
				stage.replaceChildren(img);
				break;
			}
			case "video": {
				const video = h("video", {
					src: url,
					controls: true,
					preload: "metadata",
					playsinline: true,
				});
				video.addEventListener("error", fallback);
				stage.replaceChildren(video);
				break;
			}
			case "audio": {
				const audio = h("audio", {
					src: url,
					controls: true,
					preload: "metadata",
				});
				audio.addEventListener("error", fallback);
				stage.replaceChildren(
					h(
						"div",
						{ class: "preview-audio" },
						icon("audio", "preview-audio-icon"),
						audio,
					),
				);
				break;
			}
			case "pdf":
				// Embedding is blocked by X-Frame-Options/CSP; offer a new tab instead.
				stage.replaceChildren(previewFallback(item, t("pdfHint"), true));
				break;
			default: {
				const pre = h(
					"pre",
					{ class: "preview-text", tabindex: "0" },
					t("loading"),
				);
				stage.replaceChildren(pre);
				api
					.fetchText(item.path, item.size, TEXT_PREVIEW_LIMIT)
					.then(({ text, truncated }) => {
						if (my !== seq) return;
						pre.textContent = text;
						if (truncated)
							stage.append(
								h(
									"p",
									{ class: "preview-note" },
									t("previewTruncated", formatSize(TEXT_PREVIEW_LIMIT)),
								),
							);
					})
					.catch((err) => {
						if (my !== seq) return;
						stage.replaceChildren(previewFallback(item, errorMessage(err)));
					});
			}
		}
	}

	show(index);
}

function previewFallback(item, message, openLink = false) {
	return h(
		"div",
		{ class: "preview-fallback" },
		icon(fileKind(item.name, false), "status-icon"),
		h("p", {}, message),
		h(
			"div",
			{ class: "status-actions" },
			openLink
				? h(
						"a",
						{
							class: "btn primary",
							href: api.inlineURL(item.path),
							target: "_blank",
							rel: "noopener noreferrer",
						},
						icon("external"),
						t("openNewTab"),
					)
				: null,
			h(
				"a",
				{ class: "btn", href: api.downloadURL(item.path), download: "" },
				icon("download"),
				t("download"),
			),
		),
	);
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
	input.value = "";
	enqueue(files);
}

const hasFiles = (ev) =>
	Boolean(
		ev.dataTransfer &&
			Array.from(ev.dataTransfer.types || []).includes("Files"),
	);

function readEntries(reader) {
	return new Promise((resolve, reject) => reader.readEntries(resolve, reject));
}

async function walkEntry(entry, prefix, out) {
	if (entry.isFile) {
		try {
			const file = await new Promise((resolve, reject) =>
				entry.file(resolve, reject),
			);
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
	const items = Array.from(dataTransfer.items || []).filter(
		(item) => item.kind === "file",
	);
	const captured = items.map((item) => ({
		entry:
			typeof item.webkitGetAsEntry === "function"
				? item.webkitGetAsEntry()
				: null,
		file: item.getAsFile(),
	}));
	if (!captured.length) {
		for (const file of Array.from(dataTransfer.files || []))
			out.files.push({ file, relPath: file.name });
		return out;
	}
	for (const { entry, file } of captured) {
		if (entry) await walkEntry(entry, "", out);
		else if (file) out.files.push({ file, relPath: file.name });
	}
	return out;
}

async function handleDrop(ev) {
	const dir = state.search ? state.search.base : state.path;
	const { files, emptyDirs, failed } = await collectDropped(ev.dataTransfer);
	if (failed) toast(t("dropReadFailed", failed), "error");
	for (const d of emptyDirs) {
		try {
			await api.mkdir(joinPath(dir, d));
		} catch (err) {
			if (!(err instanceof api.APIError && err.status === 409))
				reportError(err, d);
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
	window.addEventListener("dragenter", (ev) => {
		if (!hasFiles(ev)) return;
		ev.preventDefault();
		if (!canWrite() || document.querySelector("dialog[open]")) return;
		depth++;
		el.dropText.textContent = t(
			"dropHere",
			displayPath(state.search ? state.search.base : state.path),
		);
		el.dropOverlay.hidden = false;
	});
	window.addEventListener("dragover", (ev) => {
		if (!hasFiles(ev)) return;
		ev.preventDefault(); // also stops the browser from opening dropped files
		ev.dataTransfer.dropEffect =
			canWrite() && !el.dropOverlay.hidden ? "copy" : "none";
	});
	window.addEventListener("dragleave", (ev) => {
		if (!hasFiles(ev)) return;
		depth--;
		if (depth <= 0) hide();
	});
	window.addEventListener("drop", (ev) => {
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
	if (target.tagName === "TEXTAREA" || target.tagName === "SELECT") return true;
	return (
		target.tagName === "INPUT" &&
		!["checkbox", "radio", "button"].includes(target.type)
	);
}

function handleKeydown(ev) {
	if (!state.user || el.mainView.hidden) return;
	if (document.querySelector("dialog[open]")) return; // dialogs handle their own keys
	if (isTypingTarget(ev.target)) return;
	const selection = selectedEntries();
	const mod = ev.ctrlKey || ev.metaKey;
	if (ev.key === "Delete" || (ev.key === "Backspace" && ev.metaKey)) {
		if (selection.length && canWrite()) {
			ev.preventDefault();
			deleteEntries(selection);
		}
	} else if (ev.key === "F2") {
		if (selection.length === 1 && canWrite()) {
			ev.preventDefault();
			renameEntry(selection[0]);
		}
	} else if (ev.key === "Escape") {
		if (state.selected.size) selectAll(false);
		else if (state.search) clearSearch();
	} else if (mod && ev.key.toLowerCase() === "a") {
		ev.preventDefault();
		selectAll(true);
	} else if (ev.key === "/" && !mod) {
		ev.preventDefault();
		el.searchInput.focus();
	}
}

// ---------------------------------------------------------------------------
// Wiring

function bindEvents() {
	el.loginForm.addEventListener("submit", handleLogin);
	el.licensesBtn.addEventListener("click", openLicensesDialog);
	setupUpdates(el.versionBtn);
	el.loginLicensesBtn.addEventListener("click", openLicensesDialog);
	// Go through go() like the breadcrumbs: when the hash already is "#/",
	// following the link fires no hashchange and would not clear a search.
	el.brandLink.addEventListener("click", (ev) => {
		if (ev.button !== 0 || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey)
			return;
		ev.preventDefault();
		go("");
	});

	el.uploadFilesBtn.addEventListener("click", () => el.fileInput.click());
	el.uploadFolderBtn.addEventListener("click", () => el.folderInput.click());
	if (!("webkitdirectory" in el.folderInput)) el.uploadFolderBtn.hidden = true;
	el.fileInput.addEventListener("change", () =>
		onFilesChosen(el.fileInput, false),
	);
	el.folderInput.addEventListener("change", () =>
		onFilesChosen(el.folderInput, true),
	);
	el.mkdirBtn.addEventListener("click", createFolder);
	el.refreshBtn.addEventListener("click", () => {
		refresh();
		loadUsage();
	});

	el.selDownload.addEventListener("click", () =>
		downloadEntries(selectedEntries()),
	);
	el.selShare.addEventListener("click", () => {
		const [entry] = selectedEntries();
		if (entry && !entry.isDir) shareEntry(entry);
	});
	el.sharesBtn.addEventListener("click", () => openSharesDialog());
	el.trashBtn.addEventListener("click", () => openTrashDialog());
	el.spaceOpenTrash.addEventListener("click", () => openTrashDialog());
	el.spaceDismiss.addEventListener("click", () => {
		state.spaceDismissed = true;
		el.spaceBanner.hidden = true;
	});
	el.configUsersDismiss.addEventListener("click", () => {
		state.configUsersDismissed = true;
		el.configUsersBanner.hidden = true;
	});
	el.accountBtn.addEventListener("click", openAccountMenu);
	el.configUsersRestart.addEventListener("click", requestRestart);
	el.breadcrumbs.addEventListener("scroll", updateCrumbFades, {
		passive: true,
	});
	new ResizeObserver(updateCrumbFades).observe(el.breadcrumbs);
	// The history entry of a closed preview, reached again with Forward:
	// there is no preview to show, so skip it.
	window.addEventListener("popstate", () => {
		if (
			history.state?.homefsPreview &&
			!document.querySelector("dialog.dialog-preview[open]")
		)
			history.back();
	});
	el.selRename.addEventListener("click", () => {
		const [entry] = selectedEntries();
		if (entry) renameEntry(entry);
	});
	el.selMove.addEventListener("click", () => moveEntries(selectedEntries()));
	el.selDelete.addEventListener("click", () =>
		deleteEntries(selectedEntries()),
	);
	el.selClear.addEventListener("click", () => selectAll(false));
	el.selectAll.addEventListener("change", () =>
		selectAll(el.selectAll.checked),
	);

	for (const btn of el.table.querySelectorAll(".sort-btn[data-sort]")) {
		btn.addEventListener("click", () => {
			const key = btn.dataset.sort;
			if (state.sort.key === key) {
				setSort({ key, dir: state.sort.dir === "asc" ? "desc" : "asc" });
			} else {
				setSort({ key, dir: key === "name" ? "asc" : "desc" });
			}
		});
	}
	el.sortMenuBtn.addEventListener("click", openSortSheet);

	el.searchForm.addEventListener("submit", (ev) => {
		ev.preventDefault();
		searchDebounced.cancel();
		const q = el.searchInput.value.trim();
		if (q) runSearch(q);
	});
	el.searchInput.addEventListener("input", () => {
		const q = el.searchInput.value.trim();
		if (!q) {
			if (state.search) clearSearch();
			else searchDebounced.cancel();
			return;
		}
		searchDebounced(q);
	});
	el.searchInput.addEventListener("keydown", (ev) => {
		if (ev.key === "Escape") {
			ev.preventDefault();
			clearSearch();
			el.searchInput.blur();
		}
	});
	el.searchClear.addEventListener("click", () => clearSearch());

	window.addEventListener("hashchange", () => {
		if (!state.user) return;
		clearSearch(false);
		loadDir(hashToPath());
	});
	document.addEventListener("keydown", handleKeydown);
	setupDragAndDrop();
}

async function boot() {
	document.documentElement.lang = lang;
	cacheElements();
	applyI18n(document);
	hydrateIcons(document);
	bindEvents();
	trackHeight(document.querySelector(".topbar"), "--topbar-h");
	trackHeight(el.selectionBar, "--selection-bar-h");
	trackHeight(el.uploadsPanel, "--uploads-h");
	api.onUnauthorized(() => {
		// After a self-update the restart ends every session on purpose; the
		// page reloads by itself once the server is back.
		if (state.user && !updateRestarting()) showLogin(t("sessionExpired"));
	});
	announceUpdate();
	try {
		onLoggedIn(await api.me());
	} catch (err) {
		showLogin(
			err instanceof api.APIError && err.status === 401
				? ""
				: errorMessage(err),
		);
	}
}

boot();
