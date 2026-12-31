// Version display and update notice.
//
// After sign-in the UI asks GET /api/version for the running and the latest
// published release. When a newer release exists, a small notice next to the
// version opens a dialog with a link to the release notes and, for admins of
// a server that can update itself, an "Update now" button (POST /api/update).
// The server then installs the update (itself, or through the privileged
// update helper of the bundled systemd units) and restarts, which signs
// everybody out; the page polls until the new server answers and reloads
// itself.

import * as api from "./api.js";
import { t } from "./i18n.js";
import { confirmDialog, showDialog, toast } from "./ui.js";
import { h, icon, sleep } from "./util.js";

const REPOSITORY_URL = "https://github.com/aethiopicuschan/homefs";
const RELEASES_URL = `${REPOSITORY_URL}/releases/tag/`;
const DOCKER_PULL = "docker pull aethiopicuschan/homefs:latest";
const UPDATED_STORAGE_KEY = "homefs.updatedTo";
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
let user = null; // {admin, selfUpdate, selfUpdateUnavailable}
let info = { current: "", latest: "" };
let seq = 0;
let restarting = false;

/**
 * Wires the version label and the update notice; call once at start-up
 * with the elements of the top bar.
 */
export function setupUpdates({ brandEl, noticeEl }) {
	// Built here because the markup must not name external URLs (see
	// web/embed_test.go). The version opens the repository of HomeFS.
	els.version = h("span");
	els.versionLink = h(
		"a",
		{
			class: "brand-version",
			href: REPOSITORY_URL,
			target: "_blank",
			rel: "noopener noreferrer",
			title: t("sourceRepository"),
			hidden: true,
		},
		els.version,
		h(
			"span",
			{ class: "visually-hidden" },
			`, ${t("sourceRepository")} ${t("opensInNewTab")}`,
		),
	);
	brandEl.append(els.versionLink);
	els.notice = noticeEl;
	els.notice.addEventListener("click", openUpdateDialog);
}

/**
 * Reports whether the server is restarting after an update: the session is
 * then lost on purpose and the page reloads by itself.
 */
export const updateRestarting = () => restarting;

/**
 * Shows the version of the server for the signed-in user (me is the
 * /api/me response) and the update notice when a newer release exists.
 */
export async function refreshVersion(me) {
	user = {
		admin: Boolean(me?.admin),
		selfUpdate: Boolean(me?.selfUpdate),
		selfUpdateUnavailable: str(me?.selfUpdateUnavailable),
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
	info = { current: str(res?.current), latest: str(res?.latest) };
	els.version.textContent = info.current;
	els.versionLink.hidden = info.current === "";
	const newer = isNewer(info.latest, info.current);
	els.notice.hidden = !newer;
	if (newer) {
		// The text is the accessible name, also where it is visually hidden.
		const text = t("updateAvailable", info.latest);
		els.notice.title = text;
		els.notice.querySelector(".update-pill-text").textContent = text;
	}
}

/** Shows a notice after the page reloaded because of an update. */
export function announceUpdate() {
	let version = "";
	try {
		version = sessionStorage.getItem(UPDATED_STORAGE_KEY) || "";
		sessionStorage.removeItem(UPDATED_STORAGE_KEY);
	} catch {
		return;
	}
	if (isRelease(version)) toast(t("updateDone", version), "success", 10000);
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
 * Waits until the restarted server answers: with the new version, or with
 * 401 because sessions do not survive a restart. Resolves to false on
 * timeout. Every request is aborted after POLL_REQUEST_TIMEOUT, so that a
 * connection that never answers (e.g. held by a proxy) cannot outlast the
 * deadline.
 */
async function waitForRestart(version) {
	const deadline = Date.now() + POLL_TIMEOUT;
	while (Date.now() < deadline) {
		await sleep(POLL_INTERVAL);
		const left = deadline - Date.now();
		if (left <= 0) break;
		try {
			const res = await api.version({
				quiet: true,
				signal: AbortSignal.timeout(Math.min(POLL_REQUEST_TIMEOUT, left)),
			});
			if (str(res?.current) === version) return true;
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
	el.replaceChildren(
		st.kind === "busy"
			? h("span", { class: "spinner small", "aria-hidden": "true" })
			: icon("alert"),
		h("span", {}, st.text),
		extra,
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

/** Installs the update to latest; the dialog shows the progress. */
async function install(latest) {
	if (progress.phase !== "idle") return;
	const ok = await confirmDialog({
		title: t("updateConfirmTitle", latest),
		message: t("updateConfirmMessage"),
		confirmLabel: t("updateNow"),
		danger: true,
	});
	if (!ok || progress.phase !== "idle") return;
	progress.phase = "installing";
	setStatus("busy", t("updateInstalling", latest));
	syncDialog();
	let version;
	try {
		const res = await api.update();
		version = str(res?.version) || latest;
	} catch (err) {
		progress.phase = "idle";
		const message = t("updateFailed", updateError(err));
		setStatus("error", message);
		syncDialog();
		toast(message, "error");
		return;
	}
	progress.phase = "restarting";
	restarting = true;
	try {
		sessionStorage.setItem(UPDATED_STORAGE_KEY, version);
	} catch {
		// Only the notice after the reload is lost.
	}
	setStatus("busy", t("updateRestarting", version));
	if (await waitForRestart(version)) {
		setStatus("busy", t("updateReloading"));
		location.reload();
		return;
	}
	// Give up waiting: from now on an expired session shows the sign-in
	// form again, and no "updated" notice is shown after a reload.
	progress.phase = "timeout";
	restarting = false;
	try {
		sessionStorage.removeItem(UPDATED_STORAGE_KEY);
	} catch {
		// Nothing to clean up.
	}
	setStatus("error", t("updateTimeout"), true);
	toast(t("updateTimeout"), "error");
	progress.statusEl?.querySelector("button")?.focus();
}

/** Opens the update dialog. Does nothing while it is already open. */
export function openUpdateDialog() {
	const open = document.querySelector("dialog.dialog-update[open]");
	if (open) return open;
	const { current, latest } = info;
	if (!isNewer(latest, current) && progress.phase === "idle") return null;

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
	renderStatus();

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
			h("p", { class: "update-note" }, t("updateRestartNote")),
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
			h("pre", { class: "update-command" }, DOCKER_PULL),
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
	return dlg;
}
