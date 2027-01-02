// Version badge, update check and update.
//
// After sign-in the UI asks GET /api/version for the running and the latest
// published release and shows the running version in a badge in the top bar.
// While no newer release is known, clicking the badge asks the server to
// check again right away (POST /api/version/check). When a newer release
// exists, the badge changes its look and clicking it updates: admins of a
// server that can update itself confirm and start the update (POST
// /api/update), everyone else gets a dialog with a link to the release notes
// and how to update. The server then installs the update (itself, or through
// the privileged update helper of the bundled systemd units) and restarts,
// which signs everybody out; the page polls until the new server answers and
// reloads itself.

import * as api from "./api.js";
import { t } from "./i18n.js";
import { confirmDialog, showDialog, toast } from "./ui.js";
import { copyText, h, icon, sleep } from "./util.js";

const RELEASES_URL = "https://github.com/aethiopicuschan/homefs/releases/tag/";
const DOCKER_PULL = "docker pull aethiopicuschan/homefs:latest";
const UPDATED_STORAGE_KEY = "homefs.updatedTo";
// Set when the page reloads after a restart from the web UI ("1", or "kept"
// when sessions survived it).
const RESTARTED_STORAGE_KEY = "homefs.restarted";
// Set together with UPDATED_STORAGE_KEY when sessions survive the restart.
const KEPT_SESSION_STORAGE_KEY = "homefs.updatedKeptSession";
const POLL_INTERVAL = 2000;
// The bundled systemd units install the update in a separate helper that
// downloads the release before it restarts the server, so allow for a slow
// download.
const POLL_TIMEOUT = 5 * 60 * 1000;
const POLL_REQUEST_TIMEOUT = 5000;

// Same pattern as the server: a release tag such as v1.2.3 or v1.2.3-rc.1.
const RELEASE_RE = /^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/;

/** Reports whether v is a release tag such as v1.2.3 or v1.2.3-rc.1. */
export const isRelease = (v) => typeof v === "string" && RELEASE_RE.test(v);

const isNumeric = (s) => /^\d+$/.test(s);

/** Compares strings of ASCII digits by value, without overflowing. */
function compareNumeric(a, b) {
	const x = a.replace(/^0+/, "");
	const y = b.replace(/^0+/, "");
	if (x.length !== y.length) return x.length < y.length ? -1 : 1;
	return x < y ? -1 : x > y ? 1 : 0;
}

/** Compares prerelease suffixes; no suffix ranks above any suffix. */
function comparePrerelease(a, b) {
	if (a === b) return 0;
	if (a === "") return 1;
	if (b === "") return -1;
	const idsA = a.split(".");
	const idsB = b.split(".");
	for (let i = 0; i < Math.min(idsA.length, idsB.length); i++) {
		const x = idsA[i];
		const y = idsB[i];
		const numX = isNumeric(x);
		const numY = isNumeric(y);
		let c;
		if (numX && numY) c = compareNumeric(x, y);
		else if (numX) c = -1;
		else if (numY) c = 1;
		else c = x < y ? -1 : x > y ? 1 : 0;
		if (c !== 0) return c;
	}
	return Math.sign(idsA.length - idsB.length);
}

/**
 * Compares two release tags by semantic versioning precedence: -1, 0 or 1,
 * or null if either is not a release tag (e.g. "dev" or "").
 */
export function compareVersions(a, b) {
	if (!isRelease(a) || !isRelease(b)) return null;
	const split = (v) => {
		const dash = v.indexOf("-");
		return dash < 0 ? [v.slice(1), ""] : [v.slice(1, dash), v.slice(dash + 1)];
	};
	const [coreA, preA] = split(a);
	const [coreB, preB] = split(b);
	const partsA = coreA.split(".");
	const partsB = coreB.split(".");
	for (let i = 0; i < 3; i++) {
		const c = compareNumeric(partsA[i], partsB[i]);
		if (c !== 0) return c;
	}
	return comparePrerelease(preA, preB);
}

/** Reports whether latest is a release newer than the release current. */
export const isNewer = (latest, current) =>
	compareVersions(latest, current) === 1;

const str = (v) => (typeof v === "string" ? v : "");

const els = {};
let user = null; // {admin, selfUpdate, selfUpdateUnavailable, sessionsPersist}
let info = { current: "", latest: "", instance: "" };
let seq = 0;
let checking = false;
let restarting = false;

/** Wires the version badge of the top bar; call once at start-up. */
export function setupUpdates(versionEl) {
	els.badge = versionEl;
	els.version = versionEl.querySelector(".brand-version-text");
	els.badge.addEventListener("click", onBadgeClick);
}

/**
 * Reports whether the server is restarting after an update: the session is
 * then lost on purpose and the page reloads by itself.
 */
export const updateRestarting = () => restarting;

/** Reports whether an update can be installed or is in progress. */
const updatable = () =>
	isNewer(info.latest, info.current) || progress.phase !== "idle";

/** Shows info, and what a click does, in the version badge. */
function render() {
	const { current, latest } = info;
	const badge = els.badge;
	els.version.textContent = current;
	badge.hidden = current === "";
	const update = updatable();
	const busy =
		checking ||
		progress.phase === "installing" ||
		progress.phase === "restarting";
	// The tooltip has no title attribute, so that browsers do not show a
	// second, native one; the accessible name names the version too.
	let tip;
	let label;
	if (progress.phase === "timeout") {
		// A click shows the dialog with the details; it cannot start
		// another update.
		tip = t("versionUpdateStalled", latest);
		label = t("versionUpdateStalledLabel", current, latest);
	} else if (progress.phase !== "idle") {
		// A click shows the progress.
		tip = t("versionUpdating", latest);
		label = t("versionUpdatingLabel", current, latest);
	} else if (update) {
		tip = t("versionUpdate", latest);
		label = t("versionUpdateLabel", current, latest);
	} else if (checking) {
		tip = t("versionChecking");
		label = t("versionCheckingLabel", current);
	} else {
		tip = t("versionCheck");
		label = t("versionCheckLabel", current);
	}
	badge.dataset.tooltip = tip;
	badge.setAttribute("aria-label", label);
	badge.classList.toggle("has-update", update);
	badge.classList.toggle("is-busy", busy);
	badge.setAttribute("aria-busy", String(busy));
	// Not disabled while checking: a disabled button would lose the focus.
	badge.setAttribute("aria-disabled", String(checking));
	if (update) badge.setAttribute("aria-haspopup", "dialog");
	else badge.removeAttribute("aria-haspopup");
}

/**
 * Clicking the badge updates when a newer release exists (or shows the
 * progress of a running update), and checks for one otherwise.
 */
function onBadgeClick() {
	if (!updatable()) {
		checkNow();
		return;
	}
	if (progress.phase === "idle" && user?.admin && user.selfUpdate) {
		install(info.latest, { openDialog: true });
		return;
	}
	openUpdateDialog();
}

/**
 * Shows the version of the server for the signed-in user (me is the
 * /api/me response) in the badge, which shows whether a newer release
 * exists.
 */
export async function refreshVersion(me) {
	user = {
		admin: Boolean(me?.admin),
		selfUpdate: Boolean(me?.selfUpdate),
		selfUpdateUnavailable: str(me?.selfUpdateUnavailable),
		// Sessions are kept in Redis: a restart signs nobody out.
		sessionsPersist: Boolean(me?.sessionsPersist),
	};
	const mine = ++seq;
	let res;
	try {
		res = await api.version();
	} catch {
		// The version is informative only; leave the header as it is.
		return;
	}
	if (mine !== seq) return;
	info = versionInfo(res);
	render();
}

/** The fields of a /api/version answer. */
const versionInfo = (res) => ({
	current: str(res?.current),
	latest: str(res?.latest),
	instance: str(res?.instance),
});

/** Message for a failed POST /api/version/check. */
function checkError(err) {
	if (!(err instanceof api.APIError)) return t("errUnexpected");
	switch (err.status) {
		case 0:
			return t("errNetwork");
		case 409:
			return t("versionCheckDisabled");
		default:
			return t("versionCheckFailed");
	}
}

/**
 * Asks the server to look up the latest release now and reports the result
 * in a toast. The server asks GitHub at most once a minute and otherwise
 * answers with the last result, which is just as good here.
 */
async function checkNow() {
	if (checking || restarting) return;
	checking = true;
	render();
	const mine = ++seq;
	let res;
	try {
		res = await api.checkVersion();
	} catch (err) {
		checking = false;
		render();
		// A 401 shows the sign-in form instead.
		if (!(err instanceof api.APIError && err.status === 401))
			toast(checkError(err), "error");
		return;
	}
	checking = false;
	if (mine === seq) info = versionInfo(res);
	render();
	const { current, latest } = info;
	if (isNewer(latest, current)) toast(t("versionUpdateFound", latest), "info");
	else if (!isRelease(current) && isRelease(latest))
		toast(t("versionLatestRelease", latest), "info");
	else if (isRelease(latest)) toast(t("versionUpToDate", current), "success");
	else toast(t("versionCheckFailed"), "error");
}

/**
 * Shows a notice after the page reloaded because of an update or a
 * restart.
 */
export function announceUpdate() {
	let version = "";
	let kept = false;
	let restarted = "";
	try {
		version = sessionStorage.getItem(UPDATED_STORAGE_KEY) || "";
		kept = sessionStorage.getItem(KEPT_SESSION_STORAGE_KEY) === "1";
		restarted = sessionStorage.getItem(RESTARTED_STORAGE_KEY) || "";
		sessionStorage.removeItem(UPDATED_STORAGE_KEY);
		sessionStorage.removeItem(KEPT_SESSION_STORAGE_KEY);
		sessionStorage.removeItem(RESTARTED_STORAGE_KEY);
	} catch {
		return;
	}
	if (isRelease(version))
		toast(t(kept ? "updateDoneKept" : "updateDone", version), "success", {
			timeout: 10000,
		});
	else if (restarted)
		toast(
			t(restarted === "kept" ? "restartDoneKept" : "restartDone"),
			"success",
			{
				timeout: 10000,
			},
		);
}

function releaseLink(tag) {
	return h(
		"a",
		{
			class: "update-link",
			href: RELEASES_URL + encodeURIComponent(tag),
			target: "_blank",
			rel: "noopener noreferrer",
		},
		h("span", {}, t("updateReleaseNotes", tag)),
		icon("external"),
		h("span", { class: "visually-hidden" }, t("opensInNewTab")),
	);
}

/** Message for a failed POST /api/update. */
function updateError(err) {
	if (!(err instanceof api.APIError)) return t("errUnexpected");
	switch (err.status) {
		case 0:
			return t("errNetwork");
		case 403:
			return t("errForbidden");
		case 409:
			return t("updateConflict");
		case 501: {
			// The server explains why it cannot update itself.
			const reason = err.message.replace(/^update failed: /, "");
			return reason
				? `${t("updateUnsupported")} (${t("updateUnavailableReason", reason)})`
				: t("updateUnsupported");
		}
		case 502:
			return t("updateCheckFailed");
		default:
			return err.message.replace(/^update failed: /, "") || t("errServer");
	}
}

/**
 * Waits until the restarted server answers: with an answer for which
 * restarted(res) holds (e.g. the new version), or with 401 because sessions
 * do not survive a restart. Resolves to false after timeout ms. Every
 * request is aborted after POLL_REQUEST_TIMEOUT, so that a connection that
 * never answers (e.g. held by a proxy) cannot outlast the deadline.
 */
async function waitForRestart(restarted, timeout = POLL_TIMEOUT) {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		await sleep(POLL_INTERVAL);
		const left = deadline - Date.now();
		if (left <= 0) break;
		try {
			const res = await api.version({
				quiet: true,
				signal: AbortSignal.timeout(Math.min(POLL_REQUEST_TIMEOUT, left)),
			});
			if (restarted(res)) return true;
		} catch (err) {
			if (err instanceof api.APIError && err.status === 401) return true;
			// Not reachable yet, timed out, or a proxy error while it is down.
		}
	}
	return false;
}

// State of an update started from the dialog. It outlives the dialog, so
// that closing and reopening it shows the progress instead of offering to
// start another update.
//
// phase: "idle", "installing" (POST /api/update pending), "restarting"
// (installed or handed to the update helper; waiting for the new server) or "timeout" (it did not answer in time).
const progress = { phase: "idle", status: null, statusEl: null };

/** Shows progress.status in the open dialog, if any. */
function renderStatus() {
	const el = progress.statusEl;
	if (!el?.isConnected) return;
	const st = progress.status;
	el.classList.toggle("is-error", st?.kind === "error");
	if (!st) {
		el.replaceChildren();
		return;
	}
	const extra = st.reload
		? h(
				"button",
				{
					type: "button",
					class: "btn small",
					onclick: () => location.reload(),
				},
				icon("refresh"),
				t("reload"),
			)
		: null;
	// replaceChildren would insert a null as the text "null".
	el.replaceChildren(
		st.kind === "busy"
			? h("span", { class: "spinner small", "aria-hidden": "true" })
			: icon("alert"),
		h("span", {}, st.text),
		...(extra ? [extra] : []),
	);
}

/**
 * Records and shows the progress. kind is "busy" (with a spinner) or
 * "error"; reload adds a button that reloads the page.
 */
function setStatus(kind, text, reload = false) {
	progress.status = { kind, text, reload };
	renderStatus();
}

// Called when the phase changes: the "Update now" button of the open
// dialog is only usable while no update runs.
let syncDialog = () => {};

/** Records a new phase and shows it in the badge and the open dialog. */
function setPhase(phase) {
	progress.phase = phase;
	render();
	syncDialog();
}

/**
 * Installs the update to latest after asking for confirmation. The update
 * dialog shows the progress; openDialog opens it once the update starts
 * (when it was started from the badge rather than from the dialog).
 */
async function install(latest, { openDialog = false } = {}) {
	if (progress.phase !== "idle") return;
	const ok = await confirmDialog({
		title: t("updateConfirmTitle", latest),
		message: t(
			user?.sessionsPersist
				? "updateConfirmMessageKept"
				: "updateConfirmMessage",
		),
		confirmLabel: t("updateNow"),
		danger: true,
	});
	if (!ok || progress.phase !== "idle") return;
	setStatus("busy", t("updateInstalling", latest));
	setPhase("installing");
	if (openDialog) openUpdateDialog();
	let version;
	try {
		const res = await api.update();
		version = str(res?.version) || latest;
	} catch (err) {
		const message = t("updateFailed", updateError(err));
		setStatus("error", message);
		setPhase("idle");
		toast(message, "error");
		return;
	}
	restarting = true;
	setPhase("restarting");
	try {
		sessionStorage.setItem(UPDATED_STORAGE_KEY, version);
		if (user?.sessionsPersist)
			sessionStorage.setItem(KEPT_SESSION_STORAGE_KEY, "1");
	} catch {
		// Only the notice after the reload is lost.
	}
	setStatus("busy", t("updateRestarting", version));
	if (await waitForRestart((res) => str(res?.current) === version)) {
		setStatus("busy", t("updateReloading"));
		location.reload();
		return;
	}
	// Give up waiting: from now on an expired session shows the sign-in
	// form again, and no "updated" notice is shown after a reload.
	restarting = false;
	setPhase("timeout");
	try {
		sessionStorage.removeItem(UPDATED_STORAGE_KEY);
		sessionStorage.removeItem(KEPT_SESSION_STORAGE_KEY);
	} catch {
		// Nothing to clean up.
	}
	setStatus("error", t("updateTimeout"), true);
	toast(t("updateTimeout"), "error");
	progress.statusEl?.querySelector("button")?.focus();
}

/** A command in a code block, with a button that copies it. */
function commandLine(command) {
	const pre = h("pre", { class: "update-command" }, command);
	let timer = 0;
	const button = h(
		"button",
		{
			type: "button",
			class: "icon-btn small",
			"aria-label": t("copyCommand"),
			title: t("copyCommand"),
			onclick: async () => {
				const ok = await copyText(command, pre);
				clearTimeout(timer);
				button.classList.toggle("copied", ok);
				button.replaceChildren(icon(ok ? "check" : "copy"));
				toast(
					ok ? t("copied") : t("copyCommandFailed"),
					ok ? "success" : "error",
				);
				timer = setTimeout(() => {
					button.classList.remove("copied");
					button.replaceChildren(icon("copy"));
				}, 2500);
			},
		},
		icon("copy"),
	);
	return h("div", { class: "update-command-line" }, pre, button);
}

/** Opens the update dialog. Does nothing while it is already open. */
function openUpdateDialog() {
	const open = document.querySelector("dialog.dialog-update[open]");
	if (open) return open;
	if (!updatable()) return null;
	const { current, latest } = info;

	// A live region that stays in the accessibility tree (it is only
	// collapsed while empty), so that its first message is announced too.
	const statusEl = h("div", {
		class: "update-status",
		role: "status",
		"aria-live": "polite",
		tabindex: "-1",
	});
	if (progress.phase === "idle") progress.status = null;
	progress.statusEl = statusEl;

	const body = [
		h("p", { class: "dialog-message" }, t("updateMessage", latest, current)),
		h("p", { class: "update-link-line" }, releaseLink(latest)),
	];
	const closeBtn = h(
		"button",
		{ type: "button", class: "btn ghost", onclick: () => dlg.close() },
		t("close"),
	);
	const actions = [closeBtn];
	let updateBtn = null;

	if (user?.admin && (user.selfUpdate || progress.phase !== "idle")) {
		body.push(
			h(
				"p",
				{ class: "update-note" },
				t(
					user?.sessionsPersist ? "updateRestartNoteKept" : "updateRestartNote",
				),
			),
			statusEl,
		);
		updateBtn = h(
			"button",
			{ type: "submit", class: "btn primary" },
			icon("download"),
			h("span", {}, t("updateNow")),
		);
		actions.push(updateBtn);
	} else if (user?.admin) {
		body.push(
			h("p", { class: "update-note" }, t("updateManual")),
			commandLine(DOCKER_PULL),
		);
		if (user.selfUpdateUnavailable)
			body.push(
				h(
					"p",
					{ class: "update-reason" },
					t("updateUnavailableReason", user.selfUpdateUnavailable),
				),
			);
	} else {
		body.push(h("p", { class: "update-note" }, t("updateAskAdmin")));
	}

	const sync = () => {
		if (!updateBtn?.isConnected) return;
		const idle = progress.phase === "idle";
		if (!idle && document.activeElement === updateBtn) {
			// Keep the focus in the dialog (a disabled button loses it) and
			// on the progress, so that it is read out.
			statusEl.focus();
		}
		updateBtn.disabled = !idle;
	};

	const dlg = showDialog({
		title: t("updateTitle"),
		className: "dialog-small dialog-update",
		body,
		actions,
		onSubmit: () => {
			if (updateBtn && progress.phase === "idle") install(latest);
		},
		onClose: () => {
			if (progress.statusEl === statusEl) progress.statusEl = null;
			if (syncDialog === sync) syncDialog = () => {};
		},
		initialFocus: () => {
			if (progress.phase !== "idle") return statusEl;
			return updateBtn || closeBtn;
		},
	});
	syncDialog = sync;
	sync();
	// Only now, as renderStatus skips elements that are not in the page.
	renderStatus();
	return dlg;
}

// A restart only stops and starts the process, which takes seconds.
const RESTART_TIMEOUT = 60 * 1000;

/**
 * Asks for confirmation and restarts the server (admins only), e.g. to apply
 * changes to the configuration file. uploading tells that uploads are in
 * progress, which the restart cancels. The page reloads once the new
 * process answers.
 */
export async function restartServer({ uploading = false } = {}) {
	if (restarting || progress.phase !== "idle") return;
	const kept = Boolean(user?.sessionsPersist);
	const ok = await confirmDialog({
		title: t("restartTitle"),
		message: [
			t(kept ? "restartConfirmMessageKept" : "restartConfirmMessage"),
			uploading ? t("restartUploading") : "",
		]
			.filter(Boolean)
			.join(" "),
		confirmLabel: t("restartNow"),
		danger: true,
	});
	if (!ok || restarting) return;
	let before;
	try {
		before = str((await api.restart())?.instance) || info.instance;
	} catch (err) {
		// A 401 shows the sign-in form instead.
		if (err instanceof api.APIError && err.status === 409) {
			// The server refused because it would not start again, e.g.
			// after a mistake in the edited configuration file.
			toast(t("restartRefused", restartError(err)), "error", {
				timeout: 20000,
			});
		} else if (!(err instanceof api.APIError && err.status === 401)) {
			toast(t("restartFailed", restartError(err)), "error");
		}
		return;
	}
	restarting = true;
	const waiting = toast(t("restartWaiting"), "info", {
		timeout: RESTART_TIMEOUT,
	});
	try {
		sessionStorage.setItem(RESTARTED_STORAGE_KEY, kept ? "kept" : "1");
	} catch {
		// Only the notice after the reload is lost.
	}
	const back = await waitForRestart(
		(res) => str(res?.instance) !== "" && str(res?.instance) !== before,
		RESTART_TIMEOUT,
	);
	if (back) {
		location.reload();
		return;
	}
	restarting = false;
	waiting?.dismiss();
	try {
		sessionStorage.removeItem(RESTARTED_STORAGE_KEY);
	} catch {
		// Nothing to clean up.
	}
	toast(t("restartTimeout"), "error", {
		action: { label: t("reload"), run: () => location.reload() },
	});
}

/** Message for a failed POST /api/restart. */
function restartError(err) {
	if (!(err instanceof api.APIError)) return t("errUnexpected");
	switch (err.status) {
		case 0:
			return t("errNetwork");
		case 403:
			return t("errForbidden");
		case 409:
			return (
				err.message.replace(
					/^not restarting, the server would not start again: /,
					"",
				) || t("errServer")
			);
		case 501:
			return err.message.replace(/^cannot restart: /, "") || t("errServer");
		default:
			return err.message || t("errServer");
	}
}
