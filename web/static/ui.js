// Generic UI building blocks: modal dialogs and toast notifications.

import { t } from "./i18n.js";
import { h, icon } from "./util.js";

let idSeq = 0;
const nextId = (prefix) => `${prefix}-${++idSeq}`;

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
	dlg.addEventListener("close", () => {
		dlg.remove();
		if (previousFocus instanceof HTMLElement && previousFocus.isConnected)
			previousFocus.focus();
		if (onClose) onClose();
	});

	document.body.append(dlg);
	dlg.showModal();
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

/** Shows a transient notification. type: 'info' | 'success' | 'error'. */
export function toast(
	message,
	type = "info",
	timeout = type === "error" ? 8000 : 4000,
) {
	const container = document.getElementById("toasts");
	if (!container) return;
	const iconName = { error: "alert", success: "check" }[type] || "info";
	let timer = 0;
	const dismiss = () => {
		clearTimeout(timer);
		item.classList.add("leaving");
		setTimeout(() => item.remove(), 200);
	};
	const item = h(
		"div",
		{
			class: `toast toast-${type}`,
			role: type === "error" ? "alert" : "status",
		},
		icon(iconName, "toast-icon"),
		h("span", { class: "toast-message" }, message),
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
		timer = setTimeout(dismiss, timeout);
	};
	item.addEventListener("pointerenter", () => clearTimeout(timer));
	item.addEventListener("pointerleave", arm);
	container.append(item);
	while (container.children.length > 5) container.firstElementChild.remove();
	arm();
}
