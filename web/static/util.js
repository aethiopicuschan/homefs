// Small DOM, formatting and path helpers shared by the HomeFS frontend.
// Nothing in here ever parses HTML: elements are built with DOM APIs only, so
// untrusted strings such as file names can never become markup.

import { lang } from "./i18n.js";

const SVG_NS = "http://www.w3.org/2000/svg";

// Properties that must be assigned as DOM properties instead of attributes.
const PROPS = new Set([
	"checked",
	"disabled",
	"hidden",
	"value",
	"indeterminate",
	"multiple",
	"selected",
	"required",
]);

/**
 * Creates an element.
 * props: class, text, dataset, on<event> listeners, DOM properties and attributes.
 * children: nodes or strings (strings become text nodes), nested arrays allowed.
 */
export function h(tag, props = {}, ...children) {
	const el = document.createElement(tag);
	for (const [key, value] of Object.entries(props || {})) {
		if (value === undefined || value === null) continue;
		if (key === "class") {
			el.className = value;
		} else if (key === "text") {
			el.textContent = String(value);
		} else if (key === "dataset") {
			Object.assign(el.dataset, value);
		} else if (key.startsWith("on") && typeof value === "function") {
			el.addEventListener(key.slice(2).toLowerCase(), value);
		} else if (PROPS.has(key)) {
			el[key] = value;
		} else if (value === false) {
		} else {
			el.setAttribute(key, value === true ? "" : String(value));
		}
	}
	append(el, children);
	return el;
}

function append(parent, children) {
	for (const child of children) {
		if (child === null || child === undefined || child === false) continue;
		if (Array.isArray(child)) {
			append(parent, child);
		} else if (child instanceof Node) {
			parent.append(child);
		} else {
			parent.append(document.createTextNode(String(child)));
		}
	}
}

// Stroke icons drawn on a 24x24 grid.
const FILE = "M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z";
const FILE_FOLD = "M14 3v5h5";
const FOLDER =
	"M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z";
const TRAY = "M4 16v3a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-3";
const ICONS = {
	folder: [FOLDER],
	file: [FILE, FILE_FOLD],
	text: [FILE, FILE_FOLD, "M9 13h6", "M9 17h6"],
	pdf: [FILE, FILE_FOLD, "M8.5 13.5h7", "M8.5 17h4"],
	code: [FILE, FILE_FOLD, "M10 12.5 8 14.5l2 2", "M14 12.5l2 2-2 2"],
	archive: [
		FILE,
		FILE_FOLD,
		"M11 6h2",
		"M11 9h2",
		"M11 12h2",
		"M10.5 15h3v3h-3z",
	],
	image: [
		"M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z",
		"M8.5 10.5a2 2 0 1 0 0-4 2 2 0 0 0 0 4z",
		"M21 15l-5-5L5 21",
	],
	video: [
		"M3 7a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z",
		"M16 10.5 21 7v10l-5-3.5",
	],
	audio: [
		"M9 18V5l12-2v13",
		"M9 18a3 3 0 1 1-6 0 3 3 0 0 1 6 0z",
		"M21 16a3 3 0 1 1-6 0 3 3 0 0 1 6 0z",
	],
	upload: ["M12 15V4", "M7 9l5-5 5 5", TRAY],
	download: ["M12 4v11", "M7 10l5 5 5-5", TRAY],
	folderUpload: [FOLDER, "M12 16v-5.5", "M9.5 13 12 10.5l2.5 2.5"],
	folderPlus: [FOLDER, "M12 10v6", "M9 13h6"],
	edit: ["M4 20h4L19 9l-4-4L4 16z", "M13.5 6.5l4 4"],
	move: [FOLDER, "M8 13h7", "M12.5 10.5 15 13l-2.5 2.5"],
	trash: [
		"M4 7h16",
		"M10 11v6",
		"M14 11v6",
		"M6 7l1 12a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2l1-12",
		"M9 7V4h6v3",
	],
	search: ["M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14z", "M20 20l-4-4"],
	logout: [
		"M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4",
		"M16 17l5-5-5-5",
		"M21 12H9",
	],
	close: ["M6 6l12 12", "M18 6 6 18"],
	restore: ["M9 14 4 9l5-5", "M4 9h11a5 5 0 0 1 0 10h-3"],
	chevronLeft: ["M15 18l-6-6 6-6"],
	chevronRight: ["M9 18l6-6-6-6"],
	chevronDown: ["M6 9l6 6 6-6"],
	up: ["M12 19V5", "M5 12l7-7 7 7"],
	home: ["M3 11l9-8 9 8", "M5 9.5V20h14V9.5"],
	refresh: ["M20 11a8 8 0 1 0-2.34 5.66", "M20 4v7h-7"],
	external: [
		"M14 4h6v6",
		"M20 4 10 14",
		"M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5",
	],
	check: ["M5 12.5l4.5 4.5L19 7"],
	more: ["M5 12h.01", "M12 12h.01", "M19 12h.01"],
	share: [
		"M12 3v12",
		"M8 7l4-4 4 4",
		"M6 11H5v8a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-8h-1",
	],
	sort: ["M7 4v16", "M3 16l4 4 4-4", "M17 20V4", "M13 8l4-4 4 4"],
	alert: ["M12 8v5", "M12 16.5v.01", "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z"],
	info: ["M12 11v5", "M12 7.5v.01", "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z"],
	retry: ["M4 12a8 8 0 1 0 2.34-5.66", "M4 4v5h5"],
	link: [
		"M10 13a5 5 0 0 0 7.07.07l3-3a5 5 0 0 0-7.07-7.07l-1.5 1.5",
		"M14 11a5 5 0 0 0-7.07-.07l-3 3a5 5 0 0 0 7.07 7.07l1.5-1.5",
	],
	power: ["M12 3v8", "M7.05 6.05a7 7 0 1 0 9.9 0"],
	key: [
		"M7.5 20a4.5 4.5 0 1 0 0-9 4.5 4.5 0 0 0 0 9z",
		"M10.7 12.3 20 3",
		"M16.5 6.5l3 3",
		"M14 9l2 2",
	],
	lock: [
		"M6 11h12a1 1 0 0 1 1 1v8a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1v-8a1 1 0 0 1 1-1z",
		"M8 11V7a4 4 0 0 1 8 0v4",
	],
	copy: [
		"M9 9h10a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H9a1 1 0 0 1-1-1V10a1 1 0 0 1 1-1z",
		"M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1",
	],
	eye: [
		"M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z",
		"M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z",
	],
	eyeOff: [
		"M10.6 5.1A10 10 0 0 1 12 5c6.5 0 10 7 10 7a17 17 0 0 1-2.2 3.1",
		"M6.6 6.6C3.7 8.4 2 12 2 12s3.5 7 10 7a9.7 9.7 0 0 0 5.4-1.6",
		"M9.9 9.9a3 3 0 0 0 4.2 4.2",
		"M3 3l18 18",
	],
};

/** Returns an inline SVG icon (decorative, hidden from assistive technology). */
export function icon(name, className = "") {
	const svg = document.createElementNS(SVG_NS, "svg");
	svg.setAttribute("viewBox", "0 0 24 24");
	svg.setAttribute("aria-hidden", "true");
	svg.setAttribute("focusable", "false");
	svg.setAttribute(
		"class",
		`icon icon-${name}${className ? ` ${className}` : ""}`,
	);
	for (const d of ICONS[name] || ICONS.file) {
		const path = document.createElementNS(SVG_NS, "path");
		path.setAttribute("d", d);
		svg.append(path);
	}
	return svg;
}

/** Replaces every element carrying data-icon="name" with its icon. */
export function hydrateIcons(root) {
	for (const el of root.querySelectorAll("[data-icon]")) {
		el.replaceChildren(icon(el.dataset.icon));
		el.classList.add("icon-slot");
		el.setAttribute("aria-hidden", "true");
	}
}

const SIZE_UNITS = ["B", "KB", "MB", "GB", "TB", "PB"];

/** Formats a byte count using binary multiples (1 KB = 1024 B). */
export function formatSize(bytes) {
	if (!Number.isFinite(bytes) || bytes < 0) return "—";
	let value = bytes;
	let unit = 0;
	while (value >= 1024 && unit < SIZE_UNITS.length - 1) {
		value /= 1024;
		unit++;
	}
	const digits = unit === 0 || value >= 100 ? 0 : 1;
	return `${new Intl.NumberFormat(lang, { maximumFractionDigits: digits }).format(value)} ${SIZE_UNITS[unit]}`;
}

const shortDate = new Intl.DateTimeFormat(lang, {
	dateStyle: "medium",
	timeStyle: "short",
});
const longDate = new Intl.DateTimeFormat(lang, {
	dateStyle: "full",
	timeStyle: "medium",
});

function parseDate(value) {
	const d = new Date(value);
	// Zero times from Go ("0001-01-01T00:00:00Z") are meaningless; hide them.
	return Number.isNaN(d.getTime()) || d.getUTCFullYear() < 1971 ? null : d;
}

export function formatDate(value) {
	const d = parseDate(value);
	return d ? shortDate.format(d) : "—";
}

export function formatDateLong(value) {
	const d = parseDate(value);
	return d ? longDate.format(d) : "";
}

const relative = new Intl.RelativeTimeFormat(lang, { numeric: "auto" });
const RELATIVE_UNITS = [
	["year", 365 * 24 * 3600],
	["month", 30 * 24 * 3600],
	["day", 24 * 3600],
	["hour", 3600],
	["minute", 60],
];

/**
 * Formats value relative to now ("in 3 days", "2 hours ago"); returns '' for
 * missing or invalid dates.
 */
export function formatRelative(value, now = Date.now()) {
	const d = parseDate(value);
	if (!d) return "";
	const seconds = (d.getTime() - now) / 1000;
	for (const [unit, size] of RELATIVE_UNITS) {
		if (Math.abs(seconds) >= size)
			return relative.format(Math.round(seconds / size), unit);
	}
	return relative.format(Math.round(seconds / 60), "minute");
}

/** Natural, case-insensitive name comparison in the UI language. */
export const collator = new Intl.Collator(lang, {
	numeric: true,
	sensitivity: "base",
});

// Paths follow the API convention: slash separated, relative to the data
// directory, without leading slash; the root is the empty string.

export function joinPath(...parts) {
	return parts
		.flatMap((p) => String(p ?? "").split("/"))
		.filter(Boolean)
		.join("/");
}

export function parentPath(p) {
	const i = p.lastIndexOf("/");
	return i < 0 ? "" : p.slice(0, i);
}

export function baseName(p) {
	return p.slice(p.lastIndexOf("/") + 1);
}

/** True when child equals parent or lies inside it. */
export function isInside(child, parent) {
	return parent === "" || child === parent || child.startsWith(`${parent}/`);
}

export function displayPath(p) {
	return `/${p}`;
}

export function extension(name) {
	const i = name.lastIndexOf(".");
	return i > 0 ? name.slice(i + 1).toLowerCase() : "";
}

const EXT = {
	image: [
		"png",
		"jpg",
		"jpeg",
		"gif",
		"webp",
		"avif",
		"bmp",
		"ico",
		"heic",
		"heif",
		"tif",
		"tiff",
		"svg",
	],
	video: ["mp4", "m4v", "webm", "mov", "ogv", "mkv", "avi"],
	audio: ["mp3", "m4a", "aac", "wav", "ogg", "oga", "opus", "flac"],
	pdf: ["pdf"],
	archive: ["zip", "tar", "gz", "tgz", "bz2", "xz", "zst", "7z", "rar"],
	code: [
		"go",
		"js",
		"mjs",
		"ts",
		"jsx",
		"tsx",
		"py",
		"rb",
		"rs",
		"c",
		"h",
		"cc",
		"cpp",
		"hpp",
		"java",
		"kt",
		"swift",
		"sh",
		"bash",
		"zsh",
		"fish",
		"ps1",
		"php",
		"pl",
		"lua",
		"sql",
		"html",
		"htm",
		"css",
		"scss",
		"xml",
		"json",
		"yaml",
		"yml",
		"toml",
		"ini",
		"conf",
		"cfg",
		"mod",
		"sum",
		"diff",
		"patch",
		"env",
		"vue",
		"svelte",
	],
	text: [
		"txt",
		"md",
		"markdown",
		"log",
		"csv",
		"tsv",
		"rst",
		"tex",
		"srt",
		"vtt",
		"nfo",
	],
};
const KIND_BY_EXT = new Map();
for (const [kind, exts] of Object.entries(EXT))
	for (const ext of exts) KIND_BY_EXT.set(ext, kind);

const TEXT_NAMES = new Set([
	"readme",
	"license",
	"makefile",
	"dockerfile",
	"changelog",
	".gitignore",
	".dockerignore",
	".editorconfig",
]);

/** Icon category for an entry. */
export function fileKind(name, isDir) {
	if (isDir) return "folder";
	const kind = KIND_BY_EXT.get(extension(name));
	if (kind) return kind;
	return TEXT_NAMES.has(name.toLowerCase()) ? "text" : "file";
}

// Formats browsers can usually play/show and that the server serves inline.
const PREVIEW_MEDIA = {
	image: new Set(["png", "jpg", "jpeg", "gif", "webp", "avif", "bmp", "ico"]),
	video: new Set(["mp4", "m4v", "webm", "mov", "ogv"]),
	audio: new Set(["mp3", "m4a", "aac", "wav", "ogg", "oga", "opus", "flac"]),
};

/** Preview mode for a file: image, video, audio, pdf, text or null. */
export function previewKind(name) {
	const ext = extension(name);
	for (const [kind, exts] of Object.entries(PREVIEW_MEDIA))
		if (exts.has(ext)) return kind;
	if (ext === "pdf") return "pdf";
	const kind = fileKind(name, false);
	// SVG is never rendered inline (it can carry scripts); show its source instead.
	if (kind === "text" || kind === "code" || ext === "svg") return "text";
	return null;
}

export function debounce(fn, ms) {
	let timer = 0;
	const wrapped = (...args) => {
		clearTimeout(timer);
		timer = setTimeout(() => fn(...args), ms);
	};
	wrapped.cancel = () => clearTimeout(timer);
	return wrapped;
}

export const sleep = (ms) =>
	new Promise((resolve) => {
		setTimeout(resolve, ms);
	});

const encoder = new TextEncoder();

/**
 * Validates a user-entered name. Returns an i18n key describing the problem,
 * or '' when valid. allowSlash permits nested paths such as "a/b".
 */
export function nameProblem(name, allowSlash) {
	if (!name) return "errNameEmpty";
	if (name.includes("\0")) return "errNameInvalid";
	if (!allowSlash && name.includes("/")) return "errNameSlash";
	const parts = name.split("/").filter(Boolean);
	if (parts.length === 0) return "errNameInvalid";
	for (const part of parts) {
		if (part === "." || part === "..") return "errNameInvalid";
		if (encoder.encode(part).length > 255) return "errNameTooLong";
	}
	return "";
}

/**
 * Copies text to the clipboard. Falls back to selecting target and the legacy
 * copy command, because the Clipboard API is missing on plain-HTTP origins
 * such as LAN addresses. target is an <input> or any element holding the
 * text. Resolves to true on success; on failure target stays selected so the
 * user can copy it by hand.
 */
export async function copyText(text, target) {
	try {
		if (navigator.clipboard && window.isSecureContext) {
			await navigator.clipboard.writeText(text);
			return true;
		}
	} catch {
		// Permission denied or unsupported; try the fallback.
	}
	if (target instanceof HTMLInputElement) {
		target.focus();
		target.select();
		// iOS Safari does not select the text of read-only inputs with
		// select() alone.
		target.setSelectionRange(0, target.value.length);
	} else {
		window.getSelection()?.selectAllChildren(target);
	}
	try {
		return document.execCommand("copy");
	} catch {
		return false;
	}
}
