// "Open source licenses" dialog: the software compiled into HomeFS with its
// license texts, as listed by GET /api/licenses. The texts are data: they are
// only ever inserted as text, never parsed as markup.

import * as api from "./api.js";
import { t } from "./i18n.js";
import { showDialog } from "./ui.js";
import { h, icon } from "./util.js";

// Promise of the module list, kept once it loaded: the list is fixed for the
// lifetime of the server binary.
let cache = null;

/** Fetches the module list once; failed attempts are not cached. */
function loadModules() {
	if (!cache) {
		cache = api.licenses().then((res) => {
			if (!Array.isArray(res?.modules)) throw new Error("invalid response");
			return res.modules;
		});
		cache.catch(() => {
			cache = null;
		});
	}
	return cache;
}

const str = (v) => (typeof v === "string" ? v : "");

/** Returns url if it is an absolute https URL, "" otherwise. */
function safeURL(url) {
	try {
		return new URL(url).protocol === "https:" ? url : "";
	} catch {
		return "";
	}
}

function renderModule(mod) {
	const name = str(mod?.name);
	const version = str(mod?.version);
	const license = str(mod?.license);
	const url = safeURL(str(mod?.url));
	const files = (Array.isArray(mod?.files) ? mod.files : []).filter(
		(f) => str(f?.text) !== "",
	);
	return h(
		"li",
		{ class: "license-item" },
		h(
			"div",
			{ class: "license-head" },
			h("h3", { class: "license-name" }, name),
			version ? h("span", { class: "license-version" }, version) : null,
			license
				? h(
						"span",
						{ class: "license-badge", title: t("licenseSpdx", license) },
						license,
					)
				: null,
		),
		url
			? h(
					"a",
					{
						class: "license-link",
						href: url,
						target: "_blank",
						rel: "noopener noreferrer",
					},
					h(
						"span",
						{ class: "license-link-text" },
						url.replace(/^https:\/\//, ""),
					),
					icon("external"),
					h("span", { class: "visually-hidden" }, t("opensInNewTab")),
				)
			: null,
		files.length
			? h(
					"details",
					{ class: "license-files" },
					h("summary", {}, t("licenseShowText")),
					files.map((f) =>
						h(
							"section",
							{ class: "license-file" },
							h("h4", { class: "license-file-name" }, str(f.name)),
							h(
								"pre",
								{
									class: "license-text",
									// A named, focusable scroll box needs an explicit
									// ARIA role (<pre> is generic and may not be named).
									role: "region",
									tabindex: "0",
									"aria-label": t("licenseFileLabel", str(f.name), name),
								},
								str(f.text),
							),
						),
					),
				)
			: null,
	);
}

/**
 * Opens the "Open source licenses" dialog. Does nothing while it is already
 * open. Returns the dialog element.
 */
export function openLicensesDialog() {
	const open = document.querySelector("dialog.dialog-licenses[open]");
	if (open) return open;

	const statusEl = h("div", {
		class: "license-status",
		role: "status",
		"aria-live": "polite",
	});
	const listEl = h("ul", {
		class: "license-list",
		"aria-label": t("licensesTitle"),
		hidden: true,
	});
	const closeBtn = h(
		"button",
		{ type: "button", class: "btn primary", onclick: () => dlg.close() },
		t("close"),
	);
	let closed = false;
	const dlg = showDialog({
		title: t("licensesTitle"),
		className: "dialog-licenses",
		body: [
			h("p", { class: "license-intro" }, t("licensesIntro")),
			statusEl,
			listEl,
		],
		actions: [closeBtn],
		onClose: () => {
			closed = true;
		},
		initialFocus: closeBtn,
	});

	async function load() {
		statusEl.replaceChildren(
			h("span", { class: "spinner small", "aria-hidden": "true" }),
			h("span", {}, t("loading")),
		);
		statusEl.setAttribute("role", "status");
		dlg.querySelector(".dialog-body")?.setAttribute("aria-busy", "true");
		let modules;
		try {
			modules = await loadModules();
		} catch {
			if (closed) return;
			dlg.querySelector(".dialog-body")?.setAttribute("aria-busy", "false");
			const retry = h(
				"button",
				{ type: "button", class: "btn small", onclick: () => load() },
				icon("retry"),
				t("retry"),
			);
			statusEl.setAttribute("role", "alert");
			statusEl.replaceChildren(
				h(
					"p",
					{ class: "license-error" },
					icon("alert"),
					h("span", {}, t("licensesLoadFailed")),
				),
				retry,
			);
			retry.focus();
			return;
		}
		if (closed) return;
		dlg.querySelector(".dialog-body")?.setAttribute("aria-busy", "false");
		statusEl.replaceChildren();
		statusEl.hidden = true;
		listEl.replaceChildren(...modules.map(renderModule));
		listEl.hidden = false;
	}
	load();
	return dlg;
}
