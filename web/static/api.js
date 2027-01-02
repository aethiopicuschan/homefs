// HTTP client for the HomeFS JSON API.
//
// Every request carries the "X-HomeFS-Request: 1" header (required by the
// server for CSRF protection on mutating requests) and same-origin
// credentials. URLs are relative so the UI also works behind a reverse proxy
// that mounts HomeFS below a path prefix.

const CSRF_HEADER = { "X-HomeFS-Request": "1" };

export class APIError extends Error {
	constructor(status, message, { aborted = false } = {}) {
		super(message);
		this.name = "APIError";
		this.status = status;
		this.aborted = aborted;
	}
}

let unauthorizedHandler = () => {};

/** Registers the callback invoked whenever the session is missing or expired. */
export function onUnauthorized(fn) {
	unauthorizedHandler = fn;
}

/** Builds a query string; null/undefined values are omitted. */
function query(params = {}) {
	const parts = [];
	for (const [key, value] of Object.entries(params)) {
		if (value === null || value === undefined) continue;
		parts.push(`${encodeURIComponent(key)}=${encodeURIComponent(value)}`);
	}
	return parts.length ? `?${parts.join("&")}` : "";
}

async function errorFromResponse(res) {
	let message = "";
	try {
		const data = await res.json();
		if (data && typeof data.error === "string") message = data.error;
	} catch {
		// Not JSON; fall back to the status text.
	}
	return new APIError(
		res.status,
		message || res.statusText || `HTTP ${res.status}`,
	);
}

async function request(
	method,
	url,
	{ params, body, authHandler = true, signal } = {},
) {
	const headers = { ...CSRF_HEADER, Accept: "application/json" };
	const init = {
		method,
		headers,
		credentials: "same-origin",
		cache: "no-store",
	};
	if (signal) init.signal = signal;
	if (body !== undefined) {
		headers["Content-Type"] = "application/json";
		init.body = JSON.stringify(body);
	}
	let res;
	try {
		res = await fetch(url + query(params), init);
	} catch (err) {
		throw new APIError(0, err?.message || "network error", {
			aborted: Boolean(signal?.aborted),
		});
	}
	if (!res.ok) {
		const err = await errorFromResponse(res);
		if (res.status === 401 && authHandler) unauthorizedHandler();
		throw err;
	}
	if (res.status === 204) return null;
	const type = res.headers.get("Content-Type") || "";
	return type.includes("application/json") ? res.json() : null;
}

/** POST /api/login {username, password} -> 204 with session cookie. */
export const login = (username, password) =>
	request("POST", "api/login", {
		body: { username, password },
		authHandler: false,
	});

/** POST /api/logout -> 204. */
export const logout = () =>
	request("POST", "api/logout", { body: {}, authHandler: false });

/**
 * GET /api/me -> {username, readOnly, admin, selfUpdate,
 * selfUpdateUnavailable, maxUploadSize, publicURL, publicEnabled,
 * sessionsPersist, trashEnabled, trashRetentionDays, configUsers, restart,
 * restartUnavailable}.
 * configUsers is, for admins, the configuration file that still has
 * [[users]] entries ("" if none).
 */
export const me = () => request("GET", "api/me", { authHandler: false });

/**
 * POST /api/password {current, new} -> 204 with a new session cookie; every
 * other session of the user ends. 403 if current is wrong, 400 if new is
 * empty, too long or unchanged, 429 after too many wrong attempts.
 */
export const changePassword = (current, next) =>
	request("POST", "api/password", { body: { current, new: next } });

/**
 * GET /api/version -> {current, latest, instance}: the running release (or
 * "dev"), the latest published release ("" if unknown) and an ID of the
 * running process, which changes with every start. With quiet, a 401 does not
 * report the session as expired; signal (an AbortSignal) cancels the request.
 */
export const version = ({ quiet = false, signal } = {}) =>
	request("GET", "api/version", { authHandler: !quiet, signal });

/**
 * POST /api/version/check -> {current, latest} like GET /api/version, but
 * the server asks GitHub again (at most once a minute). 409 if checks are
 * disabled, 502 if the check failed.
 */
export const checkVersion = () =>
	request("POST", "api/version/check", { body: {} });

/**
 * POST /api/update -> 202 {version}; admins only. The server installs the
 * latest release (or asks its privileged update helper to) and restarts,
 * which ends every session.
 */
export const update = () => request("POST", "api/update", { body: {} });

/**
 * POST /api/restart -> 202 {instance}; admins only. The server shuts down
 * gracefully and starts again, which ends every session unless they are
 * kept in Redis. 501 if it cannot restart itself.
 */
export const restart = () => request("POST", "api/restart", { body: {} });

/**
 * GET /api/licenses -> {modules: [{name, version, license, url, files:
 * [{name, text}]}]}; needs no session.
 */
export const licenses = () =>
	request("GET", "api/licenses", { authHandler: false });

/** GET /api/list?path= -> {path, entries}. */
export const list = (path) => request("GET", "api/list", { params: { path } });

/** GET /api/stat?path= -> {entry}; 404 when missing. */
export const stat = (path) => request("GET", "api/stat", { params: { path } });

/** GET /api/search?path=&q= -> {entries, truncated}. */
export const search = (path, q) =>
	request("GET", "api/search", { params: { path, q } });

/** POST /api/mkdir {path} -> 201 {entry}. */
export const mkdir = (path) => request("POST", "api/mkdir", { body: { path } });

/** POST /api/move {from, to} -> 200 {entry}. */
export const move = (from, to) =>
	request("POST", "api/move", { body: { from, to } });

/**
 * POST /api/delete {paths} -> 204, or with the trash enabled 200 {items}:
 * the trashed items.
 */
export const remove = (paths) =>
	request("POST", "api/delete", { body: { paths } });

/**
 * GET /api/usage -> {total, free, used, low, trashItems, trashSize}; 501
 * when unsupported.
 */
export const usage = () => request("GET", "api/usage");

/**
 * GET /api/trash -> {enabled, retentionDays, size, items: [{id, name, path,
 * isDir, size, deletedAt}]}, most recently deleted first.
 */
export const trash = () => request("GET", "api/trash");

/** POST /api/trash/restore {ids} -> 200 {items}; 409 if the path is taken. */
export const restoreTrash = (ids) =>
	request("POST", "api/trash/restore", { body: { ids } });

/** POST /api/trash/delete {ids} -> 204. Deletes the items for good. */
export const deleteTrash = (ids) =>
	request("POST", "api/trash/delete", { body: { ids } });

/** POST /api/trash/empty -> 200 {deleted}. */
export const emptyTrash = () =>
	request("POST", "api/trash/empty", { body: {} });

/**
 * POST /api/shares {path, expiresIn, password, maxDownloads} -> 201 {share}.
 * expiresIn is in seconds (0 = never), maxDownloads 0 = unlimited.
 */
export const createShare = ({ path, expiresIn, password, maxDownloads }) =>
	request("POST", "api/shares", {
		body: { path, expiresIn, password, maxDownloads },
	});

/** GET /api/shares[?path=] -> {shares, publicURL} for the user's home. */
export const listShares = (path) =>
	request("GET", "api/shares", { params: { path } });

/** POST /api/shares/revoke {id} -> 204. */
export const revokeShare = (id) =>
	request("POST", "api/shares/revoke", { body: { id } });

/** URL that downloads a file, or a directory as a zip archive. */
export const downloadURL = (path) => `api/download${query({ path })}`;

/** URL that displays a file inline (honored by the server for safe types). */
export const inlineURL = (path) =>
	`api/download${query({ path, inline: "1" })}`;

/**
 * Fetches the beginning of a text file for preview.
 * Returns {text, truncated}; at most limit bytes are transferred.
 */
export async function fetchText(path, size, limit) {
	const headers = { ...CSRF_HEADER };
	const truncated = size > limit;
	// Only send Range when needed: a range on an empty file yields 416.
	if (truncated) headers.Range = `bytes=0-${limit - 1}`;
	let res;
	try {
		res = await fetch(inlineURL(path), {
			headers,
			credentials: "same-origin",
			cache: "no-store",
		});
	} catch (err) {
		throw new APIError(0, err?.message || "network error");
	}
	if (!res.ok) {
		const err = await errorFromResponse(res);
		if (res.status === 401) unauthorizedHandler();
		throw err;
	}
	const buf = await res.arrayBuffer();
	const bytes = new Uint8Array(buf, 0, Math.min(buf.byteLength, limit));
	return {
		text: new TextDecoder("utf-8").decode(bytes),
		truncated: truncated || buf.byteLength > limit,
	};
}

/**
 * Uploads one file with POST /api/upload?path=<dir>[&overwrite=1].
 *
 * The multipart body contains a text part "path" (the path relative to dir,
 * which may contain "/" for folder uploads) immediately followed by the
 * "file" part. Returns {promise, abort}; the promise resolves to the parsed
 * {entries} response and rejects with APIError (aborted=true on cancel).
 */
export function uploadFile({
	dir,
	relPath,
	file,
	overwrite = false,
	onProgress,
}) {
	const xhr = new XMLHttpRequest();
	const promise = new Promise((resolve, reject) => {
		xhr.open(
			"POST",
			`api/upload${query({ path: dir, overwrite: overwrite ? "1" : null })}`,
		);
		xhr.withCredentials = false; // same-origin requests always include cookies
		xhr.setRequestHeader("X-HomeFS-Request", "1");
		xhr.setRequestHeader("Accept", "application/json");
		xhr.upload.addEventListener("progress", (ev) => {
			if (ev.lengthComputable && onProgress) onProgress(ev.loaded, ev.total);
		});
		xhr.addEventListener("load", () => {
			let data = null;
			try {
				data = JSON.parse(xhr.responseText);
			} catch {
				// Ignore non-JSON bodies.
			}
			if (xhr.status >= 200 && xhr.status < 300) {
				resolve(data);
				return;
			}
			if (xhr.status === 401) unauthorizedHandler();
			const message =
				data && typeof data.error === "string"
					? data.error
					: xhr.statusText || `HTTP ${xhr.status}`;
			reject(new APIError(xhr.status, message));
		});
		xhr.addEventListener("error", () =>
			reject(new APIError(0, "network error")),
		);
		xhr.addEventListener("abort", () =>
			reject(new APIError(0, "aborted", { aborted: true })),
		);

		const form = new FormData();
		form.append("path", relPath);
		form.append("file", file, file.name);
		xhr.send(form);
	});
	return { promise, abort: () => xhr.abort() };
}
