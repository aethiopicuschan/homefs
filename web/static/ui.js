// Generic UI building blocks: modal dialogs and toast notifications.

import { t } from "./i18n.js";
import { h, icon } from "./util.js";

let idSeq = 0;
const nextId = (prefix) => `${prefix}-${++idSeq}`;

/**
 * Gives an open modal dialog a toast container of its own. The dialog makes
 * the page under it inert, so toasts in the page's container would be
 * hidden and could not be dismissed. The container is a manual popover
 * shown after the dialog, so that it is drawn above it and placed like the
 * page's container (not inside the dialog, which may be transformed while
 * it pops in). The page's toasts stay where they are, so that no live
 * region moves.
 */
function addDialogToasts(dlg) {
	const container = h("div", {
		class: "toasts",
		"aria-live": "polite",
		popover: "manual",
	});
	dlg.append(container);
	if (typeof container.showPopover === "function") container.showPopover();
}

/**
 * Moves the toasts still showing in a dialog that closes to the page's
 * container, without playing their entry animation again.
 */
function keepDialogToasts(dlg) {
	const page = document.getElementById("toasts");
	const container = dlg.querySelector(":scope > .toasts");
	if (!page || !container) return;
	for (const item of container.children) item.classList.add("moved");
	page.append(...container.children);
}

/** The container for a new toast: that of the topmost open dialog. */
function toastContainer() {
	const top = [...document.querySelectorAll("dialog[open]")].at(-1);
	return (
		top?.querySelector(":scope > .toasts") || document.getElementById("toasts")
	);
}

/**
 * Keeps an open dialog above the on-screen keyboard. iOS Safari does not
 * resize the layout viewport (nor 100dvh) for the keyboard, only the visual
 * viewport: while it is smaller, the dialog is placed at its top and limited
 * to its height (see .dialog.keyboard-open). Returns a function that stops.
 */
function followVisualViewport(dlg) {
	const vv = window.visualViewport;
	if (!vv) return () => {};
	const fit = () => {
		// Zooming shrinks the visual viewport too, but not its scaled size.
		const open = vv.height * vv.scale < window.innerHeight - 80;
		dlg.classList.toggle("keyboard-open", open);
		if (open) {
			dlg.style.setProperty("--vv-height", `${vv.height}px`);
			dlg.style.setProperty("--vv-top", `${vv.offsetTop}px`);
		}
	};
	vv.addEventListener("resize", fit);
	vv.addEventListener("scroll", fit);
	return () => {
		vv.removeEventListener("resize", fit);
		vv.removeEventListener("scroll", fit);
	};
}

/**
 * Opens a modal <dialog>. Escape and clicks on the backdrop close it, focus is
 * trapped by the browser while open and restored to the previously focused
 * element afterwards. Returns the dialog element.
 */
export function showDialog({
	title,
	body = [],
	actions = [],
	headerExtras = [],
	onSubmit,
	onClose,
	className = "",
	initialFocus,
}) {
	const titleId = nextId("dialog-title");
	const previousFocus = document.activeElement;
	let dlg;
	const closeButton = h(
		"button",
		{
			type: "button",
			class: "icon-btn",
			"aria-label": t("close"),
			title: t("close"),
			onclick: () => dlg.close(),
		},
		icon("close"),
	);
	const form = h(
		"form",
		{
			class: "dialog-form",
			method: "dialog",
			novalidate: true,
			onsubmit: (ev) => {
				ev.preventDefault();
				if (onSubmit) onSubmit(ev);
			},
		},
		h(
			"header",
			{ class: "dialog-header" },
			h("h2", { id: titleId, class: "dialog-title" }, title),
			h("div", { class: "dialog-header-actions" }, headerExtras, closeButton),
		),
		h("div", { class: "dialog-body" }, body),
		actions.length ? h("footer", { class: "dialog-actions" }, actions) : null,
	);

	dlg = h(
		"dialog",
		{ class: `dialog ${className}`.trim(), "aria-labelledby": titleId },
		form,
	);

	// Close on backdrop click, but not when a drag started inside the dialog.
	let pressedBackdrop = false;
	dlg.addEventListener("pointerdown", (ev) => {
		pressedBackdrop = ev.target === dlg;
	});
	dlg.addEventListener("click", (ev) => {
		if (ev.target === dlg && pressedBackdrop) dlg.close();
		pressedBackdrop = false;
	});
	let stopFollowing = () => {};
	dlg.addEventListener("close", () => {
		stopFollowing();
		keepDialogToasts(dlg);
		dlg.remove();
		if (previousFocus instanceof HTMLElement && previousFocus.isConnected)
			previousFocus.focus();
		if (onClose) onClose();
	});

	document.body.append(dlg);
	dlg.showModal();
	addDialogToasts(dlg);
	stopFollowing = followVisualViewport(dlg);
	const focusTarget =
		typeof initialFocus === "function" ? initialFocus() : initialFocus;
	if (focusTarget) focusTarget.focus();
	return dlg;
}

/**
 * Asks for a single line of text. Resolves to the trimmed value or null when
 * cancelled. validate(value) returns an error message or ''.
 */
export function promptDialog({
	title,
	label,
	value = "",
	confirmLabel,
	validate,
	selectStem = false,
}) {
	return new Promise((resolve) => {
		let result = null;
		const inputId = nextId("prompt");
		const errorId = nextId("prompt-error");
		const input = h("input", {
			id: inputId,
			class: "input",
			type: "text",
			value,
			autocomplete: "off",
			spellcheck: "false",
			"aria-describedby": errorId,
		});
		const error = h("p", { id: errorId, class: "field-error", role: "alert" });
		input.addEventListener("input", () => {
			error.textContent = "";
			input.removeAttribute("aria-invalid");
		});
		const dlg = showDialog({
			title,
			body: [
				h(
					"div",
					{ class: "field" },
					h("label", { for: inputId }, label),
					input,
					error,
				),
			],
			actions: [
				h(
					"button",
					{ type: "button", class: "btn ghost", onclick: () => dlg.close() },
					t("cancel"),
				),
				h("button", { type: "submit", class: "btn primary" }, confirmLabel),
			],
			onSubmit: () => {
				const v = input.value.trim();
				const problem = validate ? validate(v) : "";
				if (problem) {
					error.textContent = problem;
					input.setAttribute("aria-invalid", "true");
					input.focus();
					return;
				}
				result = v;
				dlg.close();
			},
			onClose: () => resolve(result),
			initialFocus: input,
		});
		const dot = value.lastIndexOf(".");
		input.setSelectionRange(0, selectStem && dot > 0 ? dot : value.length);
	});
}

/** Asks a yes/no question. Resolves to true when confirmed. */
export function confirmDialog({
	title,
	message,
	confirmLabel,
	danger = false,
}) {
	return new Promise((resolve) => {
		let result = false;
		const confirm = h(
			"button",
			{ type: "submit", class: `btn ${danger ? "danger-solid" : "primary"}` },
			confirmLabel,
		);
		const dlg = showDialog({
			title,
			className: "dialog-small",
			body: [h("p", { class: "dialog-message" }, message)],
			actions: [
				h(
					"button",
					{ type: "button", class: "btn ghost", onclick: () => dlg.close() },
					t("cancel"),
				),
				confirm,
			],
			onSubmit: () => {
				result = true;
				dlg.close();
			},
			onClose: () => resolve(result),
			initialFocus: confirm,
		});
	});
}

/**
 * Asks what to do with an upload whose target already exists.
 * Resolves to {action: 'overwrite' | 'skip', all: boolean}.
 */
export function conflictDialog(name) {
	return new Promise((resolve) => {
		let action = "skip";
		const checkId = nextId("conflict-all");
		const all = h("input", { id: checkId, type: "checkbox" });
		const skip = h(
			"button",
			{
				type: "button",
				class: "btn ghost",
				onclick: () => {
					action = "skip";
					dlg.close();
				},
			},
			t("skip"),
		);
		const dlg = showDialog({
			title: t("conflictTitle"),
			className: "dialog-small",
			body: [
				h("p", { class: "dialog-message" }, t("conflictMessage", name)),
				h(
					"label",
					{ class: "check-label", for: checkId },
					all,
					h("span", {}, t("applyToAll")),
				),
			],
			actions: [
				skip,
				h(
					"button",
					{ type: "submit", class: "btn danger-solid" },
					t("overwrite"),
				),
			],
			onSubmit: () => {
				action = "overwrite";
				dlg.close();
			},
			onClose: () => resolve({ action, all: all.checked }),
			initialFocus: skip,
		});
	});
}

/**
 * A sheet of actions (a bottom sheet on small screens). items are
 * {icon, label, run, danger, selected}; the chosen item runs once the sheet
 * has closed, so that a dialog it opens returns the focus to the element
 * that opened the sheet. meta is an optional line under the title.
 */
export function actionSheet({ title, meta = "", items }) {
	let chosen = null;
	const list = h(
		"ul",
		{ class: "sheet-actions" },
		items.map((item) =>
			h(
				"li",
				{},
				h(
					"button",
					{
						type: "button",
						class: `sheet-item${item.danger ? " danger" : ""}`,
						"aria-pressed":
							item.selected === undefined ? null : String(item.selected),
						onclick: () => {
							chosen = item;
							dlg.close();
						},
					},
					icon(item.icon),
					h("span", {}, item.label),
					item.selected ? icon("check", "sheet-check") : null,
				),
			),
		),
	);
	const dlg = showDialog({
		title,
		className: "dialog-small dialog-sheet",
		body: [meta ? h("p", { class: "sheet-meta" }, meta) : null, list],
		onClose: () => chosen?.run(),
		initialFocus: () =>
			list.querySelector('[aria-pressed="true"]') ||
			list.querySelector("button"),
	});
	return dlg;
}

/**
 * Shows a transient notification. type: 'info' | 'success' | 'error'.
 * action {label, run} adds a button (e.g. "Undo") that runs once and
 * dismisses the notification; notifications with an action stay longer.
 * Returns {dismiss}, which removes it early.
 */
export function toast(message, type = "info", { action, timeout } = {}) {
	const container = toastContainer();
	if (!container) return;
	const iconName = { error: "alert", success: "check" }[type] || "info";
	const delay = timeout ?? (type === "error" || action ? 8000 : 4000);
	let timer = 0;
	const dismiss = () => {
		clearTimeout(timer);
		item.classList.add("leaving");
		setTimeout(() => item.remove(), 200);
	};
	const actionBtn = action
		? h(
				"button",
				{
					type: "button",
					class: "btn small toast-action",
					onclick: () => {
						dismiss();
						action.run();
					},
				},
				action.label,
			)
		: null;
	const item = h(
		"div",
		{
			class: `toast toast-${type}`,
			role: type === "error" ? "alert" : "status",
		},
		icon(iconName, "toast-icon"),
		h("span", { class: "toast-message" }, message),
		actionBtn,
		h(
			"button",
			{
				type: "button",
				class: "icon-btn small",
				"aria-label": t("dismiss"),
				title: t("dismiss"),
				onclick: dismiss,
			},
			icon("close"),
		),
	);
	const arm = () => {
		timer = setTimeout(dismiss, delay);
	};
	item.addEventListener("pointerenter", () => clearTimeout(timer));
	item.addEventListener("pointerleave", arm);
	container.append(item);
	while (container.children.length > 5) container.firstElementChild.remove();
	arm();
	return { dismiss };
}
