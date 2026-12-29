// Public share page: shows one shared file and lets anyone with the link
// download it, after entering the password when the link has one.
//
// The page is also served by the public-only listener, which offers nothing
// but /share/<id>/* and the static files this page needs. Keep the imports to
// i18n.js and util.js: every module imported here must be served there too.
// All URLs are derived from location.pathname so the page keeps working
// below a reverse proxy path prefix.

import { lang, t } from "./i18n.js";
import {
	fileKind,
	formatDate,
	formatDateLong,
	formatRelative,
	formatSize,
	h,
	icon,
} from "./util.js";

const TEXT_PREVIEW_LIMIT = 512 * 1024;
const PREVIEW_KINDS = new Set(["image", "video", "audio", "pdf", "text"]);

class HTTPError extends Error {
	constructor(status) {
		super(`HTTP ${status}`);
		this.name = "HTTPError";
		this.status = status;
	}
}

/**
 * Endpoint URLs for the share page at pathname (".../share/<id>"), or null
 * when the path does not name a share.
 */
export function shareEndpoints(pathname) {
	const m = /^(.*\/share\/)([^/]+)\/?$/.exec(pathname);
	if (!m) return null;
	const base = m[1] + m[2];
	return {
		id: m[2],
		info: `${base}/info`,
		unlock: `${base}/unlock`,
		download: `${base}/download`,
		inline: `${base}/download?inline=1`,
	};
}

/** Remaining downloads from the info response: null means unlimited. */
export function remainingFrom(info) {
	const r = info?.remainingDownloads;
	if (r === null || r === undefined) return null;
	return Math.max(0, Math.floor(Number(r)) || 0);
}

async function send(url, init = {}) {
	try {
		return await fetch(url, {
			credentials: "same-origin",
			cache: "no-store",
			...init,
		});
	} catch {
		throw new HTTPError(0);
	}
}

async function fetchInfo(urls) {
	const res = await send(urls.info, {
		headers: { Accept: "application/json" },
	});
	if (!res.ok) throw new HTTPError(res.status);
	return res.json();
}

async function postUnlock(urls, password) {
	const res = await send(urls.unlock, {
		method: "POST",
		headers: {
			"X-HomeFS-Request": "1",
			"Content-Type": "application/json",
			Accept: "application/json",
		},
		body: JSON.stringify({ password }),
	});
	if (!res.ok) throw new HTTPError(res.status);
}

async function fetchText(urls, size) {
	const headers = {};
	const truncated = size > TEXT_PREVIEW_LIMIT;
	// A range on an empty file yields 416, so only ask for one when needed.
	if (truncated) headers.Range = `bytes=0-${TEXT_PREVIEW_LIMIT - 1}`;
	const res = await send(urls.inline, { headers });
	if (!res.ok) throw new HTTPError(res.status);
	const buf = await res.arrayBuffer();
	const bytes = new Uint8Array(
		buf,
		0,
		Math.min(buf.byteLength, TEXT_PREVIEW_LIMIT),
	);
	return {
		text: new TextDecoder("utf-8").decode(bytes),
		truncated: truncated || buf.byteLength > TEXT_PREVIEW_LIMIT,
	};
}

function errorText(err) {
	switch (err instanceof HTTPError ? err.status : -1) {
		case 0:
			return t("errNetwork");
		case 404:
			return t("linkUnavailable");
		case 429:
			return t("errTooMany");
		default:
			return t("errUnexpected");
	}
}

const page = {
	urls: null,
	body: null,
};

function setTitle(text) {
	document.title = text ? `${text} – HomeFS` : "HomeFS";
}

function renderLoading() {
	page.body.replaceChildren(
		h(
			"div",
			{ class: "share-status", role: "status" },
			h("span", { class: "spinner", "aria-hidden": "true" }),
			h("span", { class: "visually-hidden" }, t("loading")),
		),
	);
}

function renderError(err) {
	const status = err instanceof HTTPError ? err.status : -1;
	const unavailable = status === 404;
	const title = h(
		"h1",
		{ class: "status-title", tabindex: "-1" },
		unavailable ? t("linkUnavailableTitle") : errorText(err),
	);
	page.body.replaceChildren(
		h(
			"div",
			{ class: "share-status", role: "alert" },
			icon(unavailable ? "link" : "alert", "status-icon"),
			title,
			unavailable
				? h("p", { class: "status-hint" }, t("linkUnavailable"))
				: null,
			unavailable
				? null
				: h(
						"div",
						{ class: "status-actions" },
						h(
							"button",
							{ type: "button", class: "btn", onclick: () => load() },
							icon("refresh"),
							t("retry"),
						),
					),
		),
	);
	setTitle(t("linkUnavailableTitle"));
	title.focus();
}

async function load({ afterUnlock = false } = {}) {
	if (!page.body.querySelector(".share-file-head")) renderLoading();
	let info;
	try {
		info = await fetchInfo(page.urls);
	} catch (err) {
		renderError(err);
		return;
	}
	renderInfo(info, { afterUnlock });
}

function prop(label, value, title) {
	return [h("dt", {}, label), h("dd", { title }, value)];
}

function passwordInput(id) {
	const input = h("input", {
		id,
		class: "input",
		type: "password",
		autocomplete: "current-password",
		spellcheck: "false",
		required: true,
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
				const show = input.type === "password";
				input.type = show ? "text" : "password";
				toggle.setAttribute("aria-pressed", String(show));
				toggle.title = show ? t("hidePassword") : t("showPassword");
				toggle.replaceChildren(icon(show ? "eyeOff" : "eye"));
			},
		},
		icon("eye"),
	);
	return { input, node: h("div", { class: "input-group" }, input, toggle) };
}

function unlockForm({ failed }) {
	const pw = passwordInput("share-password");
	const error = h(
		"p",
		{ id: "share-password-error", class: "field-error", role: "alert" },
		failed ? t("unlockFailed") : "",
	);
	pw.input.setAttribute("aria-describedby", "share-password-error");
	const submit = h(
		"button",
		{ type: "submit", class: "btn primary" },
		icon("lock"),
		t("unlock"),
	);
	pw.input.addEventListener("input", () => {
		error.textContent = "";
		pw.input.removeAttribute("aria-invalid");
	});
	let busy = false;
	const fail = (message) => {
		error.textContent = message;
		pw.input.setAttribute("aria-invalid", "true");
		pw.input.select();
		pw.input.focus();
	};
	const form = h(
		"form",
		{
			class: "share-unlock",
			method: "post",
			novalidate: true,
			onsubmit: async (ev) => {
				ev.preventDefault();
				if (busy) return;
				const password = pw.input.value;
				if (!password) {
					fail(t("errPasswordEmpty"));
					return;
				}
				busy = true;
				submit.disabled = true;
				try {
					await postUnlock(page.urls, password);
				} catch (err) {
					busy = false;
					submit.disabled = false;
					const status = err instanceof HTTPError ? err.status : -1;
					if (status === 404) renderError(err);
					else if (status === 401) fail(t("errWrongPassword"));
					else fail(errorText(err));
					return;
				}
				await load({ afterUnlock: true });
			},
		},
		h("p", { class: "share-note" }, t("unlockHint")),
		h(
			"div",
			{ class: "field" },
			h("label", { for: "share-password" }, t("password")),
			pw.node,
			error,
		),
		h("div", { class: "share-actions" }, submit),
	);
	return { form, focus: () => pw.input.focus() };
}

function renderInfo(info, { afterUnlock }) {
	const name = String(info?.name ?? "");
	const size = Number(info?.size) || 0;
	const kind = fileKind(name, false);
	const previewable = PREVIEW_KINDS.has(info?.previewable)
		? info.previewable
		: "";
	const locked = Boolean(info?.hasPassword) && !info?.unlocked;
	let remaining = remainingFrom(info);

	// Until the link is unlocked the server withholds the file details
	// (name, size, dates), so show nothing but the password form.
	if (locked) {
		const lockedHeading = h(
			"h1",
			{ class: "share-name", tabindex: "-1" },
			t("shareProtected"),
		);
		const unlock = unlockForm({ failed: afterUnlock });
		setTitle(t("shareProtected"));
		page.body.replaceChildren(
			h(
				"div",
				{ class: "share-file-head" },
				h("span", { class: "file-icon" }, icon("lock")),
				h(
					"div",
					{},
					h("p", { class: "share-kicker" }, t("sharedFile")),
					lockedHeading,
				),
			),
			unlock.form,
		);
		unlock.focus();
		return;
	}

	const heading = h("h1", { class: "share-name", tabindex: "-1" }, name);
	const head = h(
		"div",
		{ class: "share-file-head" },
		h("span", { class: `file-icon kind-${kind}` }, icon(kind)),
		h("div", {}, h("p", { class: "share-kicker" }, t("sharedFile")), heading),
	);

	const remainingValue = h("span", {});
	const updateRemaining = () => {
		remainingValue.textContent =
			remaining === 0 ? t("noDownloadsRemaining") : String(remaining);
	};
	if (remaining !== null) updateRemaining();
	const props = h(
		"dl",
		{ class: "share-props" },
		prop(t("size"), formatSize(size)),
		prop(
			t("modified"),
			formatDate(info?.modTime),
			formatDateLong(info?.modTime),
		),
		prop(
			t("expires"),
			info?.expiresAt
				? `${formatDate(info.expiresAt)} (${formatRelative(info.expiresAt)})`
				: t("shareNoExpiry"),
			info?.expiresAt ? formatDateLong(info.expiresAt) : null,
		),
		remaining === null ? null : prop(t("remainingDownloads"), remainingValue),
	);

	setTitle(name);

	const preview = h("div", { class: "share-preview", hidden: true });
	const note = h("p", { class: "share-note", role: "status" });
	const download = h(
		"a",
		{ class: "btn primary", href: page.urls.download, download: "" },
		icon("download"),
		t("download"),
	);
	const previewBtn = previewable
		? previewable === "pdf"
			? h(
					"a",
					{
						class: "btn",
						href: page.urls.inline,
						target: "_blank",
						rel: "noopener noreferrer",
					},
					icon("external"),
					t("openNewTab"),
				)
			: h("button", { type: "button", class: "btn" }, icon("eye"), t("preview"))
		: null;

	// The server counts every download that starts at the first byte, and
	// previews are downloads too. Count locally as soon as a request starts,
	// then ask the server for the real number shortly afterwards: media
	// players may fetch the file again, and an exhausted link answers 404
	// like an unknown one.
	const setRemaining = (n) => {
		if (remaining === null) return;
		remaining = Math.max(0, n);
		updateRemaining();
		const done = remaining === 0;
		for (const el of [download, previewBtn]) {
			if (!el) continue;
			if (done) {
				el.removeAttribute("href");
				el.setAttribute("aria-disabled", "true");
			} else {
				if (el instanceof HTMLAnchorElement)
					el.href = el === download ? page.urls.download : page.urls.inline;
				el.removeAttribute("aria-disabled");
			}
			if (el instanceof HTMLButtonElement) el.disabled = done;
		}
		if (done) note.textContent = t("noDownloadsRemaining");
		else if (previewBtn) note.textContent = t("previewCounts");
		else note.textContent = "";
	};
	const consume = () => {
		if (remaining !== null) setRemaining(remaining - 1);
	};
	let refreshTimer = 0;
	const refreshSoon = (delay = 1500) => {
		if (remaining === null) return;
		clearTimeout(refreshTimer);
		refreshTimer = setTimeout(async () => {
			try {
				setRemaining(remainingFrom(await fetchInfo(page.urls)) ?? 0);
			} catch (err) {
				if (err instanceof HTTPError && err.status === 404) setRemaining(0);
			}
		}, delay);
	};
	download.addEventListener("click", (ev) => {
		if (remaining === 0) {
			ev.preventDefault();
			return;
		}
		consume();
		refreshSoon();
	});
	if (previewBtn) {
		previewBtn.addEventListener("click", (ev) => {
			if (remaining === 0) {
				ev.preventDefault();
				return;
			}
			if (previewable === "pdf") {
				consume();
				refreshSoon();
				return;
			}
			previewBtn.hidden = true;
			showPreview(preview, previewable, {
				name,
				size,
				limited: remaining !== null,
				// Images and text are fetched at once, media only once
				// playback starts.
				onFetch: consume,
				onFetched: () => refreshSoon(0),
			});
		});
	}
	if (remaining === 0) setRemaining(0);
	else if (remaining !== null && previewBtn)
		note.textContent = t("previewCounts");

	page.body.replaceChildren(
		head,
		props,
		h("div", { class: "share-actions" }, download, previewBtn),
		note,
		preview,
	);
	if (afterUnlock) heading.focus();

	// Unlimited links can afford to show the preview right away.
	if (previewBtn && remaining === null && previewable !== "pdf") {
		previewBtn.hidden = true;
		showPreview(preview, previewable, { name, size, limited: false });
	}
}

function previewFailed(container, message) {
	container.replaceChildren(
		h(
			"div",
			{ class: "preview-fallback" },
			icon("alert", "status-icon"),
			h("p", {}, message),
		),
	);
}

/**
 * Shows the preview of the shared file in container. onFetch is called when
 * the file starts to be fetched, onFetched when (part of) it was received.
 */
function showPreview(
	container,
	kind,
	{ name, size, limited, onFetch = () => {}, onFetched = () => {} },
) {
	container.hidden = false;
	const url = page.urls.inline;
	const fail = () => {
		previewFailed(container, t("previewFailed"));
		onFetched();
	};
	switch (kind) {
		case "image": {
			const img = h("img", { src: url, alt: name, decoding: "async" });
			img.addEventListener("load", onFetched);
			img.addEventListener("error", fail);
			onFetch();
			container.replaceChildren(img);
			break;
		}
		case "video":
		case "audio": {
			const media = h(kind, {
				src: url,
				controls: true,
				// Limited links: fetch nothing until the user presses play.
				preload: limited ? "none" : "metadata",
				playsinline: kind === "video",
			});
			media.addEventListener("error", fail);
			// With preload=none nothing is fetched before the first play.
			// Players may fetch the file again later (e.g. replaying from
			// the start counts again), so check with the server whenever
			// data arrives or playback ends.
			if (limited) media.addEventListener("play", onFetch, { once: true });
			else onFetch();
			for (const ev of ["loadeddata", "ended"])
				media.addEventListener(ev, onFetched);
			container.replaceChildren(media);
			break;
		}
		default: {
			const pre = h(
				"pre",
				{ class: "preview-text", tabindex: "0" },
				t("loading"),
			);
			container.replaceChildren(pre);
			onFetch();
			fetchText(page.urls, size)
				.then(({ text, truncated }) => {
					onFetched();
					pre.textContent = text;
					if (truncated)
						container.append(
							h(
								"p",
								{ class: "preview-note" },
								t("previewTruncated", formatSize(TEXT_PREVIEW_LIMIT)),
							),
						);
				})
				.catch((err) => {
					if (err instanceof HTTPError && err.status === 404) renderError(err);
					else previewFailed(container, errorText(err));
				});
		}
	}
}

function boot() {
	document.documentElement.lang = lang;
	page.body = document.getElementById("share-body");
	if (!page.body) return;
	page.urls = shareEndpoints(location.pathname);
	if (!page.urls) {
		renderError(new HTTPError(404));
		return;
	}
	load();
}

if (typeof document !== "undefined") boot();
