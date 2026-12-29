// Upload queue with per-file progress, cancellation, retry and conflict handling.

import { APIError, stat, uploadFile } from "./api.js";
import { t } from "./i18n.js";
import { fileKind, formatSize, h, icon } from "./util.js";

const CONCURRENCY = 3;
const ACTIVE = new Set(["queued", "uploading", "conflict"]);
// The server answers conflicts (409) and size limit errors (413) before
// reading the body and then closes the connection; browsers still sending a
// large body often see only a network error. Files from this size on are
// therefore checked before uploading (the server drains up to 256 KiB).
const PREFLIGHT_MIN_SIZE = 256 * 1024;
// Generous allowance for the multipart framing around the file contents.
const MULTIPART_OVERHEAD = 16 * 1024;
// Once the queue is idle, finished items (and then the panel) disappear after
// this delay. Failed items stay so that they can be retried.
const AUTO_HIDE_DELAY = 5000;
const FINISHED = new Set(["done", "skipped", "cancelled"]);

export class UploadQueue {
	/**
	 * options:
	 *   askConflict(item) -> Promise<{action, all}>
	 *   onUploaded(item)  called after each successful upload
	 *   onIdle()          called when the queue drains
	 *   errorMessage(err) -> string
	 *   maxUploadSize()   -> server upload limit in bytes (0 = none)
	 *   canStart()        -> false while nobody is signed in; queued uploads
	 *                        then wait (they must never be sent with the
	 *                        session of whoever signs in next)
	 */
	constructor(options) {
		this.opts = options;
		this.items = [];
		this.active = 0;
		this.nextId = 1;
		this.policy = null; // 'overwrite' | 'skip' once the user chose "apply to all"
		this.conflictChain = Promise.resolve();
		this.wasBusy = false;
		this.collapsed = false;
		this.frame = 0;
		this.hideTimer = 0;
		this.hovered = false;

		this.root = document.getElementById("uploads");
		this.listEl = document.getElementById("uploads-list");
		this.titleEl = document.getElementById("uploads-title");
		this.overallEl = document.getElementById("uploads-overall");
		this.toggleBtn = document.getElementById("uploads-toggle");
		this.closeBtn = document.getElementById("uploads-close");
		this.cancelAllBtn = document.getElementById("uploads-cancel-all");
		this.clearBtn = document.getElementById("uploads-clear");

		this.toggleBtn.addEventListener("click", () =>
			this.setCollapsed(!this.collapsed),
		);
		this.closeBtn.addEventListener("click", () => this.close());
		this.cancelAllBtn.addEventListener("click", () => this.cancelAll());
		this.clearBtn.addEventListener("click", () => this.clearFinished());
		// Like toasts, the panel stays while the pointer or focus is on it.
		this.root.addEventListener("pointerenter", () => {
			this.hovered = true;
			this.cancelAutoHide();
		});
		this.root.addEventListener("pointerleave", () => {
			this.hovered = false;
			this.scheduleAutoHide();
		});
		this.root.addEventListener("focusin", () => this.cancelAutoHide());
		this.root.addEventListener("focusout", (ev) => {
			if (!this.root.contains(ev.relatedTarget)) this.scheduleAutoHide();
		});
		window.addEventListener("beforeunload", (ev) => {
			if (this.busy) {
				ev.preventDefault();
				ev.returnValue = "";
			}
		});
	}

	get busy() {
		return this.items.some((item) => ACTIVE.has(item.status));
	}

	/** Queues files ([{file, relPath}]) for upload into directory dir. */
	add(files, dir) {
		if (!files.length) return;
		for (const { file, relPath } of files) {
			const item = {
				id: this.nextId++,
				file,
				relPath,
				dir,
				status: "queued",
				loaded: 0,
				total: file.size,
				overwrite: false,
				abort: null,
				error: "",
				cancelled: false,
			};
			this.renderItem(item);
			this.items.push(item);
			this.listEl.append(item.el);
		}
		this.root.hidden = false;
		this.setCollapsed(false);
		this.pump();
	}

	/** Reports whether uploads may be sent now (somebody is signed in). */
	mayStart() {
		return this.opts.canStart ? this.opts.canStart() : true;
	}

	pump() {
		while (this.active < CONCURRENCY && this.mayStart()) {
			const next = this.items.find((item) => item.status === "queued");
			if (!next) break;
			this.start(next);
		}
		const busy = this.busy;
		if (busy) {
			this.wasBusy = true;
			this.cancelAutoHide();
		} else if (this.wasBusy) {
			this.wasBusy = false;
			this.policy = null;
			if (this.opts.onIdle) this.opts.onIdle();
			this.scheduleAutoHide();
		}
		this.updateSummary();
	}

	/** Starts the countdown that clears finished items once the queue is idle. */
	scheduleAutoHide() {
		this.cancelAutoHide();
		if (this.busy || this.root.hidden || this.hovered) return;
		if (this.root.contains(document.activeElement)) return;
		if (!this.items.some((item) => FINISHED.has(item.status))) return;
		this.hideTimer = setTimeout(() => {
			this.hideTimer = 0;
			this.autoHide();
		}, AUTO_HIDE_DELAY);
	}

	cancelAutoHide() {
		clearTimeout(this.hideTimer);
		this.hideTimer = 0;
	}

	/** Removes finished items; hides the panel unless failed items remain. */
	autoHide() {
		if (this.busy) return;
		this.items = this.items.filter((item) => {
			if (!FINISHED.has(item.status)) return true;
			item.el.remove();
			return false;
		});
		if (!this.items.length) this.root.hidden = true;
		this.updateSummary();
	}

	async start(item) {
		this.active++;
		item.status = "uploading";
		item.loaded = 0;
		item.cancelled = false;
		this.renderStatus(item);
		try {
			for (;;) {
				if (item.removed) {
					item.status = "cancelled";
					break;
				}
				// Signed out (e.g. the session expired) while this item was waiting:
				// put it back until the same user signs in again.
				if (!this.mayStart()) {
					item.status = "queued";
					item.loaded = 0;
					break;
				}
				let err = null;
				const limit = this.uploadLimit();
				if (limit && item.file.size > limit) {
					err = new APIError(413, "request body too large");
				} else if (!item.overwrite && item.file.size >= PREFLIGHT_MIN_SIZE) {
					item.abort = () => {
						item.cancelled = true;
					};
					err = await this.checkTarget(item);
					item.abort = null;
					if (item.cancelled)
						err = new APIError(0, "aborted", { aborted: true });
				}
				// The queue was reset (another user signed in) while waiting.
				if (item.removed) err = new APIError(0, "aborted", { aborted: true });
				if (!err && !this.mayStart()) {
					item.status = "queued";
					item.loaded = 0;
					break;
				}
				if (!err) {
					const { promise, abort } = uploadFile({
						dir: item.dir,
						relPath: item.relPath,
						file: item.file,
						overwrite: item.overwrite,
						onProgress: (loaded, total) => {
							item.loaded = loaded;
							item.total = total;
							this.renderProgress(item);
						},
					});
					item.abort = abort;
					try {
						await promise;
						item.status = "done";
						item.loaded = item.total;
						if (this.opts.onUploaded) this.opts.onUploaded(item);
						break;
					} catch (uploadErr) {
						item.abort = null;
						err = uploadErr;
					}
					if (err.status === 0 && !err.aborted)
						err = await this.diagnose(item, err);
				}
				if (err.aborted || item.removed) {
					item.status = "cancelled";
					break;
				}
				if (err.status === 409 && !item.overwrite) {
					item.status = "conflict";
					this.renderStatus(item);
					const action = await this.resolveConflict(item);
					if (item.status !== "conflict") break; // cancelled while waiting
					if (action === "overwrite") {
						item.overwrite = true;
						item.status = "uploading";
						item.loaded = 0;
						this.renderStatus(item);
						continue;
					}
					item.status = "skipped";
					break;
				}
				item.status = "error";
				item.error = this.opts.errorMessage(err);
				break;
			}
		} finally {
			item.abort = null;
			this.active--;
			this.renderStatus(item);
			this.pump();
		}
	}

	uploadLimit() {
		return this.opts.maxUploadSize ? this.opts.maxUploadSize() : 0;
	}

	/**
	 * Checks the upload target before sending the body. Returns an APIError
	 * (409 if a file exists, 400 if a folder is in the way) or null.
	 */
	async checkTarget(item) {
		const target = [item.dir, item.relPath].filter(Boolean).join("/");
		try {
			const res = await stat(target);
			if (!res?.entry) return null;
			return res.entry.isDir
				? new APIError(400, "is a directory")
				: new APIError(409, "file or directory already exists");
		} catch {
			// Missing (404) is the normal case; other problems surface on upload.
			return null;
		}
	}

	/** Explains a network error that may hide an early 409 or 413 response. */
	async diagnose(item, err) {
		const limit = this.uploadLimit();
		if (limit && item.file.size + MULTIPART_OVERHEAD > limit)
			return new APIError(413, "request body too large");
		if (!item.overwrite) return (await this.checkTarget(item)) || err;
		return err;
	}

	/** Serializes conflict questions so only one dialog is open at a time. */
	resolveConflict(item) {
		const ask = async () => {
			if (this.policy) return this.policy;
			if (item.status !== "conflict") return "skip";
			const { action, all } = await this.opts.askConflict(item);
			if (all) this.policy = action;
			return action;
		};
		const result = this.conflictChain.then(ask);
		this.conflictChain = result.catch(() => {});
		return result;
	}

	cancel(item) {
		if (item.status === "uploading" && item.abort) {
			item.abort();
		} else if (item.status === "queued" || item.status === "conflict") {
			item.status = "cancelled";
			this.renderStatus(item);
			this.pump();
		}
	}

	retry(item) {
		if (item.status !== "error" && item.status !== "cancelled") return;
		item.status = "queued";
		item.overwrite = false;
		item.loaded = 0;
		item.error = "";
		this.renderStatus(item);
		this.pump();
	}

	cancelAll() {
		for (const item of this.items) this.cancel(item);
	}

	/**
	 * Cancels every upload and forgets all items. Used when the signed-in user
	 * changes: queued uploads must never be sent with another user's session.
	 */
	reset() {
		for (const item of this.items) {
			item.removed = true;
			this.cancel(item);
			item.el.remove();
		}
		this.cancelAutoHide();
		this.items = [];
		this.policy = null;
		this.wasBusy = false;
		this.root.hidden = true;
		this.updateSummary();
	}

	clearFinished() {
		this.cancelAutoHide();
		this.items = this.items.filter((item) => {
			if (ACTIVE.has(item.status)) return true;
			item.el.remove();
			return false;
		});
		if (!this.items.length) this.root.hidden = true;
		this.updateSummary();
	}

	close() {
		if (this.busy) return;
		this.clearFinished();
		this.root.hidden = true;
	}

	setCollapsed(collapsed) {
		this.collapsed = collapsed;
		this.root.classList.toggle("collapsed", collapsed);
		this.toggleBtn.setAttribute("aria-expanded", String(!collapsed));
	}

	renderItem(item) {
		item.progressEl = h("progress", {
			class: "upload-progress",
			max: 1,
			value: 0,
			"aria-label": item.relPath,
		});
		item.statusEl = h("span", { class: "upload-status" });
		item.actionBtn = h("button", { type: "button", class: "icon-btn small" });
		item.actionBtn.addEventListener("click", () => {
			if (ACTIVE.has(item.status)) this.cancel(item);
			else this.retry(item);
		});
		item.el = h(
			"li",
			{ class: "upload-item" },
			icon(fileKind(item.file.name, false), "upload-icon"),
			h(
				"div",
				{ class: "upload-main" },
				h(
					"div",
					{ class: "upload-line" },
					h(
						"span",
						{ class: "upload-name", title: item.relPath },
						item.relPath,
					),
					h("span", { class: "upload-size" }, formatSize(item.file.size)),
				),
				item.progressEl,
				item.statusEl,
			),
			item.actionBtn,
		);
		this.renderStatus(item);
	}

	renderStatus(item) {
		item.el.dataset.status = item.status;
		let text;
		switch (item.status) {
			case "queued":
				text = t("upQueued");
				break;
			case "uploading":
				text = percent(item);
				break;
			case "conflict":
				text = t("upConflict");
				break;
			case "done":
				text = t("upDone");
				break;
			case "skipped":
				text = t("upSkipped");
				break;
			case "cancelled":
				text = t("upCancelled");
				break;
			default:
				text = item.error || t("upFailed");
		}
		item.statusEl.textContent = text;
		item.progressEl.max = Math.max(item.total, 1);
		item.progressEl.value =
			item.status === "done" ? item.progressEl.max : item.loaded;

		const active = ACTIVE.has(item.status);
		const retryable = item.status === "error" || item.status === "cancelled";
		item.actionBtn.hidden = !active && !retryable;
		const label = active
			? t("cancelUpload", item.relPath)
			: t("retryUpload", item.relPath);
		item.actionBtn.setAttribute("aria-label", label);
		item.actionBtn.title = active ? t("cancel") : t("retry");
		item.actionBtn.replaceChildren(icon(active ? "close" : "retry"));
		this.updateSummary();
	}

	renderProgress(item) {
		item.progressEl.max = Math.max(item.total, 1);
		item.progressEl.value = item.loaded;
		item.statusEl.textContent = percent(item);
		if (!this.frame) {
			this.frame = requestAnimationFrame(() => {
				this.frame = 0;
				this.updateSummary();
			});
		}
	}

	updateSummary() {
		const relevant = this.items.filter(
			(item) => item.status !== "cancelled" && item.status !== "skipped",
		);
		const done = this.items.filter((item) => item.status === "done").length;
		const failed = this.items.filter((item) => item.status === "error").length;
		const busy = this.busy;
		let loaded = 0;
		let total = 0;
		for (const item of relevant) {
			const size = Math.max(item.total, 1);
			total += size;
			loaded +=
				item.status === "done" || item.status === "error"
					? size
					: Math.min(item.loaded, size);
		}
		if (busy) {
			const pending = this.items.filter((item) =>
				ACTIVE.has(item.status),
			).length;
			this.titleEl.textContent = t("uploadingCount", pending);
		} else if (failed) {
			this.titleEl.textContent = t("uploadsFailed", failed);
		} else {
			this.titleEl.textContent = t("uploadsDone", done);
		}
		this.overallEl.max = Math.max(total, 1);
		this.overallEl.value = total ? loaded : 0;
		this.root.classList.toggle("has-errors", failed > 0);
		this.cancelAllBtn.hidden = !busy;
		this.closeBtn.hidden = busy;
		this.clearBtn.hidden = this.items.every((item) => ACTIVE.has(item.status));
	}
}

function percent(item) {
	const total = Math.max(item.total, 1);
	return `${Math.min(100, Math.floor((item.loaded / total) * 100))}%`;
}
