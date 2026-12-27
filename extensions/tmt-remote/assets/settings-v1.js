import { ClientError, RefusalError, ReopenSessionError, management, members, reopenSession } from "/sdk/remote-v1.js";
//#region src/remote-routes.ts
var REMOTE_ITEMS = [
	{
		id: "remotes",
		path: "/remote/",
		label: "My Remotes",
		title: "My Remotes",
		page: "settings"
	},
	{
		id: "overview",
		path: "/remote/overview",
		label: "Overview",
		title: "Overview",
		page: "landing"
	},
	{
		id: "members",
		path: "/remote/members",
		label: "People",
		title: "People",
		page: "settings"
	},
	{
		id: "my-devices",
		path: "/remote/my-devices",
		label: "My devices",
		title: "My devices",
		page: "settings"
	},
	{
		id: "settings",
		path: "/remote/settings",
		label: "Settings",
		title: "Settings",
		page: "settings"
	}
];
[...REMOTE_ITEMS.filter((item) => item.id !== "remotes").map((item) => item.path), remotePath("remotes")];
function remotePath(id) {
	return REMOTE_ITEMS.find((item) => item.id === id).path;
}
/** Removed pre-launch paths have no alias or redirect. */
function remoteItem(pathname) {
	return REMOTE_ITEMS.find((item) => item.path === pathname || pathname === "/remote" && item.id === "remotes");
}
//#endregion
//#region src/remote-state.ts
/** A display observation only; pairing and sending permissions never imply a role. */
function remoteRole(role) {
	return role === "owner" ? "Admin" : role === "user" ? "Member" : "Role unknown";
}
/** M1 browser-role display from the existing readable management observation; grants nothing. */
function managementRole(access, settingsWrite) {
	if (access !== "live") return void 0;
	return settingsWrite === true ? "owner" : settingsWrite === false ? "user" : void 0;
}
/** Foreign references stay unchecked. Unknown input does not become an offline verdict. */
function remoteState(state, current = true) {
	if (!current) return {
		text: "Not checked",
		word: "not checked",
		mark: "◌",
		tone: "muted",
		action: ""
	};
	const known = {
		Connected: [
			"Connected",
			"connected",
			"●",
			""
		],
		Checking: [
			"Checking…",
			"connecting",
			"◌",
			""
		],
		"Access ended": [
			"Access ended",
			"access ended",
			"✗",
			"Pair again"
		],
		"Different machine": [
			"Different machine",
			"different machine",
			"?",
			"Pair again"
		],
		"Not paired": [
			"Not paired",
			"not paired",
			"?",
			"Pair again"
		],
		"Pairing unreadable": [
			"Pairing unreadable",
			"pairing unreadable",
			"?",
			"Pair again"
		],
		Offline: [
			"Offline",
			"offline",
			"✗",
			"Retry"
		],
		Unconfirmed: [
			"Connection unconfirmed",
			"unconfirmed",
			"?",
			"Retry"
		],
		"Not accepted": [
			"Not accepted",
			"not accepted",
			"?",
			"Retry"
		],
		"Can't reach Remote": [
			"Connection unconfirmed",
			"unconfirmed",
			"?",
			"Retry"
		]
	};
	const value = Object.hasOwn(known, state) ? known[state] : void 0;
	if (!value) return {
		text: "Status unknown",
		word: "unknown",
		mark: "?",
		tone: "muted",
		action: ""
	};
	const [text, word, mark, action] = value;
	return {
		text,
		word,
		mark,
		action,
		tone: "neutral"
	};
}
/** The native page's door root, shared by the registry projection and current-row check. */
function currentDoor(pageUrl) {
	const root = new URL("./", pageUrl);
	if (root.pathname === "/remote/") root.pathname = "/";
	return root.href;
}
/** Both page owners and the menu identify the current Local row by the same door root. */
function currentRemote(entry, address, pageUrl) {
	return entry.kind === "local" && (entry.url === address || new URL(entry.url).href === currentDoor(pageUrl));
}
//#endregion
//#region src/settings-controls.ts
/** Keep the last admitted name separate from the draft. A rename may finish after
* the user has already started typing a different name, even the old one. */
function syncDeviceName(field, admitted, submitted) {
	if (field.value === (submitted ?? field.defaultValue) && field.value !== admitted) field.value = admitted;
	if (field.defaultValue !== admitted) field.defaultValue = admitted;
}
/** Keep decimal text exact beyond Number.MAX_SAFE_INTEGER. The door admits positive uint64s. */
function sessionLimitError(value) {
	if (!/^[1-9][0-9]*$/.test(value)) return "Enter a whole number of 1 or more with no leading zeros.";
	const maximum = "18446744073709551615";
	if (value.length > 20 || value.length === 20 && value > maximum) return `Enter ${maximum} or less.`;
	return "";
}
/** Static settings choices; values are drafts, never management authority. */
function settingsChoice(trigger, surface, signal) {
	const options = [...surface.querySelectorAll("[role=option]")];
	const enabled = () => options.filter((option) => !option.disabled);
	const opened = () => surface.matches(":popover-open");
	function close(refocus = false) {
		if (opened()) surface.hidePopover();
		trigger.setAttribute("aria-expanded", "false");
		if (refocus && !trigger.disabled) trigger.focus({ preventScroll: true });
	}
	function place() {
		const anchor = trigger.getBoundingClientRect();
		const viewport = window.visualViewport;
		const left = viewport?.offsetLeft ?? 0;
		const top = viewport?.offsetTop ?? 0;
		const width = viewport?.width ?? document.documentElement.clientWidth;
		const height = viewport?.height ?? innerHeight;
		surface.style.maxWidth = `${Math.max(0, width - 16)}px`;
		surface.style.width = `${Math.min(anchor.width, width - 16)}px`;
		surface.style.maxHeight = `${height - 16}px`;
		const box = surface.getBoundingClientRect();
		const below = top + height - anchor.bottom - 8;
		const above = anchor.top - top - 8;
		const up = box.height > below && above > below;
		surface.style.left = `${Math.max(left + 8, Math.min(anchor.left, left + width - box.width - 8))}px`;
		surface.style.maxHeight = `${Math.max(0, up ? above : below)}px`;
		surface.style.top = `${up ? Math.max(top + 8, anchor.top - Math.min(box.height, above)) : anchor.bottom}px`;
	}
	function open(last = false) {
		if (trigger.disabled) return;
		if (!opened()) surface.showPopover();
		trigger.setAttribute("aria-expanded", "true");
		place();
		search = "";
		const items = enabled();
		(items.find((option) => option.dataset.value === trigger.value) ?? (last ? items.at(-1) : items[0]))?.focus();
	}
	let pointerOpen = false;
	let search = "";
	let searchAt = 0;
	trigger.addEventListener("pointerdown", () => {
		pointerOpen = opened();
	});
	trigger.addEventListener("click", (event) => {
		const dismiss = event.detail > 0 && pointerOpen;
		pointerOpen = false;
		if (dismiss || opened()) close();
		else open();
	});
	trigger.addEventListener("keydown", (event) => {
		if (event.key === "ArrowDown" || event.key === "ArrowUp") {
			event.preventDefault();
			open(event.key === "ArrowUp");
		}
	});
	for (const option of options) option.addEventListener("click", () => {
		if (trigger.disabled || option.disabled) return;
		trigger.value = option.dataset.value;
		close(true);
		trigger.dispatchEvent(new Event("change", { bubbles: true }));
	});
	surface.addEventListener("toggle", () => {
		trigger.setAttribute("aria-expanded", String(opened()));
	});
	surface.addEventListener("focusin", () => {
		for (const option of options) option.tabIndex = option === document.activeElement ? 0 : -1;
	});
	surface.addEventListener("keydown", (event) => {
		if (event.key === "Escape" || event.key === "Tab") {
			if (event.key === "Escape") event.preventDefault();
			close(true);
			return;
		}
		if (event.isComposing || event.altKey || event.ctrlKey || event.metaKey) return;
		const items = enabled();
		const at = items.findIndex((option) => option === document.activeElement);
		let next;
		if (event.key === "ArrowDown") next = items[(at + 1) % items.length];
		else if (event.key === "ArrowUp") next = items[(at - 1 + items.length) % items.length];
		else if (event.key === "Home") next = items[0];
		else if (event.key === "End") next = items.at(-1);
		else if (event.key.length === 1 && event.key !== " ") {
			const now = performance.now();
			search = (now - searchAt > 700 ? "" : search) + event.key.toLowerCase();
			searchAt = now;
			next = [...items.slice(at + 1), ...items.slice(0, at + 1)].find((option) => option.textContent?.trim().toLowerCase().startsWith(search));
		} else return;
		event.preventDefault();
		next?.focus();
	});
	const reposition = () => {
		if (opened()) place();
	};
	window.addEventListener("resize", reposition, { signal });
	window.addEventListener("scroll", reposition, {
		capture: true,
		signal
	});
	window.visualViewport?.addEventListener("resize", reposition, { signal });
	window.visualViewport?.addEventListener("scroll", reposition, { signal });
	return () => {
		for (const option of options) {
			option.disabled = trigger.disabled || option.dataset.value === "default";
			option.setAttribute("aria-selected", String(option.dataset.value === trigger.value));
		}
		trigger.querySelector("[data-choice-value]").textContent = options.find((option) => option.dataset.value === trigger.value)?.textContent?.trim() ?? "";
		if (trigger.disabled) close();
	};
}
//#endregion
//#region ../../../../design/browser-ui/src/icon-action-tooltip.ts
var activeTooltips = /* @__PURE__ */ new WeakMap();
/** Help has one ephemeral owner per document, independent of menu/dialog state. */
function claimIconActionTooltip(owner, dismiss) {
	activeTooltips.get(owner)?.();
	activeTooltips.set(owner, dismiss);
	return () => {
		if (activeTooltips.get(owner) === dismiss) activeTooltips.delete(owner);
	};
}
function iconActionTooltipPosition(anchor, tooltipWidth, tooltipHeight, viewport, gutter, side) {
	if (side === "start") {
		const maxWidth = Math.max(0, anchor.left - viewport.left - gutter);
		const maxHeight = Math.max(0, viewport.height - gutter * 2);
		const height = Math.min(tooltipHeight, maxHeight);
		return {
			left: anchor.left - Math.min(tooltipWidth, maxWidth),
			top: Math.max(viewport.top + gutter, Math.min((anchor.top + anchor.bottom - height) / 2, viewport.top + viewport.height - gutter - height)),
			maxWidth,
			maxHeight
		};
	}
	const maxWidth = Math.max(0, viewport.width - gutter * 2);
	const width = Math.min(tooltipWidth, maxWidth);
	const leftEdge = viewport.left + gutter;
	const belowTop = Math.max(viewport.top, anchor.bottom);
	const below = Math.max(0, viewport.top + viewport.height - gutter - belowTop);
	const offset = side === "above" ? gutter : 0;
	const above = Math.max(0, anchor.top - viewport.top - gutter - offset);
	const flipped = side === "above" || tooltipHeight > below && above > below;
	const maxHeight = flipped ? above : below;
	const placedTop = flipped ? anchor.top - offset - Math.min(tooltipHeight, maxHeight) : belowTop;
	const top = side === "above" ? Math.max(viewport.top + gutter, placedTop) : placedTop;
	return {
		left: Math.max(leftEdge, Math.min((anchor.left + anchor.right - width) / 2, viewport.left + viewport.width - gutter - width)),
		top,
		maxWidth,
		maxHeight
	};
}
function placeIconActionTooltip(anchor, tooltip, side) {
	const view = anchor.ownerDocument.defaultView;
	if (!view) return () => {};
	const viewport = view.visualViewport;
	const scope = anchor.closest("[data-tmt-ds-scope]");
	const place = () => {
		const box = anchor.getBoundingClientRect();
		if (!anchor.isConnected || !box.width || !box.height) {
			if (tooltip.matches(":popover-open")) tooltip.hidePopover();
			if (scope) tooltip.hidden = true;
			return;
		}
		tooltip.style.padding = side === "start" ? "0 var(--tmt-ui-toggle-gap) 0 0" : "";
		const padding = view.getComputedStyle(tooltip);
		const gutter = Number.parseFloat(side === "start" ? padding.paddingRight : padding.paddingTop) || 0;
		const scopeBox = scope?.getBoundingClientRect();
		const bounds = scopeBox ?? {
			left: viewport?.offsetLeft ?? 0,
			top: viewport?.offsetTop ?? 0,
			width: viewport?.width ?? view.innerWidth,
			height: viewport?.height ?? view.innerHeight
		};
		tooltip.style.maxWidth = `${Math.max(0, bounds.width - gutter * 2)}px`;
		const tooltipBox = tooltip.getBoundingClientRect();
		const next = iconActionTooltipPosition(box, tooltipBox.width, Math.max(tooltipBox.height, tooltip.scrollHeight), bounds, gutter, side);
		const containing = scope ? tooltip.offsetParent?.getBoundingClientRect() ?? scopeBox : void 0;
		tooltip.style.left = `${next.left - (containing?.left ?? 0)}px`;
		tooltip.style.top = `${next.top - (containing?.top ?? 0)}px`;
		tooltip.style.maxHeight = `${next.maxHeight}px`;
	};
	place();
	const observer = new ResizeObserver(place);
	observer.observe(anchor);
	observer.observe(tooltip);
	if (scope) observer.observe(scope);
	view.addEventListener("resize", place);
	view.addEventListener("scroll", place, true);
	viewport?.addEventListener("resize", place);
	viewport?.addEventListener("scroll", place);
	return () => {
		observer.disconnect();
		view.removeEventListener("resize", place);
		view.removeEventListener("scroll", place, true);
		viewport?.removeEventListener("resize", place);
		viewport?.removeEventListener("scroll", place);
	};
}
var escapeFocus = /* @__PURE__ */ new WeakSet();
function guardEscapeFocus(document) {
	escapeFocus.add(document);
	const clear = () => {
		escapeFocus.delete(document);
		document.removeEventListener("keydown", nextKey, true);
	};
	const nextKey = (event) => {
		if (event.key !== "Escape") clear();
	};
	document.addEventListener("keydown", nextKey, true);
	document.defaultView?.requestAnimationFrame(clear);
}
var givenFocus = /* @__PURE__ */ new WeakSet();
/** Internal binding shared by icon renderers; activation and its busy fence stay with the caller. */
function bindIconActionTooltip(wrapper, button, tooltip, placement) {
	const document = button.ownerDocument;
	const view = document.defaultView;
	const scope = wrapper.closest("[data-tmt-ds-scope]");
	if (scope) {
		tooltip.removeAttribute("popover");
		tooltip.hidden = true;
	}
	const isOpen = () => scope ? !tooltip.hidden : tooltip.matches(":popover-open");
	let hovered = false;
	let focused = false;
	let dismissed = false;
	let disposed = false;
	let expanded = button.getAttribute("aria-expanded") === "true";
	let returnGuard = false;
	let returnFrame;
	let release;
	let position;
	const close = () => {
		position?.();
		position = void 0;
		release?.();
		release = void 0;
		document.removeEventListener("keydown", escape, true);
		if (scope) {
			tooltip.hidden = true;
			tooltip.removeAttribute("data-tmt-ds-open");
		} else if (tooltip.matches(":popover-open")) tooltip.hidePopover();
	};
	const dismiss = () => {
		dismissed = true;
		close();
	};
	const escape = (event) => {
		if (event.key !== "Escape" || !isOpen() || scope && !scope.contains(event.target)) return;
		dismiss();
		guardEscapeFocus(document);
	};
	const paint = () => {
		if (!(!disposed && (hovered || focused) && !dismissed && !expanded && button.isConnected && button.getClientRects().length > 0)) {
			close();
			return;
		}
		if (isOpen()) return;
		const anchor = placement?.anchor ? placement.anchor() : button;
		if (!anchor?.isConnected) return;
		release = claimIconActionTooltip(scope ?? document, dismiss);
		if (scope) {
			tooltip.hidden = false;
			tooltip.setAttribute("data-tmt-ds-open", "");
		} else tooltip.showPopover();
		position = placeIconActionTooltip(anchor, tooltip, placement?.side);
		document.addEventListener("keydown", escape, true);
	};
	const clearReturnGuard = () => {
		returnGuard = false;
		document.removeEventListener("keydown", returnKey, true);
		if (returnFrame !== void 0) view.cancelAnimationFrame(returnFrame);
		returnFrame = void 0;
	};
	const returnKey = (event) => {
		if (event.key !== "Escape") clearReturnGuard();
	};
	const refresh = () => {
		const next = button.getAttribute("aria-expanded") === "true";
		if (expanded && !next) {
			clearReturnGuard();
			returnGuard = true;
			document.addEventListener("keydown", returnKey, true);
			returnFrame = view.requestAnimationFrame(clearReturnGuard);
		}
		expanded = next;
		if (expanded) dismissed = true;
		paint();
	};
	const move = () => {
		if (!hovered) {
			hovered = true;
			dismissed = false;
		}
		refresh();
	};
	const leave = () => {
		hovered = false;
		refresh();
	};
	const focus = () => {
		if (!button.matches(":focus-visible")) return;
		focused = true;
		expanded = button.getAttribute("aria-expanded") === "true";
		dismissed = expanded || returnGuard || escapeFocus.has(document) || givenFocus.has(document);
		paint();
	};
	const blur = () => {
		focused = false;
		refresh();
	};
	wrapper.addEventListener("pointermove", move);
	wrapper.addEventListener("pointerleave", leave);
	button.addEventListener("focus", focus);
	button.addEventListener("blur", blur);
	return {
		refresh,
		dismiss,
		dispose() {
			if (disposed) return;
			disposed = true;
			close();
			clearReturnGuard();
			wrapper.removeEventListener("pointermove", move);
			wrapper.removeEventListener("pointerleave", leave);
			button.removeEventListener("focus", focus);
			button.removeEventListener("blur", blur);
		}
	};
}
//#endregion
//#region ../../../../design/browser-ui/src/shell-icons.ts
/**
* Lucide 1.52.0 (ISC, see `LICENSE.lucide`) node data for the shell, so static hosts draw the
* same icons without a React or Lucide runtime. The module icon allow-list below is the subset
* of Remote's describe contract; an unknown name falls back to `box`.
*/
var shellIconNodes = {
	list: [["path", { d: "M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01" }]],
	bookmark: [["path", { d: "m19 21-7-4-7 4V5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2z" }]],
	"layout-grid": [
		["rect", {
			width: "7",
			height: "7",
			x: "3",
			y: "3",
			rx: "1"
		}],
		["rect", {
			width: "7",
			height: "7",
			x: "14",
			y: "3",
			rx: "1"
		}],
		["rect", {
			width: "7",
			height: "7",
			x: "14",
			y: "14",
			rx: "1"
		}],
		["rect", {
			width: "7",
			height: "7",
			x: "3",
			y: "14",
			rx: "1"
		}]
	],
	"layout-dashboard": [
		["rect", {
			width: "7",
			height: "9",
			x: "3",
			y: "3",
			rx: "1"
		}],
		["rect", {
			width: "7",
			height: "5",
			x: "14",
			y: "3",
			rx: "1"
		}],
		["rect", {
			width: "7",
			height: "9",
			x: "14",
			y: "12",
			rx: "1"
		}],
		["rect", {
			width: "7",
			height: "5",
			x: "3",
			y: "16",
			rx: "1"
		}]
	],
	plus: [["path", { d: "M12 5v14M5 12h14" }]],
	"grip-vertical": [
		["circle", {
			cx: "9",
			cy: "12",
			r: "1"
		}],
		["circle", {
			cx: "9",
			cy: "5",
			r: "1"
		}],
		["circle", {
			cx: "9",
			cy: "19",
			r: "1"
		}],
		["circle", {
			cx: "15",
			cy: "12",
			r: "1"
		}],
		["circle", {
			cx: "15",
			cy: "5",
			r: "1"
		}],
		["circle", {
			cx: "15",
			cy: "19",
			r: "1"
		}]
	],
	pencil: [["path", { d: "M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z" }], ["path", { d: "m15 5 4 4" }]],
	"trash-2": [
		["path", { d: "M10 11v6" }],
		["path", { d: "M14 11v6" }],
		["path", { d: "M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6" }],
		["path", { d: "M3 6h18" }],
		["path", { d: "M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" }]
	],
	link: [["path", { d: "M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" }], ["path", { d: "M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" }]],
	"external-link": [
		["path", { d: "M15 3h6v6" }],
		["path", { d: "M10 14 21 3" }],
		["path", { d: "M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" }]
	],
	info: [
		["circle", {
			cx: "12",
			cy: "12",
			r: "10"
		}],
		["path", { d: "M12 16v-4" }],
		["path", { d: "M12 8h.01" }]
	],
	sun: [["circle", {
		cx: "12",
		cy: "12",
		r: "4"
	}], ["path", { d: "M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5" }]],
	house: [["path", { d: "M15 21v-8a1 1 0 0 0-1-1h-4a1 1 0 0 0-1 1v8" }], ["path", { d: "M3 10a2 2 0 0 1 .709-1.528l7-6a2 2 0 0 1 2.582 0l7 6A2 2 0 0 1 21 10v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" }]],
	"file-text": [
		["path", { d: "M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z" }],
		["path", { d: "M14 2v5a1 1 0 0 0 1 1h5" }],
		["path", { d: "M10 9H8" }],
		["path", { d: "M16 13H8" }],
		["path", { d: "M16 17H8" }]
	],
	"monitor-smartphone": [
		["path", { d: "M18 8V6a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h8" }],
		["path", { d: "M10 19v-3.96 3.15" }],
		["path", { d: "M7 19h5" }],
		["rect", {
			width: "6",
			height: "10",
			x: "16",
			y: "12",
			rx: "2"
		}]
	],
	user: [["path", { d: "M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2" }], ["circle", {
		cx: "12",
		cy: "7",
		r: "4"
	}]],
	users: [
		["path", { d: "M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" }],
		["path", { d: "M16 3.128a4 4 0 0 1 0 7.744" }],
		["path", { d: "M22 21v-2a4 4 0 0 0-3-3.87" }],
		["circle", {
			cx: "9",
			cy: "7",
			r: "4"
		}]
	],
	"chart-column": [
		["path", { d: "M3 3v16a2 2 0 0 0 2 2h16" }],
		["path", { d: "M18 17V9" }],
		["path", { d: "M13 17V5" }],
		["path", { d: "M8 17v-3" }]
	],
	search: [["path", { d: "m21 21-4.34-4.34" }], ["circle", {
		cx: "11",
		cy: "11",
		r: "8"
	}]],
	settings: [["path", { d: "M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915" }], ["circle", {
		cx: "12",
		cy: "12",
		r: "3"
	}]],
	box: [
		["path", { d: "M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z" }],
		["path", { d: "m3.3 7 8.7 5 8.7-5" }],
		["path", { d: "M12 22V12" }]
	],
	menu: [
		["path", { d: "M4 5h16" }],
		["path", { d: "M4 12h16" }],
		["path", { d: "M4 19h16" }]
	],
	"chevron-down": [["path", { d: "m6 9 6 6 6-6" }]],
	"chevron-right": [["path", { d: "m9 18 6-6-6-6" }]],
	"triangle-alert": [
		["path", { d: "m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3" }],
		["path", { d: "M12 9v4" }],
		["path", { d: "M12 17h.01" }]
	],
	lock: [["rect", {
		width: "18",
		height: "11",
		x: "3",
		y: "11",
		rx: "2",
		ry: "2"
	}], ["path", { d: "M7 11V7a5 5 0 0 1 10 0v4" }]],
	clock: [["circle", {
		cx: "12",
		cy: "12",
		r: "10"
	}], ["path", { d: "M12 6v6l4 2" }]],
	terminal: [["path", { d: "M12 19h8" }], ["path", { d: "m4 17 6-6-6-6" }]],
	ellipsis: [
		["circle", {
			cx: "12",
			cy: "12",
			r: "1"
		}],
		["circle", {
			cx: "19",
			cy: "12",
			r: "1"
		}],
		["circle", {
			cx: "5",
			cy: "12",
			r: "1"
		}]
	],
	copy: [["rect", {
		width: "14",
		height: "14",
		x: "8",
		y: "8",
		rx: "2",
		ry: "2"
	}], ["path", { d: "M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" }]],
	x: [["path", { d: "M18 6 6 18" }], ["path", { d: "m6 6 12 12" }]],
	"panel-left-close": [
		["rect", {
			width: "18",
			height: "18",
			x: "3",
			y: "3",
			rx: "2"
		}],
		["path", { d: "M9 3v18" }],
		["path", { d: "m16 15-3-3 3-3" }]
	],
	"panel-left-open": [
		["rect", {
			width: "18",
			height: "18",
			x: "3",
			y: "3",
			rx: "2"
		}],
		["path", { d: "M9 3v18" }],
		["path", { d: "m14 9 3 3-3 3" }]
	],
	palette: [
		["path", { d: "M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z" }],
		["circle", {
			cx: "13.5",
			cy: "6.5",
			r: ".5",
			fill: "currentColor"
		}],
		["circle", {
			cx: "17.5",
			cy: "10.5",
			r: ".5",
			fill: "currentColor"
		}],
		["circle", {
			cx: "6.5",
			cy: "12.5",
			r: ".5",
			fill: "currentColor"
		}],
		["circle", {
			cx: "8.5",
			cy: "7.5",
			r: ".5",
			fill: "currentColor"
		}]
	]
};
//#endregion
//#region ../../../../design/browser-ui/src/static.ts
var browserUiClasses = Object.freeze({
	chips: "tmt-ui-chips",
	chip: "tmt-ui-chip",
	chipLabel: "tmt-ui-chip-label",
	chipsAdd: "tmt-ui-chips-add",
	chipsStatus: "tmt-ui-chips-status",
	chipsSurface: "tmt-ui-chips-surface",
	chipsSearch: "tmt-ui-chips-search",
	chipsOption: "tmt-ui-chips-option",
	countChip: "tmt-ui-count-chip",
	count: "tmt-ui-count",
	avatar: "tmt-ui-avatar",
	radio: "tmt-ui-radio",
	choices: "tmt-ui-choices",
	choicesLegend: "tmt-ui-choices-legend",
	choice: "tmt-ui-choice",
	choiceText: "tmt-ui-choice-text",
	choiceDescription: "tmt-ui-choice-description",
	choiceHint: "tmt-ui-choice-hint",
	pager: "tmt-ui-pager",
	pagerPosition: "tmt-ui-pager-position",
	statusTiles: "tmt-ui-status-tiles",
	statusTile: "tmt-ui-status-tile",
	statusTileLabel: "tmt-ui-status-tile-label",
	statusTileValue: "tmt-ui-status-tile-value",
	statusTileDot: "tmt-ui-status-tile-dot",
	stateMark: "tmt-ui-state-mark",
	card: "tmt-ui-card",
	cardHead: "tmt-ui-card-head",
	cardTitle: "tmt-ui-card-title",
	cardMeta: "tmt-ui-card-meta",
	meter: "tmt-ui-meter",
	meterFill: "tmt-ui-meter-fill",
	glyph: "tmt-ui-glyph",
	page: "tmt-ui-page",
	pageHead: "tmt-ui-page-head",
	pageTitle: "tmt-ui-page-title",
	topBarTitlePrefix: "tmt-ui-topbar-title-prefix",
	topBarTitleCurrent: "tmt-ui-topbar-title-current",
	topBarTitleChips: "tmt-ui-topbar-title-chips",
	pageSubtitle: "tmt-ui-page-subtitle",
	stats: "tmt-ui-stats",
	stat: "tmt-ui-stat",
	statValue: "tmt-ui-stat-value",
	statNumber: "tmt-ui-stat-number",
	statCaption: "tmt-ui-stat-caption",
	banner: "tmt-ui-banner",
	bannerHead: "tmt-ui-banner-head",
	bannerRow: "tmt-ui-banner-row",
	facts: "tmt-ui-facts",
	tableScroll: "tmt-ui-table-scroll",
	tableGroup: "tmt-ui-table-group",
	tableGroupToggle: "tmt-ui-table-group-toggle",
	tableGroupCount: "tmt-ui-table-group-count",
	tableSelect: "tmt-ui-table-select",
	tableCompactMeta: "tmt-ui-table-compact-meta",
	tableMono: "tmt-ui-table-mono",
	tableQuiet: "tmt-ui-table-quiet",
	avatarStack: "tmt-ui-avatar-stack",
	glyphTile: "tmt-ui-glyph-tile",
	notifications: "tmt-ui-notifications",
	notification: "tmt-ui-notification",
	notificationStatus: "tmt-ui-notification-status",
	notificationHeading: "tmt-ui-notification-heading",
	notificationTag: "tmt-ui-notification-tag",
	notificationLine: "tmt-ui-notification-line",
	notificationQuote: "tmt-ui-notification-quote",
	notificationWaiting: "tmt-ui-notification-waiting",
	drawer: "tmt-ui-drawer",
	drawerHeader: "tmt-ui-drawer-header",
	drawerBody: "tmt-ui-drawer-body",
	dialog: "tmt-ui-dialog",
	dialogHeader: "tmt-ui-dialog-header",
	dialogBody: "tmt-ui-dialog-body",
	dialogActions: "tmt-ui-dialog-actions",
	menu: "tmt-ui-menu",
	menuSurface: "tmt-ui-menu-surface",
	menuItem: "tmt-ui-menu-item",
	command: "tmt-ui-command",
	commandText: "tmt-ui-command-text",
	commandCopy: "tmt-ui-command-copy",
	commandFeedback: "tmt-ui-command-feedback",
	code: "tmt-ui-code",
	header: "tmt-ui-header",
	brand: "tmt-ui-brand",
	mark: "tmt-ui-mark",
	wordmark: "tmt-ui-wordmark",
	heading: "tmt-ui-heading",
	headingSuffix: "tmt-ui-heading-suffix",
	title: "tmt-ui-title",
	caption: "tmt-ui-caption",
	status: "tmt-ui-status",
	actions: "tmt-ui-actions",
	icon: "tmt-ui-icon",
	notice: "tmt-ui-notice",
	noticeMark: "tmt-ui-notice-mark",
	noticeEyebrow: "tmt-ui-notice-eyebrow",
	noticeHeading: "tmt-ui-notice-heading",
	noticeBody: "tmt-ui-notice-body",
	noticeActions: "tmt-ui-notice-actions",
	field: "tmt-ui-field",
	fieldLabel: "tmt-ui-field-label",
	fieldControl: "tmt-ui-field-control",
	searchField: "tmt-ui-search-field",
	fieldDescription: "tmt-ui-field-description",
	fieldError: "tmt-ui-field-error",
	action: "tmt-ui-action",
	actionLabel: "tmt-ui-action-label",
	actionMark: "tmt-ui-action-mark",
	busyMark: "tmt-ui-busy-mark",
	busyDot: "tmt-ui-busy-dot",
	checkbox: "tmt-ui-checkbox",
	checkboxLabel: "tmt-ui-checkbox-label",
	iconAction: "tmt-ui-icon-action",
	iconActionControl: "tmt-ui-icon-action-control",
	iconActionIcon: "tmt-ui-icon-action-icon",
	iconActionTooltip: "tmt-ui-icon-action-tooltip",
	iconActionTooltipLabel: "tmt-ui-icon-action-tooltip-label",
	toggle: "tmt-ui-toggle",
	toggleIndicator: "tmt-ui-toggle-indicator",
	list: "tmt-ui-list",
	listRow: "tmt-ui-list-row",
	listLeading: "tmt-ui-list-leading",
	listTitle: "tmt-ui-list-title",
	listMeta: "tmt-ui-list-meta",
	listLabel: "tmt-ui-list-label",
	listDescription: "tmt-ui-list-description",
	listUpdated: "tmt-ui-list-updated",
	listState: "tmt-ui-list-state",
	listActions: "tmt-ui-list-actions",
	tabs: "tmt-ui-tabs",
	tabsHeader: "tmt-ui-tabs-header",
	tabList: "tmt-ui-tab-list",
	tab: "tmt-ui-tab",
	tabMark: "tmt-ui-tab-mark",
	tabLabel: "tmt-ui-tab-label",
	tabCount: "tmt-ui-tab-count",
	tabsStatus: "tmt-ui-tabs-status",
	tabPanel: "tmt-ui-tab-panel",
	section: "tmt-ui-section",
	sectionHeading: "tmt-ui-section-heading",
	table: "tmt-ui-table",
	disclosure: "tmt-ui-disclosure",
	visuallyHidden: "tmt-ui-visually-hidden"
});
/** A three-quarter circle on a 16px canvas, shared by React and the static host. */
var busyArc = "M8 2a6 6 0 1 1-6 6";
var SVG$1 = "http://www.w3.org/2000/svg";
function busySvg(doc) {
	const svg = doc.createElementNS(SVG$1, "svg");
	svg.setAttribute("viewBox", "0 0 16 16");
	const arc = doc.createElementNS(SVG$1, "path");
	arc.setAttribute("class", browserUiClasses.busyDot);
	arc.setAttribute("d", busyArc);
	svg.append(arc);
	return svg;
}
/** The busy mark alone, for a framework-free wait such as a route that is still loading. */
function createBusyMark(doc = document) {
	const busy = doc.createElement("span");
	busy.className = browserUiClasses.busyMark;
	busy.append(busySvg(doc));
	return busy;
}
function createActionMark(doc = document) {
	const mark = doc.createElement("span");
	mark.className = browserUiClasses.actionMark;
	mark.setAttribute("aria-hidden", "true");
	mark.dataset.busy = "false";
	mark.append(createBusyMark(doc));
	return mark;
}
//#endregion
//#region ../../../../design/browser-ui/src/glyph.ts
var SVG = "http://www.w3.org/2000/svg";
/** A line icon from the shared icon nodes, for a framework-free page: it takes the text colour. */
function createIcon(name, doc = document) {
	const svg = doc.createElementNS(SVG, "svg");
	svg.setAttribute("class", browserUiClasses.glyph);
	svg.setAttribute("viewBox", "0 0 24 24");
	svg.setAttribute("aria-hidden", "true");
	for (const [tag, attributes] of shellIconNodes[name]) {
		const node = doc.createElementNS(SVG, tag);
		for (const [key, value] of Object.entries(attributes)) node.setAttribute(key, value);
		svg.append(node);
	}
	return svg;
}
/^\/colab(?:\/|$)/.test(globalThis.location?.pathname ?? "");
//#endregion
//#region src/remote-menu.ts
function remoteMenu(actions, shell = void 0) {
	if (!shell) return () => {};
	const href = (view) => new URL(remotePath(view), location.href).href;
	let projection;
	let people;
	function paint() {
		const view = projection?.current.connection;
		const showing = remoteItem(location.pathname)?.id;
		const recovery = view?.action;
		const items = REMOTE_ITEMS.map((route) => {
			return {
				id: route.id,
				label: route.label,
				href: href(route.id),
				current: route.id === showing,
				total: route.id === "remotes" ? projection?.rows.length : route.id === "members" ? people : void 0,
				totalLabel: route.id === "members" && people ? `${people} ${people === 1 ? "person" : "people"}` : void 0
			};
		});
		shell.setMenu({
			title: "Remote",
			groups: [{
				leading: true,
				label: "This Remote",
				items,
				action: recovery ? {
					icon: "link",
					label: recovery,
					onActivate: () => actions.recover(recovery)
				} : void 0
			}]
		});
	}
	paint();
	window.addEventListener("popstate", paint, { signal: shell.signal });
	const refresh = () => {
		paint();
		actions.refresh();
	};
	const entered = (event) => {
		const menu = event.target?.closest?.(".tmt-ui-module-menu, .tmt-ui-rail-sub");
		if (menu && !menu.contains(event.relatedTarget)) refresh();
	};
	document.addEventListener("pointerover", entered, { signal: shell.signal });
	document.addEventListener("focusin", entered, { signal: shell.signal });
	return (next, memberCount) => {
		projection = next;
		people = memberCount;
		if (next.current.connection.word === "connected" && next.address) shell.describe(next.address);
		paint();
	};
}
//#endregion
//#region ../../../../design/browser-ui/src/overlay.ts
/** Modified, repeated and composing keys cannot dismiss an actionable layer. */
function admitsOverlayEscape(event) {
	return event.isTrusted && !event.repeat && !(event.nativeEvent?.isComposing ?? event.isComposing) && event.keyCode !== 229 && !event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey;
}
function restoreOverlayFocus(origin, fallback) {
	const usable = (node) => node instanceof HTMLElement && node.isConnected && node.getClientRects().length > 0 && !node.closest("[inert]") && !node.matches(":disabled");
	if (usable(origin)) origin.focus({ preventScroll: true });
	else {
		const node = fallback?.() ?? null;
		if (usable(node)) node.focus({ preventScroll: true });
	}
}
function outsideOverlay(node, x, y) {
	const box = node.getBoundingClientRect();
	return x < box.left || x >= box.right || y < box.top || y >= box.bottom;
}
//#endregion
//#region ../../../../design/browser-ui/src/menu-position.ts
/** Menus share the leaf's below/flip/clamp rule, aligning to the trigger's end. */
function browserMenuPosition(anchor, width, height, viewport, gutter = 8) {
	const placed = iconActionTooltipPosition(anchor, width, height, viewport, gutter);
	return {
		...placed,
		left: Math.max(viewport.left + gutter, Math.min(anchor.right - Math.min(width, placed.maxWidth), viewport.left + viewport.width - gutter - Math.min(width, placed.maxWidth)))
	};
}
//#endregion
//#region ../../../../design/browser-ui/src/popup.ts
var activePopups = /* @__PURE__ */ new WeakMap();
/** Menu and combobox surfaces share one replacement owner, without owning host commands. */
function claimBrowserPopup(document, dismiss) {
	activePopups.get(document)?.();
	activePopups.set(document, dismiss);
	return () => {
		if (activePopups.get(document) === dismiss) activePopups.delete(document);
	};
}
/** One scope owns its popup and outside-pointer listener for the same lifetime. */
function claimScopedBrowserPopup(anchor, surface, dismiss) {
	const scope = anchor.closest("[data-tmt-ds-scope]");
	const release = claimBrowserPopup(scope ?? anchor.ownerDocument, dismiss);
	const outside = (event) => {
		if (event.target instanceof Node && !surface.contains(event.target) && !anchor.contains(event.target)) dismiss();
	};
	scope?.addEventListener("pointerdown", outside, true);
	return {
		scope,
		release() {
			scope?.removeEventListener("pointerdown", outside, true);
			release();
		}
	};
}
function placeBrowserPopup(anchor, surface, dismiss, scope = anchor.closest?.("[data-tmt-ds-scope]") ?? null) {
	const view = anchor.ownerDocument.defaultView;
	const viewport = view.visualViewport;
	const place = () => {
		if (!anchor.isConnected || !anchor.getClientRects().length) return dismiss();
		const scopeBox = scope?.getBoundingClientRect();
		const bounds = scope && scopeBox ? {
			left: scopeBox.left + scope.clientLeft,
			top: scopeBox.top + scope.clientTop,
			width: scope.clientWidth,
			height: scope.clientHeight
		} : {
			left: viewport?.offsetLeft ?? 0,
			top: viewport?.offsetTop ?? 0,
			width: viewport?.width ?? view.innerWidth,
			height: viewport?.height ?? view.innerHeight
		};
		surface.style.maxWidth = `${Math.max(0, bounds.width - 16)}px`;
		const box = surface.getBoundingClientRect();
		const position = browserMenuPosition(anchor.getBoundingClientRect(), box.width, Math.max(box.height, surface.scrollHeight + surface.offsetHeight - surface.clientHeight), bounds);
		Object.assign(surface.style, {
			left: `${position.left - (scopeBox?.left ?? 0)}px`,
			top: `${position.top - (scopeBox?.top ?? 0)}px`,
			maxHeight: `${position.maxHeight}px`
		});
	};
	place();
	let frame;
	const observer = new ResizeObserver(() => {
		if (frame !== void 0) return;
		frame = view.requestAnimationFrame(() => {
			frame = void 0;
			place();
		});
	});
	observer.observe(anchor);
	observer.observe(surface);
	if (scope) observer.observe(scope);
	view.addEventListener("resize", place);
	view.addEventListener("scroll", place, true);
	viewport?.addEventListener("resize", place);
	viewport?.addEventListener("scroll", place);
	return () => {
		observer.disconnect();
		if (frame !== void 0) view.cancelAnimationFrame(frame);
		view.removeEventListener("resize", place);
		view.removeEventListener("scroll", place, true);
		viewport?.removeEventListener("resize", place);
		viewport?.removeEventListener("scroll", place);
	};
}
//#endregion
//#region ../../../../design/browser-ui/src/menu-controller.ts
/** Segment items without changing the flat controller order. Unheaded leading items remain ungrouped. */
function menuGroups(items) {
	const groups = [];
	items.forEach((item, index) => {
		if (item.heading || groups.length === 0) groups.push({
			heading: item.heading,
			entries: []
		});
		groups[groups.length - 1].entries.push({
			item,
			index
		});
	});
	return groups;
}
/** One transient menu owner for React and framework-free renderers; commands stay with callers. */
function createMenuController(options) {
	let snapshot = {
		open: false,
		present: false
	};
	const listeners = /* @__PURE__ */ new Set();
	let first = "first";
	let search = {
		text: "",
		at: 0
	};
	let focused;
	let reported = false;
	let disposed = false;
	let detach;
	let cancelExit;
	const enabled = () => options.items().flatMap((item, index) => item.disabled ? [] : [index]);
	const publish = (open, present) => {
		if (snapshot.open === open && snapshot.present === present) return;
		snapshot = {
			open,
			present
		};
		for (const notify of listeners) notify();
	};
	const report = (open) => {
		if (reported === open) return;
		reported = open;
		options.onOpenChange(open);
	};
	const canOpen = () => !disposed && !options.disabled() && (enabled().length > 0 || options.hasDescription());
	function open(edge = "first") {
		if (!canOpen() || snapshot.open) return;
		cancelExit?.();
		cancelExit = void 0;
		first = edge;
		focused = void 0;
		search = {
			text: "",
			at: 0
		};
		publish(true, true);
	}
	function close(refocus = true) {
		if (!snapshot.open) return;
		const node = options.surface();
		publish(false, snapshot.present);
		if (node) {
			node.dataset.state = "closed";
			if (node.open) node.close();
		}
		detach?.();
		report(false);
		if (refocus) restoreOverlayFocus(options.trigger());
		const animations = node?.getAnimations?.() ?? [];
		if (!animations.length) {
			publish(false, false);
			return;
		}
		let current = true;
		cancelExit = () => {
			current = false;
		};
		Promise.allSettled(animations.map((animation) => animation.finished)).then(() => {
			if (current && !snapshot.open && !disposed) {
				cancelExit = void 0;
				publish(false, false);
			}
		});
	}
	function attachSurface() {
		const node = options.surface();
		const anchor = options.trigger();
		if (!snapshot.open || !node || !anchor) return;
		if (!node.isConnected || !anchor.isConnected || !anchor.getClientRects().length) {
			close(false);
			return;
		}
		if (detach) return detach;
		const { scope, release } = claimScopedBrowserPopup(anchor, node, () => close(false));
		let position;
		const cleanup = () => {
			if (detach !== cleanup) return;
			detach = void 0;
			position?.();
			release();
			if (node.open) node.close();
			queueMicrotask(() => {
				const current = options.surface();
				if (!node.isConnected && snapshot.open && (!current || current === node)) close(false);
			});
		};
		detach = cleanup;
		try {
			if (scope) node.show();
			else node.showModal();
			position = placeBrowserPopup(anchor, node, () => close(false), scope);
			if (!snapshot.open) return cleanup;
			report(true);
			if (!snapshot.open) return cleanup;
			const choices = enabled();
			const index = first === "last" ? choices.at(-1) : choices[0];
			focused = index === void 0 ? void 0 : options.items()[index]?.key;
			(index === void 0 ? node : options.entries()[index] ?? node).focus();
		} catch (error) {
			cleanup();
			close(false);
			throw error;
		}
		return cleanup;
	}
	function refresh() {
		const node = options.surface();
		if (!snapshot.open || !node) return;
		const active = node.ownerDocument.activeElement;
		if (active === node) return;
		if (active !== node.ownerDocument.body && (!active || !node.contains(active))) return;
		const entries = options.entries();
		const choices = enabled();
		if (choices.some((index) => entries[index] === active)) return;
		const next = choices.find((index) => options.items()[index].key === focused) ?? choices[0];
		(next === void 0 ? node : entries[next] ?? node).focus();
	}
	return {
		getSnapshot: () => snapshot,
		subscribe(notify) {
			listeners.add(notify);
			return () => {
				listeners.delete(notify);
			};
		},
		canOpen,
		open,
		close,
		attachSurface,
		refresh,
		focused(key) {
			if (snapshot.open) focused = key;
		},
		triggerKey(event) {
			if (!["ArrowDown", "ArrowUp"].includes(event.key) || !event.isTrusted || (event.nativeEvent?.isComposing ?? event.isComposing)) return;
			event.preventDefault();
			open(event.key === "ArrowUp" ? "last" : "first");
		},
		menuKey(event) {
			if (!snapshot.open || event.defaultPrevented) return;
			if (event.key === "Escape") {
				event.preventDefault();
				event.stopPropagation();
				if (admitsOverlayEscape(event)) close();
				return;
			}
			if ((event.nativeEvent?.isComposing ?? event.isComposing) || event.altKey || event.ctrlKey || event.metaKey) return;
			if (event.key === "Tab") {
				close();
				return;
			}
			const choices = enabled();
			const entries = options.entries();
			const at = choices.indexOf(entries.findIndex((node) => node === node?.ownerDocument.activeElement));
			let next;
			if (event.key === "ArrowDown") next = choices[(at + 1) % choices.length];
			else if (event.key === "ArrowUp") next = choices[(at - 1 + choices.length) % choices.length];
			else if (event.key === "Home") next = choices[0];
			else if (event.key === "End") next = choices.at(-1);
			else if (event.key.length === 1 && event.key !== " ") {
				const now = performance.now();
				search = {
					text: (now - search.at > 700 ? "" : search.text) + event.key.toLocaleLowerCase(),
					at: now
				};
				next = [...choices.slice(at + 1), ...choices.slice(0, at + 1)].find((index) => options.items()[index].label.toLocaleLowerCase().startsWith(search.text));
			} else return;
			event.preventDefault();
			if (next !== void 0) {
				focused = options.items()[next]?.key;
				entries[next]?.focus();
			}
		},
		select(key, event) {
			const item = options.items().find((item) => item.key === key);
			if (!snapshot.open || !event.isTrusted || !item || item.disabled) return;
			const select = options.selection();
			close();
			select(key, event);
		},
		nativeClose(event) {
			event.stopPropagation();
			const node = options.surface();
			if (snapshot.open && event.target === node && !node?.open) close();
		},
		cancel(event) {
			event.preventDefault();
			event.stopPropagation();
			if (event.isTrusted) close();
		},
		pointerDown(event) {
			const node = options.surface();
			if (node && event.target === node && outsideOverlay(node, event.clientX, event.clientY)) event.preventDefault();
		},
		surfaceClick(event) {
			const node = options.surface();
			if (!node || event.target !== node || !outsideOverlay(node, event.clientX, event.clientY)) return;
			event.preventDefault();
			event.stopPropagation();
			if (event.isTrusted) close();
		},
		dispose() {
			if (disposed) return;
			close(false);
			detach?.();
			cancelExit?.();
			cancelExit = void 0;
			disposed = true;
			publish(false, false);
			listeners.clear();
		}
	};
}
//#endregion
//#region ../../../../design/browser-ui/src/menu-host.ts
/** Mount the existing menu presentation without a framework; hosts retain values and commands. */
function mountBrowserMenu(container, initial) {
	const document = container.ownerDocument;
	const id = `tmt-menu-${document.defaultView.crypto.randomUUID()}`;
	const root = document.createElement("span");
	root.className = "tmt-ui-menu";
	const wrapper = document.createElement("span");
	const trigger = document.createElement("button");
	trigger.type = "button";
	trigger.setAttribute("aria-haspopup", "menu");
	const tooltip = document.createElement("span");
	tooltip.className = browserUiClasses.iconActionTooltip;
	tooltip.setAttribute("popover", "manual");
	tooltip.setAttribute("aria-hidden", "true");
	const tooltipLabel = document.createElement("span");
	tooltipLabel.className = browserUiClasses.iconActionTooltipLabel;
	tooltip.append(tooltipLabel);
	wrapper.append(trigger, tooltip);
	const surface = document.createElement("dialog");
	surface.className = "tmt-ui-menu-surface";
	surface.tabIndex = -1;
	surface.hidden = true;
	const menu = document.createElement("div");
	menu.id = id;
	menu.setAttribute("role", "menu");
	menu.tabIndex = -1;
	const description = document.createElement("div");
	description.id = `${id}-description`;
	description.className = "tmt-ui-menu-description";
	surface.append(menu);
	root.append(wrapper, surface);
	let options = initial;
	let disposed = false;
	let help;
	const rows = /* @__PURE__ */ new Map();
	const groups = /* @__PURE__ */ new Map();
	function syncChildren(parent, children) {
		for (const [index, child] of children.entries()) if (parent.childNodes[index] !== child) parent.insertBefore(child, parent.childNodes[index] ?? null);
		while (parent.childNodes.length > children.length) parent.lastChild.remove();
	}
	const controller = createMenuController({
		items: () => options.items,
		disabled: () => options.disabled === true,
		hasDescription: () => Boolean(options.description),
		trigger: () => trigger,
		surface: () => surface,
		entries: () => options.items.map((item) => rows.get(item.key)?.button ?? null),
		selection: () => options.onSelect,
		onOpenChange: (open) => options.onOpenChange?.(open)
	});
	const display = (target, content) => target.replaceChildren(typeof content === "string" ? document.createTextNode(content) : content);
	const validate = (next) => {
		if (!next.label.trim()) throw new Error("Menu requires a nonempty label");
		if (new Set(next.items.map((item) => item.key)).size !== next.items.length) throw new Error("Menu item keys must be unique");
	};
	function renderOptions() {
		const iconOnly = options.triggerText === void 0;
		if (!iconOnly && options.presentation) root.dataset.presentation = options.presentation;
		else delete root.dataset.presentation;
		wrapper.className = iconOnly ? browserUiClasses.iconAction : "tmt-ui-menu-trigger-wrapper";
		trigger.className = iconOnly ? `${browserUiClasses.action} ${browserUiClasses.iconActionControl}` : "tmt-ui-menu-trigger";
		if (iconOnly) trigger.dataset.variant = "text";
		else delete trigger.dataset.variant;
		trigger.setAttribute("aria-label", options.label);
		tooltipLabel.textContent = options.label;
		tooltip.hidden = !iconOnly;
		surface.setAttribute("aria-label", options.label);
		if (options.popupLayout === "grouped") surface.dataset.popupLayout = "grouped";
		else delete surface.dataset.popupLayout;
		menu.setAttribute("aria-label", options.label);
		trigger.disabled = !controller.canOpen();
		if (iconOnly) {
			const icon = document.createElement("span");
			icon.className = browserUiClasses.iconActionIcon;
			icon.setAttribute("aria-hidden", "true");
			icon.append(options.icon ?? createIcon("ellipsis", document));
			trigger.replaceChildren(icon);
			help ??= bindIconActionTooltip(wrapper, trigger, tooltip);
		} else {
			help?.dispose();
			help = void 0;
			const label = document.createElement("span");
			label.className = "tmt-ui-menu-value";
			label.textContent = options.triggerText;
			trigger.replaceChildren(label, createIcon("chevron-down", document));
		}
		if (options.description) {
			display(description, options.description);
			menu.setAttribute("aria-describedby", description.id);
		} else menu.removeAttribute("aria-describedby");
		const removed = new Set(rows.keys());
		const children = options.description ? [description] : [];
		for (const [index, item] of options.items.entries()) {
			let row = rows.get(item.key);
			if (!row) {
				const button = document.createElement("button");
				button.type = "button";
				button.className = "tmt-ui-menu-item";
				button.tabIndex = -1;
				button.onclick = (event) => controller.select(item.key, event);
				button.onfocus = () => controller.focused(item.key);
				row = {
					root: document.createElement("div"),
					button,
					label: document.createElement("span"),
					check: document.createElement("span"),
					reason: document.createElement("span")
				};
				row.check.setAttribute("aria-hidden", "true");
				row.check.textContent = "✓";
				row.reason.className = "tmt-ui-menu-reason";
				row.root.append(button);
				rows.set(item.key, row);
			}
			removed.delete(item.key);
			display(row.label, item.content ?? item.label);
			if (item.leadingIcon || item.detail || item.meta !== void 0) {
				const parts = [];
				if (item.leadingIcon) {
					const icon = document.createElement("span");
					icon.className = "tmt-ui-menu-leading-icon";
					icon.setAttribute("aria-hidden", "true");
					icon.append(item.leadingIcon);
					parts.push(icon);
				}
				const label = document.createElement("span");
				label.className = "tmt-ui-menu-label";
				label.append(row.label);
				if (item.detail) {
					const detail = document.createElement("span");
					detail.className = "tmt-ui-menu-detail";
					detail.id = `${id}-detail-${index}`;
					detail.textContent = item.detail;
					label.append(detail);
				}
				parts.push(label);
				if (item.meta !== void 0) {
					const meta = document.createElement("span");
					meta.className = "tmt-ui-menu-meta";
					meta.textContent = item.meta;
					parts.push(meta);
				}
				if (item.checked) parts.push(row.check);
				row.button.replaceChildren(...parts);
				row.button.setAttribute("aria-label", [item.label, item.meta].filter(Boolean).join(" "));
			} else {
				row.button.replaceChildren(row.label, ...item.checked ? [row.check] : []);
				row.button.removeAttribute("aria-label");
			}
			row.button.disabled = item.disabled === true;
			row.button.setAttribute("role", item.role ?? (item.checked === void 0 ? "menuitem" : "menuitemradio"));
			if (item.checked === void 0) row.button.removeAttribute("aria-checked");
			else row.button.setAttribute("aria-checked", String(item.checked));
			if (item.separated && !item.heading) row.button.dataset.separated = "true";
			else delete row.button.dataset.separated;
			if (item.disabledReason) {
				row.reason.id = `${id}-reason-${index}`;
				row.reason.textContent = item.disabledReason;
				if (!row.reason.isConnected) row.root.append(row.reason);
			} else row.reason.remove();
			const described = [item.detail ? `${id}-detail-${index}` : void 0, item.disabledReason ? row.reason.id : void 0].filter(Boolean);
			if (described.length) row.button.setAttribute("aria-describedby", described.join(" "));
			else row.button.removeAttribute("aria-describedby");
			children.push(row.root);
		}
		for (const key of removed) {
			rows.get(key).root.remove();
			rows.delete(key);
		}
		if (options.items.some((item) => item.heading)) {
			const output = options.description ? [description] : [];
			const used = /* @__PURE__ */ new Set();
			for (const [index, group] of menuGroups(options.items).entries()) {
				if (!group.heading) {
					output.push(...group.entries.map(({ item }) => rows.get(item.key).root));
					continue;
				}
				const first = group.entries[0].item;
				let node = groups.get(first.key);
				if (!node) {
					node = {
						root: document.createElement("div"),
						heading: document.createElement("div")
					};
					node.root.setAttribute("role", "group");
					node.heading.className = "tmt-ui-menu-heading";
					groups.set(first.key, node);
				}
				used.add(first.key);
				node.heading.id = `${id}-group-${index}`;
				node.heading.textContent = group.heading;
				if (first.separated) node.heading.dataset.separated = "true";
				else delete node.heading.dataset.separated;
				node.root.setAttribute("aria-labelledby", node.heading.id);
				syncChildren(node.root, [node.heading, ...group.entries.map(({ item }) => rows.get(item.key).root)]);
				output.push(node.root);
			}
			for (const key of groups.keys()) if (!used.has(key)) groups.delete(key);
			syncChildren(menu, output);
		} else {
			groups.clear();
			syncChildren(menu, children);
		}
		controller.refresh();
		help?.refresh();
	}
	function renderState() {
		const { open, present } = controller.getSnapshot();
		trigger.setAttribute("aria-expanded", String(open));
		if (open) trigger.setAttribute("aria-controls", id);
		else trigger.removeAttribute("aria-controls");
		surface.hidden = !present;
		surface.dataset.state = open ? "open" : "closed";
		help?.refresh();
		if (open) controller.attachSurface();
	}
	trigger.onclick = (event) => {
		if (event.isTrusted) {
			help?.dismiss();
			controller.open();
		}
	};
	trigger.onkeydown = controller.triggerKey;
	surface.onkeydown = controller.menuKey;
	surface.onclose = controller.nativeClose;
	surface.oncancel = controller.cancel;
	surface.onpointerdown = controller.pointerDown;
	surface.onclick = controller.surfaceClick;
	validate(initial);
	container.append(root);
	renderOptions();
	const unsubscribe = controller.subscribe(renderState);
	renderState();
	return {
		update(next) {
			if (!disposed) {
				validate(next);
				options = next;
				renderOptions();
				renderState();
			}
		},
		open: () => controller.open(),
		close: () => controller.close(),
		dispose() {
			if (disposed) return;
			disposed = true;
			controller.dispose();
			unsubscribe();
			help?.dispose();
			root.remove();
			rows.clear();
		}
	};
}
//#endregion
//#region ../../../../design/browser-ui/src/list-table-host.ts
/** Framework-free owner for the same table presentation used by the React entry. */
function createListTable(columns, label, className) {
	const root = document.createElement("div");
	root.className = ["tmt-ui-list-table", className].filter(Boolean).join(" ");
	root.setAttribute("role", "table");
	root.setAttribute("aria-label", label);
	const header = document.createElement("div");
	header.className = "tmt-ui-list-columns";
	header.setAttribute("role", "row");
	for (const column of columns) {
		const cell = document.createElement("span");
		cell.setAttribute("role", "columnheader");
		if (column.hideBelow) cell.dataset.hideBelow = column.hideBelow;
		cell.textContent = column.label;
		header.append(cell);
	}
	const body = document.createElement("div");
	body.setAttribute("role", "rowgroup");
	root.append(header, body);
	return {
		root,
		body,
		row(cells, data = {}) {
			if (cells.length !== columns.length) throw new Error("A cell is required for every column.");
			const row = document.createElement("div");
			row.className = "tmt-ui-list-table-row";
			row.setAttribute("role", "row");
			for (const [name, value] of Object.entries(data)) if (value !== void 0) row.setAttribute(`data-${name}`, value);
			cells.forEach((content, index) => {
				const cell = document.createElement("div");
				cell.setAttribute("role", "cell");
				cell.dataset.column = columns[index].id;
				if (columns[index]?.hideBelow) cell.dataset.hideBelow = columns[index].hideBelow;
				cell.append(content);
				row.append(cell);
			});
			return row;
		}
	};
}
/** Framework-free subheader. The caller owns its actions and the top-bar title. */
function createPageSubheader(options) {
	const root = document.createElement("header");
	root.className = "tmt-ui-subheader";
	const text = document.createElement("div");
	text.className = "tmt-ui-subheader-text";
	const heading = document.createElement(`h${options.headingLevel ?? 2}`);
	heading.textContent = options.title;
	if (options.count !== void 0) {
		const count = document.createElement("span");
		count.className = "tmt-ui-shell-count";
		count.textContent = String(options.count);
		heading.append(" ", count);
	}
	text.append(heading);
	if (options.subtitle !== void 0) {
		const subtitle = document.createElement("p");
		subtitle.textContent = options.subtitle;
		text.append(subtitle);
	}
	root.append(text);
	if (options.actions) {
		const actions = document.createElement("div");
		actions.className = "tmt-ui-subheader-actions";
		actions.append(options.actions);
		root.append(actions);
	}
	return root;
}
//#endregion
//#region src/registry-catalog.ts
var RemoteRegistryError = class extends Error {
	code;
	constructor(code, message) {
		super(message);
		this.code = code;
	}
};
var LIMIT = 8192;
var encoder$2 = new TextEncoder();
function valid(condition, message = "The remote name or link is invalid") {
	if (!condition) throw new RemoteRegistryError("REMOTE_SELECTOR_INVALID", message);
}
function fields(value, keys) {
	valid(typeof value === "object" && value !== null && !Array.isArray(value));
	const object = value;
	valid(Object.keys(object).sort().join(",") === [...keys].sort().join(","));
	return object;
}
function name(value) {
	valid(typeof value === "string" && /^[a-z0-9-]{1,63}$/.test(value) && value !== "local");
}
function target(entry) {
	return new URL(entry.url).href;
}
async function reference(alias, address) {
	name(alias);
	valid(typeof address === "string" && address.length <= 8192);
	let url;
	try {
		url = new URL(address);
	} catch {
		valid(false);
	}
	valid(address.length <= 2048 && /^https?:\/\/[A-Za-z0-9.:-]+\/[A-Za-z0-9/_-]*$/.test(address) && address.endsWith("/") && !url.search && !url.hash && !url.username && !url.password);
	return {
		name: alias,
		kind: "local",
		url: address,
		project: null
	};
}
async function parseCatalog(value) {
	const row = fields(value, ["version", "entries"]);
	valid(row.version === 1 && Array.isArray(row.entries));
	valid(row.entries.length <= 16, "This browser can store at most 16 remotes. Remove one before adding another.");
	const entries = [];
	for (const raw of row.entries) {
		const r = fields(raw, [
			"name",
			"kind",
			"url",
			"project"
		]);
		const entry = await reference(r.name, r.url);
		valid(entry.kind === r.kind && entry.project === r.project);
		valid(!entries.some((old) => old.name === entry.name || target(old) === target(entry)));
		entries.push(Object.freeze(entry));
	}
	const catalog = {
		version: 1,
		entries: Object.freeze(entries)
	};
	valid(encoder$2.encode(json(catalog)).length <= LIMIT, "The remote list is too large to store in this browser. Remove one before adding another.");
	return Object.freeze(catalog);
}
function json(catalog) {
	return JSON.stringify(catalog);
}
/** The catalog a stored registry value holds; `undefined` (nothing saved) is the empty catalog. */
async function storedCatalog(raw) {
	valid(raw === void 0 || typeof raw === "string" && raw.length <= 8192 && encoder$2.encode(raw).length <= 8192);
	if (raw === void 0) return {
		version: 1,
		entries: []
	};
	const saved = fields(JSON.parse(raw), ["version", "entries"]);
	valid(saved.version === 1 && Array.isArray(saved.entries) && saved.entries.length <= 16);
	const entries = saved.entries.filter((entry) => {
		return fields(entry, [
			"name",
			"kind",
			"url",
			"project"
		]).kind !== "firestore";
	});
	valid(raw === JSON.stringify({
		version: 1,
		entries: saved.entries
	}));
	const catalog = await parseCatalog({
		version: 1,
		entries
	});
	valid(JSON.stringify({
		version: 1,
		entries
	}) === json(catalog));
	return catalog;
}
new TextEncoder();
function requireValue(condition, label) {
	if (!condition) throw new Error(`Invalid ${label}.`);
}
var BASE64URL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
/** Unpadded RFC 4648 base64url. */
function base64url(bytes) {
	requireValue(bytes instanceof Uint8Array, "base64url bytes");
	let text = "";
	for (let index = 0; index < bytes.length; index += 3) {
		const chunk = bytes[index] << 16 | (bytes[index + 1] ?? 0) << 8 | (bytes[index + 2] ?? 0);
		const symbols = Math.min(4, Math.ceil((bytes.length - index) * 8 / 6));
		for (let symbol = 0; symbol < symbols; symbol++) text += BASE64URL[chunk >> 18 - 6 * symbol & 63];
	}
	return text;
}
//#endregion
//#region src/browser-store.ts
/** Private origin-local opener. Public registry APIs never expose the device record. */
function request(open) {
	return new Promise((resolve, reject) => {
		const pending = open();
		pending.onsuccess = () => resolve(pending.result);
		pending.onerror = () => reject(pending.error ?? /* @__PURE__ */ new Error("Device storage failed."));
	});
}
async function openDevice() {
	const opening = indexedDB.open("tmt-remote", 1);
	opening.onupgradeneeded = () => opening.result.createObjectStore("device");
	return request(() => opening);
}
async function deviceObjects(mode) {
	return (await openDevice()).transaction("device", mode).objectStore("device");
}
var REGISTRY = "remotes-v1";
async function readRegistry() {
	const objects = await deviceObjects("readonly");
	try {
		return await request(() => objects.get(REGISTRY));
	} finally {
		objects.transaction.db.close();
	}
}
/** Compare and replace one public key atomically; no retry, clear or device access. */
async function writeRegistry(expected, text) {
	const objects = await deviceObjects("readwrite");
	const transaction = objects.transaction;
	await new Promise((resolve, reject) => {
		let conflict = false;
		transaction.oncomplete = () => resolve();
		transaction.onabort = transaction.onerror = () => reject(/* @__PURE__ */ new Error(conflict ? "Registry changed" : "Registry unavailable"));
		const read = objects.get(REGISTRY);
		read.onsuccess = () => {
			if (read.result !== expected) {
				conflict = true;
				transaction.abort();
			} else objects.put(text, REGISTRY);
		};
	}).finally(() => transaction.db.close());
}
//#endregion
//#region src/remote-registry.ts
/** Public references only; keys, pairings, credentials, drafts and intents never enter a catalog. */
/** One projection feeds the list and rail; this machine is first even without a saved alias. */
function registryView(catalog, observed) {
	const selected = catalog.entries.find((entry) => currentRemote(entry, observed.address, observed.pageUrl));
	const row = (entry, thisMachine) => ({
		id: entry?.name ?? "@this-machine",
		name: entry?.name ?? "This machine",
		url: entry?.url ?? currentDoor(observed.pageUrl),
		reference: entry,
		thisMachine,
		role: thisMachine ? observed.role : void 0,
		roleLabel: remoteRole(thisMachine ? observed.role : void 0),
		connection: remoteState(observed.state, thisMachine)
	});
	const current = row(selected ?? null, true);
	return {
		rows: [current, ...catalog.entries.filter((entry) => entry !== selected).map((entry) => row(entry, false))],
		current,
		address: observed.address
	};
}
var encoder = new TextEncoder();
var decoder = new TextDecoder("utf-8", { fatal: true });
function decode(value) {
	valid(/^[A-Za-z0-9_-]+$/.test(value));
	try {
		const bytes = Uint8Array.from(atob(value.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
		valid(base64url(bytes) === value);
		return JSON.parse(decoder.decode(bytes));
	} catch {
		valid(false);
	}
}
function hint(value) {
	const r = fields(value, ["spaceId", "pageId"]);
	valid(typeof r.spaceId === "string" && /^[a-z2-7]{32}$/.test(r.spaceId));
	valid(typeof r.pageId === "string" && /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(r.pageId));
	return {
		spaceId: r.spaceId,
		pageId: r.pageId
	};
}
async function parseHandoff(fragment) {
	valid(fragment.startsWith("#") && encoder.encode(fragment).length <= 8192);
	const params = new URLSearchParams(fragment.slice(1));
	const keys = [...params.keys()];
	valid(keys.length === new Set(keys).size && keys.every((key) => ["tmt-remotes", "tmt-page"].includes(key)));
	const raw = params.get("tmt-remotes");
	valid(raw !== null);
	const catalog = await parseCatalog(decode(raw));
	valid(base64url(encoder.encode(json(catalog))) === raw);
	const page = params.get("tmt-page");
	const checkedHint = page === null ? void 0 : hint(decode(page));
	if (checkedHint) valid(base64url(encoder.encode(JSON.stringify(checkedHint))) === page);
	return {
		catalog,
		...checkedHint ? { hint: checkedHint } : {}
	};
}
async function buildHandoff(destination, value, page) {
	const checked = await reference(destination.name, destination.url);
	valid(checked.kind === destination.kind && checked.project === destination.project);
	const catalog = await parseCatalog(value);
	const params = new URLSearchParams({ "tmt-remotes": base64url(encoder.encode(json(catalog))) });
	if (page !== void 0) params.set("tmt-page", base64url(encoder.encode(JSON.stringify(hint(page)))));
	valid(encoder.encode(`#${params}`).length <= LIMIT, "The remote list is too large to send along when opening this remote. Remove an entry, then try again.");
	return `${new URL("/remote/overview", checked.url).href}#${params}`;
}
async function planImport(incoming, current) {
	const next = await parseCatalog(incoming), before = await parseCatalog(current);
	const used = new Set([...before.entries, ...next.entries].map((entry) => entry.name));
	return {
		incoming: next,
		current: before,
		rows: next.entries.map((entry) => {
			const same = before.entries.find((old) => target(old) === target(entry));
			if (same) return {
				entry,
				status: "duplicate",
				suggestedName: entry.name,
				existingName: same.name
			};
			if (!before.entries.some((old) => old.name === entry.name)) return {
				entry,
				status: "add",
				suggestedName: entry.name
			};
			let n = 2;
			let proposed;
			do {
				const suffix = `-${n++}`;
				proposed = entry.name.slice(0, 63 - suffix.length) + suffix;
			} while (used.has(proposed));
			used.add(proposed);
			return {
				entry,
				status: "collision",
				suggestedName: proposed
			};
		})
	};
}
async function mergeImport(plan, choices) {
	const checked = await planImport(plan.incoming, plan.current);
	valid(choices.length === checked.rows.length);
	const entries = [...checked.current.entries];
	for (const [index, row] of checked.rows.entries()) {
		const alias = choices[index];
		if (alias === null || row.status === "duplicate") continue;
		name(alias);
		if (entries.some((old) => old.name === alias)) throw new RemoteRegistryError("REMOTE_SELECTOR_CONFLICT", `You already have a remote named ${alias}`);
		entries.push({
			...row.entry,
			name: alias
		});
	}
	return parseCatalog({
		version: 1,
		entries
	});
}
async function snapshot() {
	try {
		const raw = await readRegistry();
		return {
			raw,
			catalog: await storedCatalog(raw)
		};
	} catch {
		throw new RemoteRegistryError("REMOTE_SELECTOR_UNAVAILABLE", "The remotes could not be read");
	}
}
async function commit(raw, catalog) {
	try {
		await writeRegistry(raw, json(catalog));
	} catch (error) {
		throw new RemoteRegistryError(error instanceof Error && error.message === "Registry changed" ? "REMOTE_SELECTOR_CONFLICT" : "REMOTE_SELECTOR_UNAVAILABLE", "The remotes could not be saved. Check the list again.");
	}
}
var remoteRegistry = {
	parseHandoff,
	async list() {
		return (await snapshot()).catalog;
	},
	async planImport(incoming) {
		return planImport(incoming, (await snapshot()).catalog);
	},
	async confirmImport(plan, choices) {
		const next = await mergeImport(plan, choices), latest = await snapshot();
		if (json(latest.catalog) !== json(plan.current)) throw new RemoteRegistryError("REMOTE_SELECTOR_CONFLICT", "The remotes changed. Check the list again.");
		await commit(latest.raw, next);
	},
	async add(alias, url) {
		const entry = await reference(alias, url), latest = await snapshot();
		const plan = await planImport({
			version: 1,
			entries: [entry]
		}, latest.catalog);
		valid(plan.rows[0].status !== "duplicate", `Already added as ${plan.rows[0].existingName}`);
		await remoteRegistry.confirmImport(plan, [alias]);
	},
	async rename(previous, alias) {
		name(alias);
		const latest = await snapshot();
		valid(latest.catalog.entries.some((entry) => entry.name === previous));
		valid(!latest.catalog.entries.some((entry) => entry.name === alias && entry.name !== previous), `You already have a remote named ${alias}`);
		const next = await parseCatalog({
			version: 1,
			entries: latest.catalog.entries.map((entry) => entry.name === previous ? {
				...entry,
				name: alias
			} : entry)
		});
		await commit(latest.raw, next);
	},
	async remove(alias) {
		const latest = await snapshot();
		valid(latest.catalog.entries.some((entry) => entry.name === alias));
		await commit(latest.raw, {
			version: 1,
			entries: latest.catalog.entries.filter((entry) => entry.name !== alias)
		});
	},
	async navigation(entry, page) {
		return buildHandoff(entry, await remoteRegistry.list(), page);
	}
};
//#endregion
//#region src/remote-registry-page.ts
/** Remote pages' public-reference consumer. It never probes a foreign origin or shares a key. */
function node(tag, text = "") {
	const result = document.createElement(tag);
	result.textContent = text;
	return result;
}
function paintConnection(state, connection) {
	state.dataset.tone = connection.text === "Connected" ? "working" : connection.text === "Offline" ? "blocked" : "neutral";
	const mark = node("span");
	mark.className = browserUiClasses.stateMark;
	mark.dataset.shape = "dot";
	mark.setAttribute("aria-hidden", "true");
	const label = node("span", connection.text);
	label.className = browserUiClasses.chipLabel;
	state.replaceChildren(mark, label);
}
function action(text, run, variant) {
	const button = node("button");
	const label = node("span", text);
	label.className = browserUiClasses.actionLabel;
	button.append(label);
	if (variant) button.dataset.variant = variant;
	button.type = "button";
	button.className = "tmt-ui-action";
	button.addEventListener("click", run);
	return button;
}
var fieldCount = 0;
function field(label, value) {
	const wrapper = node("div");
	wrapper.className = browserUiClasses.field;
	const input = node("input");
	input.id = `remote-field-${++fieldCount}`;
	input.className = browserUiClasses.fieldControl;
	input.value = value;
	const text = node("label", label);
	text.className = browserUiClasses.fieldLabel;
	text.htmlFor = input.id;
	wrapper.append(text, input);
	return {
		label: wrapper,
		input
	};
}
function remoteRegistryPage(initialBlocked = () => "", shell) {
	let heldBy = initialBlocked;
	const blocked = () => heldBy();
	const root = document.getElementById("remotes");
	if (!root) return Object.assign(() => {}, {
		blockedBy: () => {},
		setSummary: () => {},
		watchSummary: () => () => {},
		renameCurrent: () => {},
		watch: () => () => {}
	});
	const listeners = /* @__PURE__ */ new Set();
	const summaryListeners = /* @__PURE__ */ new Set();
	const fragment = location.hash;
	if (fragment) history.replaceState(null, "", location.pathname + location.search);
	const oldList = document.getElementById("remote-list");
	const table = createListTable([
		{
			id: "icon",
			label: "",
			hideBelow: "phone"
		},
		{
			id: "name",
			label: "Name"
		},
		{
			id: "connection",
			label: "Connection"
		},
		{
			id: "role",
			label: "Your role"
		},
		{
			id: "members",
			label: "Members",
			hideBelow: "phone"
		},
		{
			id: "active",
			label: "Last active",
			hideBelow: "phone"
		},
		{
			id: "actions",
			label: ""
		}
	], "My Remotes", "remote-registry-table remote-phone-rows");
	const list = table.body;
	list.id = "remote-list";
	oldList.replaceWith(table.root);
	const footer = node("p");
	footer.className = "remote-list-footer";
	table.root.after(footer);
	const head = document.getElementById("remote-head");
	const actions = head.querySelector(".remote-head-actions");
	const subheader = createPageSubheader({
		title: "My Remotes",
		subtitle: "Names and addresses stay in this browser.",
		actions
	});
	head.replaceChildren(...subheader.childNodes);
	head.className = subheader.className;
	head.setAttribute("data-shell-head-row", "");
	const subtitle = head.querySelector(".tmt-ui-subheader-text p");
	const status = document.getElementById("remote-status");
	const join = action("Remember a Remote", () => openAdd());
	join.dataset.variant = "primary";
	join.prepend(createIcon("plus"));
	actions.append(join);
	let rowMenus = [];
	(shell ?? void 0)?.signal.addEventListener("abort", () => {
		rowMenus.forEach((item) => item.dispose());
	}, { once: true });
	let observed = "Checking";
	let observedRole;
	let summary;
	let address = document.documentElement.dataset.tmtPage === "settings" ? new URL("./", location.href).href : void 0;
	let currentDialog;
	(shell ?? void 0)?.signal.addEventListener("abort", () => {
		const leaving = currentDialog;
		currentDialog = void 0;
		leaving?.close();
		leaving?.remove();
	}, { once: true });
	let catalog = {
		version: 1,
		entries: []
	};
	const menu = remoteMenu({
		refresh: () => render(),
		recover: (action) => {
			const home = new URL(remotePath("overview"), location.href).href;
			if (action === "Retry") {
				const retry = ["check", "refresh"].map((id) => document.getElementById(id)).find((button) => button && button.getClientRects().length > 0);
				if (retry && !retry.disabled) retry.click();
				else (shell ?? void 0)?.navigate(home);
			} else {
				if (location.pathname !== remotePath("overview")) (shell ?? void 0)?.navigate(home);
				if (location.pathname !== remotePath("overview")) return;
				const pair = document.getElementById("copy-guide-pair");
				pair?.scrollIntoView();
				pair?.focus();
			}
		}
	}, shell);
	const showError = (error, slot) => {
		slot.textContent = error instanceof RemoteRegistryError ? error.message : "The remotes could not be read";
	};
	const dialog = (title, opener) => {
		currentDialog?.close();
		const box = node("dialog");
		box.className = browserUiClasses.dialog;
		const header = node("header");
		header.className = browserUiClasses.dialogHeader;
		const heading = node("h2", title);
		heading.id = "remote-dialog-heading";
		header.append(heading);
		box.setAttribute("aria-labelledby", heading.id);
		const content = node("div");
		content.className = browserUiClasses.dialogBody;
		const body = node("div");
		const message = node("p");
		message.setAttribute("role", "status");
		content.append(body, message);
		const buttons = node("footer");
		buttons.className = browserUiClasses.dialogActions;
		box.append(header, content, buttons);
		document.body.append(box);
		const end = () => box.close();
		box.addEventListener("close", () => {
			box.remove();
			if (currentDialog === box) {
				currentDialog = void 0;
				(opener.isConnected ? opener : join).focus();
			}
		}, { once: true });
		currentDialog = box;
		return {
			box,
			body,
			buttons,
			message,
			end
		};
	};
	const save = async (run, view) => {
		const buttons = [...view.box.querySelectorAll("button")];
		buttons.forEach((b) => {
			b.disabled = true;
		});
		try {
			await run();
			await render();
			view.end();
			return true;
		} catch (error) {
			showError(error, view.message);
			return false;
		} finally {
			buttons.forEach((b) => {
				b.disabled = false;
			});
		}
	};
	const importView = (plan) => {
		const view = dialog("Add these remotes to this browser?", join);
		view.body.append(node("p", "Only names and addresses are copied. No keys, pairings or drafts."));
		const choices = [];
		for (const row of plan.rows) {
			const item = node("section");
			item.className = browserUiClasses.section;
			const name = node("h3", row.entry.name);
			name.className = browserUiClasses.sectionHeading;
			name.dataset.variant = "title";
			item.append(name, node("p", row.entry.url));
			if (row.status === "duplicate") {
				item.append(node("p", `Already added as ${row.existingName}`));
				choices.push(() => null);
			} else if (row.status === "collision") {
				item.append(node("p", `You already have a remote named ${row.entry.name}`));
				const alias = field("Remote name", row.suggestedName);
				const skip = node("input");
				skip.type = "checkbox";
				skip.className = browserUiClasses.checkbox;
				const skipLabel = node("label", "Skip");
				skipLabel.className = browserUiClasses.checkboxLabel;
				skipLabel.prepend(skip);
				item.append(alias.label, skipLabel);
				choices.push(() => skip.checked ? null : alias.input.value);
			} else choices.push(() => row.entry.name);
			view.body.append(item);
		}
		const submit = action("Add", () => {
			save(() => remoteRegistry.confirmImport(plan, choices.map((choice) => choice())), view);
		});
		const update = () => {
			submit.disabled = choices.every((choice) => choice() === null);
			view.message.textContent = submit.disabled ? "Nothing new to add." : "";
		};
		view.body.addEventListener("change", update);
		update();
		view.buttons.append(submit, action("Cancel", view.end));
		view.box.showModal();
	};
	const confirmAdd = (entry, opener) => {
		const view = dialog(`Add remote ${entry.name}?`, opener);
		view.body.append(node("p", entry.url));
		view.buttons.append(action("Add", () => {
			save(() => remoteRegistry.add(entry.name, entry.url), view);
		}), action("Cancel", view.end));
		view.box.showModal();
	};
	const rename = (entry, opener) => {
		const view = dialog(`Rename ${entry.name}`, opener);
		const alias = field("Remote name", entry.name);
		view.body.append(alias.label);
		const submit = action("Save", () => {
			save(() => remoteRegistry.rename(entry.name, alias.input.value), view);
		});
		submit.disabled = true;
		alias.input.addEventListener("input", () => {
			submit.disabled = alias.input.value === entry.name;
		});
		view.buttons.append(submit, action("Cancel", view.end));
		view.box.showModal();
	};
	const remove = (entry, opener) => {
		const view = dialog(`Forget ${entry.name} in this browser?`, opener);
		view.body.append(node("p", "This only removes the entry here. It does not sign out or revoke access."));
		view.buttons.append(action("Forget", () => {
			save(() => remoteRegistry.remove(entry.name), view).then((saved) => {
				if (!saved) return;
				status.replaceChildren(node("span", `Forgot ${entry.name} in this browser. Access is unchanged. `), action("Undo", () => {
					remoteRegistry.add(entry.name, entry.url).then(async () => {
						await render();
						status.textContent = `Restored ${entry.name}.`;
					}).catch((error) => showError(error, status));
				}));
			});
		}, "destructive"), action("Cancel", view.end));
		view.box.showModal();
	};
	const paint = () => {
		const projection = registryView(catalog, {
			pageUrl: location.href,
			state: observed,
			address,
			role: observedRole
		});
		const visibleSummary = observed === "Connected" && observedRole === "owner" ? summary : void 0;
		summaryListeners.forEach((listener) => listener(visibleSummary));
		if (subtitle) subtitle.textContent = `${projection.rows.length} ${projection.rows.length === 1 ? "remote" : "remotes"} · Names and addresses stay in this browser.`;
		footer.replaceChildren(node("span", `${projection.rows.length} ${projection.rows.length === 1 ? "remote" : "remotes"} in this view`), node("span", "Saved in this browser · Forget leaves access unchanged"));
		listeners.forEach((listener) => listener(projection));
		const existing = [...list.children];
		if (existing.length === projection.rows.length && existing.every((row, index) => {
			const entry = projection.rows[index];
			return row.dataset.remote === entry.id && row.dataset.url === entry.url && row.dataset.thisMachine === String(entry.thisMachine);
		})) {
			for (const [index, row] of existing.entries()) {
				const entry = projection.rows[index];
				const role = row.querySelector("[data-role]");
				role.querySelector(".tmt-ui-chip-label").textContent = entry.roleLabel;
				role.dataset.roleTone = entry.role === "owner" ? "selected" : entry.role === void 0 ? "muted" : "neutral";
				paintConnection(row.querySelector(".tmt-ui-list-state"), entry.connection);
				const countCell = row.querySelector("[data-summary=members]");
				const activeCell = row.querySelector("[data-summary=active]");
				countCell.textContent = entry.thisMachine && observedRole === "owner" && summary?.memberCount != null ? String(summary.memberCount) : "";
				activeCell.textContent = entry.thisMachine && observedRole === "owner" && summary?.lastActiveAtMs != null ? new Date(summary.lastActiveAtMs).toLocaleString() : "";
				const open = row.querySelector("[data-action=\"open\"]");
				open.setAttribute("aria-disabled", String(!entry.thisMachine && !!blocked()));
				if (!entry.thisMachine && blocked()) open.removeAttribute("href");
				else open.href = entry.thisMachine ? new URL(remotePath("overview"), location.href).href : entry.url;
				open.title = !entry.thisMachine ? blocked() : "";
			}
			menu(projection, visibleSummary?.memberCount ?? void 0);
			return;
		}
		rowMenus.forEach((item) => item.dispose());
		rowMenus = [];
		list.replaceChildren(...projection.rows.map((entry) => {
			const leading = node("div");
			leading.className = browserUiClasses.listLeading;
			leading.append(createIcon("terminal"));
			const title = node("div");
			title.className = browserUiClasses.listTitle;
			title.dataset.phone = "name";
			const label = node("span");
			label.className = `${browserUiClasses.listLabel} remote-label`;
			const open = node("a", entry.name);
			open.href = entry.thisMachine ? new URL(remotePath("overview"), location.href).href : entry.url;
			open.dataset.action = "open";
			open.setAttribute("role", "link");
			open.setAttribute("aria-label", `Open ${entry.name}`);
			open.setAttribute("aria-disabled", String(!entry.thisMachine && !!blocked()));
			if (!entry.thisMachine && blocked()) open.removeAttribute("href");
			open.title = !entry.thisMachine ? blocked() : "";
			open.addEventListener("click", (event) => {
				event.preventDefault();
				if (entry.thisMachine) {
					(shell ?? void 0)?.navigate(new URL(remotePath("overview"), location.href).href);
					return;
				}
				(async () => {
					try {
						if (!blocked() && entry.reference) location.assign(await remoteRegistry.navigation(entry.reference));
					} catch (error) {
						showError(error, status);
					}
				})();
			});
			label.append(open);
			const chip = (text) => {
				const box = node("span");
				box.className = browserUiClasses.chip;
				const value = node("span", text);
				value.className = browserUiClasses.chipLabel;
				box.append(value);
				return box;
			};
			if (entry.thisMachine && entry.name !== "This machine") {
				const current = chip("This machine");
				current.className += " remote-role";
				label.append(current);
			}
			const role = chip(entry.roleLabel);
			role.className += " remote-role";
			role.dataset.role = "";
			role.dataset.roleTone = entry.role === "owner" ? "selected" : entry.role === void 0 ? "muted" : "neutral";
			const description = node("span", entry.url);
			description.className = browserUiClasses.listDescription;
			title.append(label, description);
			const state = node("div");
			state.className = `${browserUiClasses.listState} ${browserUiClasses.chip} remote-stage`;
			paintConnection(state, entry.connection);
			const actions = node("div");
			actions.className = browserUiClasses.listActions;
			actions.dataset.phone = "menu";
			if (entry.reference) {
				const reference = entry.reference;
				const destructive = node("span", "Forget");
				destructive.className = "remote-forget";
				const rowMenu = mountBrowserMenu(actions, {
					label: `Actions for ${entry.name}`,
					items: [{
						key: "rename",
						label: "Rename"
					}, {
						key: "forget",
						label: "Forget",
						content: destructive,
						separated: true
					}],
					onSelect: (key) => {
						const opener = actions.querySelector("button");
						if (key === "rename") rename(reference, opener);
						else remove(reference, opener);
					}
				});
				rowMenus.push(rowMenu);
			}
			const memberCount = node("span", entry.thisMachine && observedRole === "owner" && summary?.memberCount != null ? String(summary.memberCount) : "");
			memberCount.dataset.summary = "members";
			const lastActive = node("span", entry.thisMachine && observedRole === "owner" && summary?.lastActiveAtMs != null ? new Date(summary.lastActiveAtMs).toLocaleString() : "");
			lastActive.dataset.summary = "active";
			const row = table.row([
				leading,
				title,
				state,
				role,
				memberCount,
				lastActive,
				actions
			]);
			row.dataset.remote = entry.id;
			row.dataset.thisMachine = String(entry.thisMachine);
			row.dataset.url = entry.url;
			row.dataset.kind = entry.reference?.kind ?? "local";
			return row;
		}));
		menu(projection, visibleSummary?.memberCount ?? void 0);
	};
	const render = async () => {
		try {
			catalog = await remoteRegistry.list();
			paint();
		} catch (error) {
			showError(error, status);
		}
	};
	function openAdd(address = "", opener = join) {
		const view = dialog("Add remote", opener);
		const alias = field("Remote name", "");
		const url = field("Remote address or link", address);
		view.body.append(alias.label, url.label);
		view.buttons.append(action("Continue", () => {
			reference(alias.input.value, url.input.value).then((entry) => {
				if (currentDialog !== view.box || !view.box.open || !view.box.isConnected) return;
				view.end();
				confirmAdd(entry, opener);
			}).catch((error) => showError(error, view.message));
		}), action("Cancel", view.end));
		view.box.showModal();
	}
	render().then(() => {
		if (fragment === "#add-remote") openAdd();
		else if (fragment === "#remotes") {
			root.scrollIntoView();
			join.focus({ preventScroll: true });
		}
	});
	const receive = (value) => {
		remoteRegistry.parseHandoff(value).then(async (packet) => {
			const plan = await remoteRegistry.planImport(packet.catalog);
			importView(plan);
		}).catch((error) => showError(error, status));
	};
	if (fragment && !["#remotes", "#add-remote"].includes(fragment)) receive(fragment);
	window.addEventListener("hashchange", () => {
		const value = location.hash;
		if (!value || ["#remotes", "#add-remote"].includes(value)) return;
		history.replaceState(null, "", location.pathname + location.search);
		receive(value);
	}, { signal: (shell ?? void 0)?.signal });
	const observe = (state, checkedAddress, role) => {
		observed = state;
		if (state !== "Connected" || role === null) {
			observedRole = void 0;
			summary = void 0;
		} else if (role !== void 0) observedRole = role;
		if (checkedAddress) address = checkedAddress;
		paint();
	};
	return Object.assign(observe, {
		setSummary: (value) => {
			summary = observed === "Connected" ? value : void 0;
			paint();
		},
		watchSummary: (listener) => {
			summaryListeners.add(listener);
			listener(observed === "Connected" && observedRole === "owner" ? summary : void 0);
			return () => summaryListeners.delete(listener);
		},
		renameCurrent: (opener) => {
			const current = registryView(catalog, {
				pageUrl: location.href,
				state: observed,
				address,
				role: observedRole
			}).current;
			if (current.reference) rename(current.reference, opener);
			else openAdd(current.url, opener);
		},
		watch: (listener) => {
			listeners.add(listener);
			listener(registryView(catalog, {
				pageUrl: location.href,
				state: observed,
				address,
				role: observedRole
			}));
			return () => listeners.delete(listener);
		},
		blockedBy: (reason) => {
			(shell ?? void 0)?.holdNavigation?.(reason);
			heldBy = reason;
		}
	});
}
//#endregion
//#region src/management-page.ts
var ManagementPage = class {
	client;
	reopen;
	settings;
	devices;
	intent;
	outcome;
	access = "checking";
	accessRefusal;
	busy = false;
	removalPreview;
	get clientId() {
		return this.client.clientId;
	}
	notice = "";
	freshAttempted = false;
	cursor = null;
	get onFirstPage() {
		return this.cursor === null;
	}
	constructor(client, reopen) {
		this.client = client;
		this.reopen = reopen;
	}
	/** An original receipt can differ from both the latest read and a newer draft. */
	get committedSetting() {
		const { intent, outcome } = this;
		if (intent?.kind !== "setting" || outcome?.state !== "committed" || !("settings" in outcome.result)) return void 0;
		return {
			field: intent.input.setting,
			value: outcome.result.settings
		};
	}
	get writable() {
		return this.writableWhenIdle && !this.busy;
	}
	/** Whether controls are available at all; a busy window only fences them, it never mutes them. */
	get writableWhenIdle() {
		return this.access === "live" && this.settings?.capabilities.settingsWrite === true && this.outcome?.state !== "unknown" && !(this.outcome?.state === "refused" && this.outcome.reason === "REMOTE_MANAGEMENT_CAPACITY");
	}
	async refresh(cursor = this.cursor) {
		if (this.busy || this.access === "lost") return;
		this.busy = true;
		this.removalPreview = void 0;
		this.accessRefusal = void 0;
		const read = async () => {
			const settings = await this.client.settings();
			const devices = await this.client.devices({
				cursor,
				limit: 25
			});
			this.settings = settings;
			this.devices = devices;
			this.cursor = cursor;
			this.access = "live";
			if (this.outcome) this.describeOutcome();
			else this.notice = settings.settings.warning ?? "";
		};
		try {
			try {
				await read();
			} catch (error) {
				if (!(error instanceof RefusalError) || ![
					"REMOTE_GRANT_CHANGED",
					"REMOTE_SESSION_ENDED",
					"REMOTE_SESSION_EVICTED"
				].includes(error.code)) throw error;
				this.client = await this.reopen();
				await read();
			}
		} catch (error) {
			this.failedAccess(error);
			if (this.outcome) this.describeOutcome();
			else this.notice = "Current access could not be confirmed. Use the local CLI.";
		} finally {
			this.busy = false;
		}
	}
	async previewRemoval() {
		if (!this.writable) return;
		this.busy = true;
		this.removalPreview = void 0;
		try {
			this.removalPreview = Object.freeze(await this.client.previewRemoveOthers());
		} catch {
			this.notice = "Change refused. Check the current values or use the local CLI.";
		} finally {
			this.busy = false;
		}
	}
	async submit(intent) {
		if (!this.writable) throw new Error("Management controls are read-only.");
		this.removalPreview = void 0;
		this.intent = Object.freeze({
			...intent,
			input: Object.freeze({ ...intent.input })
		});
		this.outcome = void 0;
		this.freshAttempted = false;
		this.busy = true;
		this.notice = "";
		try {
			const frozen = this.intent;
			this.outcome = frozen.kind === "setting" ? await this.client.set(frozen.input) : frozen.kind === "rename" ? await this.client.rename(frozen.input) : frozen.kind === "talk" ? await this.client.talk(frozen.input) : frozen.kind === "remove-others" ? await this.client.removeOthers(frozen.input) : await this.client.revoke(frozen.input);
			if (this.outcome.state === "committed" && this.outcome.sessionEnded) this.access = "unconfirmed";
			if (this.outcome.state === "refused" && this.outcome.reason === "REMOTE_MANAGEMENT_READ_ONLY") this.access = "unconfirmed";
			this.describeOutcome();
		} catch (error) {
			if (!(error instanceof ClientError)) throw error;
			this.outcome = {
				operationId: this.intent.input.operationId,
				state: "unknown",
				reason: "effect_outcome_unconfirmed"
			};
			this.describeOutcome();
		} finally {
			this.busy = false;
		}
	}
	/** One explicit bounded live-grant re-admission series, then only the original read.
	* Access refusal never establishes the prior mutation's outcome.
	*/
	async recover() {
		if (!this.intent || this.busy || this.freshAttempted) return;
		this.freshAttempted = true;
		this.accessRefusal = void 0;
		this.busy = true;
		try {
			this.client = await this.reopen();
			this.access = "live";
			try {
				this.outcome = await this.client.operation(this.intent.input.operationId);
				this.describeOutcome();
			} catch {
				this.describeOutcome();
			}
		} catch (error) {
			this.failedAccess(error);
			this.describeOutcome();
		} finally {
			this.busy = false;
		}
	}
	failedAccess(error) {
		this.accessRefusal = error instanceof ReopenSessionError && error.cause instanceof RefusalError ? error.cause : error instanceof RefusalError ? error : void 0;
		this.access = accessRefused(error) ? "lost" : "unconfirmed";
	}
	get canRecover() {
		return !!this.intent && !this.busy && !this.freshAttempted && (this.outcome?.state === "unknown" || this.access !== "live");
	}
	settingConfirmation() {
		const saved = this.committedSetting;
		if (!saved) return "Setting saved.";
		if (saved.field === "open") return `Saved browser opening as ${saved.value.open ? "On" : "Off"}.`;
		const limit = saved.value.sessionsPerDevice;
		return limit === null ? "Removed the limit for new sessions." : `Saved a limit of ${limit} per device for new sessions.`;
	}
	describeOutcome() {
		if (this.outcome?.state === "committed") {
			const intent = this.intent;
			this.notice = intent?.kind === "setting" ? this.settingConfirmation() : intent?.kind === "rename" ? "Device renamed." : intent?.kind === "talk" ? intent.input.enabled ? "Sending enabled for this device." : "Sending disabled for this device." : intent?.kind === "remove-others" ? "The other devices were removed. This browser stays connected." : "Device removed.";
			if (this.outcome.sessionEnded) this.notice += " This session ended. Use the local CLI to continue.";
		} else if (this.outcome?.state === "unknown") this.notice = this.intent?.kind === "revoke" || this.intent?.kind === "remove-others" ? "Could not confirm the removal. Check its result before trying again." : this.freshAttempted ? "The saved value is still unconfirmed. Check with tmt remote settings or tmt remote members." : "This change could not be confirmed. Check the saved value before making another change.";
		else if (this.outcome?.state === "refused") this.notice = this.outcome.reason === "REMOTE_DEVICE_LIST_CHANGED" ? "The device list changed. Review it, then confirm again." : this.outcome.reason === "REMOTE_MANAGEMENT_CAPACITY" ? "Browser change limit reached. Use the local CLI; do not retry or reset storage." : this.outcome.reason === "REMOTE_MANAGEMENT_READ_ONLY" ? "This browser is read-only. Use the local CLI to make changes." : "Change refused. Check the current values or use the local CLI.";
	}
};
function accessRefused(error) {
	if (error instanceof ReopenSessionError) return error.reason === "revoked" || error.reason === "expired";
	return error instanceof RefusalError && ["REMOTE_DEVICE_REVOKED", "REMOTE_GRANT_EXPIRED"].includes(error.code);
}
//#endregion
//#region src/management-codec.ts
/** The signed member service accepts nonblank names of at most 64 UTF-8 bytes. */
function memberName(value) {
	return typeof value === "string" && value.trim().length > 0 && new TextEncoder().encode(value).length <= 64 && ![...value].some((character) => character.charCodeAt(0) < 32 || character.charCodeAt(0) === 127);
}
//#endregion
//#region src/person-drafts.ts
var key = (remote) => `tmt-remote-person-drafts-v1:${remote}`;
function readPersonDrafts(storage, remote) {
	const raw = storage.getItem(key(remote));
	if (!raw) return /* @__PURE__ */ new Map();
	try {
		const data = JSON.parse(raw);
		if (!Array.isArray(data)) return /* @__PURE__ */ new Map();
		return new Map(data.filter((item) => Array.isArray(item) && item.length === 2 && typeof item[0] === "string" && item[1] !== null && typeof item[1] === "object" && typeof item[1].baseline === "string" && typeof item[1].value === "string"));
	} catch {
		return /* @__PURE__ */ new Map();
	}
}
function writePersonDraft(storage, remote, member, draft) {
	const drafts = readPersonDrafts(storage, remote);
	if (draft) drafts.set(member, draft);
	else drafts.delete(member);
	if (drafts.size) storage.setItem(key(remote), JSON.stringify([...drafts]));
	else storage.removeItem(key(remote));
}
//#endregion
//#region src/members-page.ts
/** Keeps one roster page and one explicitly opened machine page, never a second authority. */
var MembersPage = class {
	client;
	reopen;
	shouldReopen;
	endedAccess;
	roster;
	machines;
	intent;
	outcome;
	access = "checking";
	machineAccess = "idle";
	busy = false;
	cursor = null;
	generation = 0;
	disposed = false;
	constructor(client, reopen, shouldReopen = () => false, endedAccess = () => false) {
		this.client = client;
		this.reopen = reopen;
		this.shouldReopen = shouldReopen;
		this.endedAccess = endedAccess;
	}
	get onFirstPage() {
		return this.cursor === null;
	}
	get canRecover() {
		return !!this.intent && this.outcome?.state === "unknown" && !this.busy;
	}
	/** Refresh the one visible roster; an access failure must not leave old facts on screen. */
	async refresh(cursor = this.cursor) {
		if (this.busy || this.disposed) return;
		this.busy = true;
		const turn = ++this.generation;
		try {
			let roster;
			try {
				roster = await this.client.list({
					cursor,
					limit: 25
				});
			} catch (error) {
				if (!this.shouldReopen(error)) throw error;
				const client = await this.reopen();
				if (!this.current(turn)) return;
				this.client = client;
				roster = await client.list({
					cursor,
					limit: 25
				});
			}
			if (!this.current(turn)) return;
			this.roster = roster;
			this.cursor = cursor;
			this.machines = void 0;
			this.machineAccess = "idle";
			this.access = "live";
		} catch (error) {
			if (!this.current(turn)) return;
			this.clearAccess(this.endedAccess(error) ? "lost" : "unconfirmed");
		} finally {
			if (this.current(turn)) this.busy = false;
		}
	}
	/** Machine reads happen only on explicit expansion or paging for an admitted member. */
	async openMachines(memberId, cursor = null) {
		if (this.busy || this.disposed || this.access !== "live" || !this.roster?.members.some((member) => member.memberId === memberId)) return;
		this.busy = true;
		this.machines = void 0;
		this.machineAccess = "checking";
		const turn = ++this.generation;
		try {
			const machines = await this.client.machines({
				memberId,
				cursor,
				limit: 25
			});
			if (this.current(turn)) {
				this.machines = machines;
				this.machineAccess = "confirmed";
			}
		} catch (error) {
			if (this.current(turn)) {
				this.machines = void 0;
				this.machineAccess = "unconfirmed";
				if (this.endedAccess(error)) this.clearAccess("lost");
			}
		} finally {
			if (this.current(turn)) this.busy = false;
		}
	}
	/** Freeze the original before one effect; uncertain effects are never resubmitted. */
	async submit(intent) {
		if (this.busy || this.disposed || this.access !== "live" || this.outcome?.state === "unknown") throw new Error("People controls are unavailable.");
		const target = this.roster?.members.find((member) => member.memberId === intent.input.memberId);
		if (!target || target.remoteId !== intent.input.remoteId || target.revision !== intent.input.memberRevision || target.revokedAtMs !== null || intent.kind !== "rename" && !this.roster?.administrator) throw new Error("Review the current member before making this change.");
		this.intent = Object.freeze({
			...intent,
			input: Object.freeze({ ...intent.input })
		});
		this.outcome = void 0;
		this.busy = true;
		const turn = ++this.generation;
		try {
			const original = this.intent;
			const outcome = original.kind === "rename" ? await this.client.rename(original.input) : original.kind === "sending" ? await this.client.sending(original.input) : await this.client.revoke(original.input);
			if (!this.current(turn)) return;
			this.outcome = outcome;
			if (outcome.state === "committed" && outcome.sessionEnded) this.clearAccess("lost");
			if (outcome.state === "refused" && outcome.reason === "REMOTE_MANAGEMENT_READ_ONLY") this.clearAccess();
		} catch {
			if (this.current(turn)) this.outcome = this.unknown();
		} finally {
			if (this.current(turn)) this.busy = false;
		}
	}
	/** Each explicit check reopens and reads only the frozen original; never repeat its effect. */
	async recover() {
		if (!this.canRecover || this.disposed) return;
		this.busy = true;
		const turn = ++this.generation;
		try {
			const client = await this.reopen();
			if (!this.current(turn)) return;
			this.client = client;
			const outcome = await client.operation(this.intent.input.operationId);
			if (!this.current(turn)) return;
			this.outcome = this.matches(outcome) ? outcome : this.unknown();
			if (this.outcome.state === "committed" && this.outcome.sessionEnded) this.clearAccess("lost");
		} catch {
			if (this.current(turn)) this.clearAccess();
		} finally {
			if (this.current(turn)) this.busy = false;
		}
	}
	/** A lost shared Session invalidates facts without discarding an original effect. */
	invalidateAccess(ended = false) {
		if (this.disposed) return;
		if (this.busy && this.intent && !this.outcome) this.outcome = this.unknown();
		this.generation++;
		this.busy = false;
		this.clearAccess(ended ? "lost" : "unconfirmed");
	}
	dispose() {
		this.disposed = true;
		this.generation++;
		this.roster = void 0;
		this.machines = void 0;
	}
	clearAccess(access = "unconfirmed") {
		this.roster = void 0;
		this.machines = void 0;
		this.machineAccess = "idle";
		this.access = access;
	}
	current(turn) {
		return !this.disposed && this.generation === turn;
	}
	unknown() {
		return {
			operationId: this.intent.input.operationId,
			state: "unknown",
			reason: "effect_outcome_unconfirmed"
		};
	}
	matches(outcome) {
		const intent = this.intent;
		if (outcome.operationId !== intent.input.operationId) return false;
		if (outcome.state !== "committed") return true;
		if (!("member" in outcome.result)) return false;
		const member = outcome.result.member;
		if (member.remoteId !== intent.input.remoteId || member.memberId !== intent.input.memberId || member.revision < intent.input.memberRevision) return false;
		return intent.kind === "rename" ? member.displayName === intent.input.name : intent.kind === "sending" ? member.sendingEnabled === intent.input.enabled : member.revokedAtMs !== null && !member.sendingEnabled;
	}
};
/** Mount the People presentation around the retained member view and its original-outcome owner. */
function mountMembersPage(root, page, signal, otherBusy, changed = () => {}) {
	const node = (tag, text = "") => {
		const value = document.createElement(tag);
		value.textContent = text;
		return value;
	};
	const button = (text) => {
		const value = node("button", text);
		value.type = "button";
		value.className = "tmt-ui-action";
		return value;
	};
	const compact = window.matchMedia("(max-width: 760px)");
	compact.addEventListener("change", () => render(), { signal });
	const status = node("p", "Checking people…");
	status.setAttribute("role", "status");
	const facts = node("p");
	const table = createListTable([
		{
			id: "icon",
			label: "",
			hideBelow: "phone"
		},
		{
			id: "person",
			label: "Person"
		},
		{
			id: "role",
			label: "Role"
		},
		{
			id: "sending",
			label: "Sending"
		},
		{
			id: "machines",
			label: "Machines"
		},
		{
			id: "actions",
			label: ""
		}
	], "People", "remote-people-table remote-phone-rows");
	const list = table.body;
	const footer = node("p");
	footer.className = "people-list-footer";
	const refreshButton = button("Refresh people");
	const first = button("First people");
	const more = button("Next people");
	const original = node("p");
	const recover = button("Check original outcome");
	const rows = /* @__PURE__ */ new Map();
	let localNotice = "";
	let draftsLoaded = false;
	function persistDraft(memberId, baseline, value) {
		const remoteId = page.roster?.remoteId;
		if (!remoteId) return;
		try {
			writePersonDraft(sessionStorage, remoteId, memberId, value === baseline ? void 0 : {
				baseline,
				value
			});
		} catch {
			localNotice = "This browser could not retain the unsent name after reload.";
		}
	}
	let selected;
	let machineCursor = null;
	let confirmation;
	root.replaceChildren(status, facts, refreshButton, table.root, footer, first, more, original, recover);
	function draftReason() {
		for (const row of rows.values()) if (row.input.value !== row.baseline) return "Save or restore the unsent person name first.";
		return "";
	}
	function heldBy() {
		if (page.busy) return "A request is in progress. Wait for its outcome.";
		if (page.outcome?.state === "unknown") return "A change is unconfirmed. Check its original outcome first.";
		return draftReason();
	}
	function available() {
		return page.access === "live" && !page.busy && !otherBusy() && page.outcome?.state !== "unknown";
	}
	async function run(action) {
		localNotice = "";
		let started = true;
		const pending = action();
		render();
		changed();
		try {
			await pending;
		} catch {
			started = false;
			localNotice = "This action could not start. Review current access and try again.";
		}
		if (!signal.aborted) {
			render();
			changed();
		}
		return started;
	}
	async function refresh() {
		if (page.busy || otherBusy()) return;
		if (page.roster && [...rows].some(([id, row]) => !page.roster.members.some((member) => member.memberId === id) && row.input.value !== row.baseline)) {
			localNotice = "Restore the name for the person no longer shown before refreshing.";
			render();
			return;
		}
		confirmation = void 0;
		selected = void 0;
		machineCursor = null;
		await run(() => page.refresh());
	}
	async function change(intent) {
		confirmation = void 0;
		if (await run(() => page.submit(intent)) && page.outcome?.state === "committed" && !page.outcome.sessionEnded) await run(() => page.refresh());
	}
	function confirm(memberId, kind) {
		const member = page.roster?.members.find((item) => item.memberId === memberId);
		if (!member || member.role === "owner" || !page.roster?.administrator || !available() || member.revokedAtMs !== null) return;
		const enabled = kind === "sending" ? !member.sendingEnabled : void 0;
		if (confirmation?.memberId === memberId && confirmation.kind === kind && confirmation.revision === member.revision && confirmation.enabled === enabled) {
			const input = {
				operationId: crypto.randomUUID(),
				remoteId: member.remoteId,
				memberId,
				memberRevision: member.revision
			};
			change(kind === "sending" ? {
				kind,
				input: {
					...input,
					enabled
				}
			} : {
				kind,
				input
			});
			return;
		}
		confirmation = {
			memberId,
			kind,
			revision: member.revision,
			enabled
		};
		render();
	}
	function rowFor(memberId, name) {
		const item = node("article");
		item.className = "people-person";
		const summary = node("p");
		summary.className = "tmt-ui-visually-hidden";
		const nameText = node("span", name);
		nameText.dataset.phone = "name";
		const person = node("span");
		person.className = "tmt-ui-list-leading";
		person.append(createIcon("user"));
		const roleText = node("span");
		roleText.className = "tmt-ui-chip-label";
		const roleChip = node("span");
		roleChip.className = "tmt-ui-chip remote-role";
		roleChip.append(roleText);
		const sendingText = node("span");
		sendingText.className = "tmt-ui-chip-label";
		const sendingChip = node("span");
		sendingChip.className = "tmt-ui-chip remote-stage";
		const sendingMark = node("span");
		sendingMark.className = "tmt-ui-state-mark";
		sendingMark.dataset.shape = "dot";
		sendingMark.setAttribute("aria-hidden", "true");
		sendingChip.append(sendingMark, sendingText);
		const field = node("div");
		field.className = "tmt-ui-field";
		const label = node("label", "Person name");
		label.className = "tmt-ui-field-label";
		const input = node("input");
		input.id = `people-name-${memberId}`;
		label.htmlFor = input.id;
		input.className = "tmt-ui-field-control";
		input.value = name;
		input.required = true;
		input.maxLength = 64;
		field.append(label, input);
		const nameActions = node("div");
		nameActions.className = "people-name-actions";
		const memberActions = node("div");
		memberActions.className = "people-member-actions";
		nameActions.hidden = true;
		memberActions.hidden = true;
		const save = button("Save name");
		const restore = button("Restore name");
		const send = button("Enable sending");
		const revoke = button("Remove person");
		revoke.dataset.variant = "destructive";
		const expand = button("Show machines");
		expand.dataset.variant = "ghost";
		expand.dataset.phone = "hidden";
		const machines = node("div");
		const confirmText = node("p");
		confirmText.setAttribute("role", "status");
		const cancel = button("Cancel");
		const menuHost = node("div");
		menuHost.dataset.phone = "menu";
		const menuOptions = () => ({
			label: `Actions for ${nameText.textContent}`,
			items: [
				...compact.matches ? [{
					key: "machines",
					label: "Show machines"
				}] : [],
				{
					key: "rename",
					label: "Rename"
				},
				{
					key: "sending",
					label: send.textContent ?? "Enable sending",
					disabled: send.disabled
				},
				{
					key: "revoke",
					label: "Remove person",
					disabled: revoke.disabled,
					separated: true
				}
			],
			onSelect(key) {
				if (key === "machines") expand.click();
				else if (key === "rename") {
					nameActions.hidden = false;
					input.focus();
				} else if (key === "sending" || key === "revoke") {
					memberActions.hidden = false;
					confirm(memberId, key);
				}
			}
		});
		const row = {
			root: item,
			summary,
			nameText,
			roleText,
			roleChip,
			sendingText,
			sendingChip,
			nameActions,
			memberActions,
			menu: mountBrowserMenu(menuHost, menuOptions()),
			input,
			baseline: name,
			save,
			restore,
			send,
			revoke,
			expand,
			machines,
			machineKey: "",
			confirmation: confirmText,
			cancel
		};
		nameActions.append(field, save, restore);
		memberActions.append(send, revoke);
		const tableRow = table.row([
			person,
			nameText,
			roleChip,
			sendingChip,
			expand,
			menuHost
		]);
		item.append(tableRow, summary, nameActions, memberActions, machines, confirmText, cancel);
		restore.addEventListener("click", () => {
			input.value = row.baseline;
			persistDraft(memberId, row.baseline, input.value);
			render();
		}, { signal });
		input.addEventListener("input", () => {
			persistDraft(memberId, row.baseline, input.value);
			render();
		}, { signal });
		save.addEventListener("click", () => {
			const member = page.roster?.members.find((value) => value.memberId === memberId);
			if (!member || !available() || input.value === row.baseline) return;
			if (!memberName(input.value)) {
				localNotice = "Use a nonblank name of at most 64 UTF-8 bytes without control characters.";
				render();
				return;
			}
			change({
				kind: "rename",
				input: {
					operationId: crypto.randomUUID(),
					remoteId: member.remoteId,
					memberId,
					memberRevision: member.revision,
					name: input.value
				}
			});
		}, { signal });
		send.addEventListener("click", (event) => {
			if (event.detail <= 1) confirm(memberId, "sending");
		}, { signal });
		revoke.addEventListener("click", (event) => {
			if (event.detail <= 1) confirm(memberId, "revoke");
		}, { signal });
		cancel.addEventListener("click", () => {
			confirmation = void 0;
			render();
		}, { signal });
		expand.addEventListener("click", () => {
			if (!available()) return;
			selected = memberId;
			machineCursor = null;
			run(() => page.openMachines(memberId));
		}, { signal });
		for (const action of [send, revoke]) action.addEventListener("keydown", (event) => {
			if ((event.repeat || event.isComposing) && ["Enter", " "].includes(event.key)) event.preventDefault();
			if (event.key === "Escape") {
				confirmation = void 0;
				render();
			}
		}, { signal });
		rows.set(memberId, row);
		list.append(item);
		return row;
	}
	function render() {
		if (signal.aborted) return;
		root.dataset.peopleAccess = page.access;
		const view = page.roster;
		footer.replaceChildren(node("span", view ? `${view.members.length} ${view.members.length === 1 ? "person" : "people"} in this page` : ""), node("span", "Remove person · Enable / Disable sending in the row menu"));
		footer.hidden = !view;
		const outcome = page.outcome;
		if (localNotice) status.textContent = localNotice;
		else if (outcome?.state === "unknown") status.textContent = "This change is unconfirmed. Check its original outcome before another change.";
		else if (outcome?.state === "refused") status.textContent = "The change was refused. Review current access or use the local terminal.";
		else if (outcome?.state === "committed") status.textContent = outcome.sessionEnded ? "The change was saved and this session ended." : "The change was saved.";
		else status.textContent = page.access === "live" ? "People visible to this browser." : page.access === "checking" ? "Checking people…" : page.access === "lost" ? "This browser’s access ended. Use tmt remote members on this machine." : "People could not be confirmed. Use tmt remote members on this machine.";
		original.textContent = outcome?.state === "unknown" && page.intent ? `Original change ${page.intent.input.operationId}` : "";
		original.hidden = !original.textContent;
		recover.hidden = outcome?.state !== "unknown";
		recover.disabled = !page.canRecover || otherBusy();
		refreshButton.disabled = page.busy || otherBusy();
		first.hidden = page.onFirstPage;
		more.hidden = !view?.nextCursor;
		first.disabled = more.disabled = !available() || !!draftReason();
		facts.textContent = !view ? "" : [view.members.length ? "" : "No people in this page.", view.administrator ? "" : "Only a designated admin can change sending or remove people. Use tmt remote members on this machine."].filter(Boolean).join(" ");
		facts.hidden = !facts.textContent;
		if (view && !draftsLoaded) {
			draftsLoaded = true;
			try {
				for (const [id, draft] of readPersonDrafts(sessionStorage, view.remoteId)) {
					const member = view.members.find((item) => item.memberId === id);
					const row = rows.get(id) ?? rowFor(id, member?.displayName ?? draft.baseline);
					row.input.value = draft.value;
					if (row.input.value !== row.baseline) row.nameActions.hidden = false;
					else persistDraft(id, row.baseline, row.input.value);
				}
			} catch {
				localNotice = "This browser could not restore an unsent name after reload.";
			}
		}
		const current = new Set(view?.members.map((member) => member.memberId) ?? []);
		for (const [id, row] of rows) if (!current.has(id)) {
			if (row.input.value === row.baseline) {
				row.menu.dispose();
				row.root.remove();
				rows.delete(id);
			} else {
				row.root.hidden = false;
				row.summary.className = "";
				row.summary.textContent = "This person is not in the current page. Your unsent name is kept; restore it to continue.";
				row.save.disabled = row.send.disabled = row.revoke.disabled = row.expand.disabled = true;
				row.restore.hidden = false;
				row.restore.disabled = page.busy || otherBusy();
			}
		}
		for (const member of view?.members ?? []) {
			const row = rows.get(member.memberId) ?? rowFor(member.memberId, member.displayName);
			row.root.hidden = false;
			row.summary.className = "tmt-ui-visually-hidden";
			if (row.input.value === row.baseline) row.input.value = member.displayName;
			row.baseline = member.displayName;
			if (row.input.value === row.baseline) persistDraft(member.memberId, row.baseline, row.input.value);
			else row.nameActions.hidden = false;
			row.summary.textContent = `${member.displayName} · ${member.role === "owner" ? "Owner" : "Member"} · Sending ${member.sendingEnabled ? "on" : "off"}${member.revokedAtMs === null ? "" : " · Revoked"}`;
			row.nameText.textContent = member.displayName;
			row.roleText.textContent = member.role === "owner" ? "Owner" : "Member";
			row.roleChip.dataset.roleTone = member.role === "owner" ? "selected" : "neutral";
			row.sendingChip.dataset.tone = member.revokedAtMs !== null ? "blocked" : member.sendingEnabled ? "working" : "neutral";
			row.sendingText.textContent = member.revokedAtMs !== null ? "Revoked" : member.sendingEnabled ? "Sending on" : "Sending off";
			const editable = available() && member.revokedAtMs === null;
			row.input.disabled = !editable;
			row.save.disabled = !editable || row.input.value === row.baseline;
			row.restore.hidden = row.input.value === row.baseline;
			row.restore.disabled = page.busy || otherBusy();
			row.input.setAttribute("aria-label", `Person name for ${member.displayName}`);
			row.save.setAttribute("aria-label", `Save name for ${member.displayName}`);
			row.restore.setAttribute("aria-label", `Restore name for ${member.displayName}`);
			row.send.setAttribute("aria-label", `${member.sendingEnabled ? "Disable" : "Enable"} sending for ${member.displayName}`);
			row.revoke.setAttribute("aria-label", `Remove ${member.displayName}`);
			row.expand.setAttribute("aria-label", `Show machines for ${member.displayName}`);
			row.send.hidden = row.revoke.hidden = member.role === "owner";
			row.send.disabled = row.revoke.disabled = member.role === "owner" || !editable || !view.administrator;
			row.send.textContent = member.sendingEnabled ? "Disable sending" : "Enable sending";
			row.expand.disabled = !available();
			row.expand.textContent = selected === member.memberId ? "Refresh machines" : "Show machines";
			const machineKey = JSON.stringify([
				selected === member.memberId,
				page.machineAccess,
				page.machines,
				machineCursor,
				available(),
				member.displayName
			]);
			if (row.machineKey !== machineKey) {
				row.machineKey = machineKey;
				row.machines.replaceChildren();
				if (selected === member.memberId && page.machineAccess === "checking") row.machines.append(node("p", "Checking machines…"));
				if (selected === member.memberId && page.machineAccess === "unconfirmed") row.machines.append(node("p", "Machine observations could not be confirmed."));
				if (selected === member.memberId && page.machines?.memberId === member.memberId) {
					if (!page.machines.machines.length) row.machines.append(node("p", "No machines in this page."));
					for (const machine of page.machines.machines) {
						const observed = machine.liveSessionCount === null ? "Activity unavailable" : machine.liveSessionCount === 0 ? "No live sessions reported" : `${machine.liveSessionCount} live ${machine.liveSessionCount === 1 ? "session" : "sessions"} reported`;
						row.machines.append(node("p", `${machine.name} · ${machine.kind}${machine.thisBrowser ? " · This browser" : ""}${machine.revoked ? " · Revoked" : machine.expiresAtMs !== null && machine.expiresAtMs <= Date.now() ? " · Expiry passed locally" : machine.grantLive ? " · Access eligible" : " · Access not active"} · ${observed} · Last used ${machine.lastUsedAtMs === null ? "not recorded" : new Date(machine.lastUsedAtMs).toLocaleString()} · Last activity ${machine.lastActivityAtMs === null ? "not observed" : new Date(machine.lastActivityAtMs).toLocaleString()}`));
					}
					if (machineCursor !== null) {
						const firstMachine = button("First machines");
						firstMachine.setAttribute("aria-label", `First machines for ${member.displayName}`);
						firstMachine.disabled = !available();
						firstMachine.addEventListener("click", () => {
							machineCursor = null;
							run(() => page.openMachines(member.memberId));
						}, { signal });
						row.machines.append(firstMachine);
					}
					if (page.machines.nextCursor) {
						const next = button("Next machines");
						next.setAttribute("aria-label", `Next machines for ${member.displayName}`);
						next.disabled = !available();
						next.addEventListener("click", () => {
							const cursor = page.machines?.nextCursor;
							if (cursor) {
								machineCursor = cursor;
								run(() => page.openMachines(member.memberId, cursor));
							}
						}, { signal });
						row.machines.append(next);
					}
				}
			}
			const pending = confirmation?.memberId === member.memberId && confirmation.revision === member.revision;
			row.confirmation.textContent = !pending ? "" : confirmation.kind === "revoke" ? `This removes ${member.displayName}'s Remote access. Press Remove person again to confirm.` : `${confirmation.enabled ? "Enable" : "Disable"} sending for ${member.displayName}. Press the same action again to confirm.`;
			row.confirmation.hidden = !pending;
			row.cancel.hidden = !pending;
			row.memberActions.hidden = !pending;
			row.menu.update({
				label: `Actions for ${member.displayName}`,
				items: [
					...compact.matches ? [{
						key: "machines",
						label: row.expand.textContent ?? "Show machines",
						disabled: row.expand.disabled
					}] : [],
					{
						key: "rename",
						label: "Rename",
						disabled: row.input.disabled
					},
					{
						key: "sending",
						label: row.send.textContent ?? "Enable sending",
						disabled: row.send.disabled
					},
					{
						key: "revoke",
						label: "Remove person",
						disabled: row.revoke.disabled,
						separated: true
					}
				],
				onSelect(key) {
					if (key === "machines") row.expand.click();
					else if (key === "rename") {
						row.nameActions.hidden = false;
						row.input.focus();
					} else if (key === "sending" || key === "revoke") {
						row.memberActions.hidden = false;
						confirm(member.memberId, key);
					}
				}
			});
		}
	}
	refreshButton.addEventListener("click", () => void refresh(), { signal });
	first.addEventListener("click", () => {
		if (!heldBy()) run(() => page.refresh(null));
	}, { signal });
	more.addEventListener("click", () => {
		const cursor = page.roster?.nextCursor;
		if (cursor && !heldBy()) run(() => page.refresh(cursor));
	}, { signal });
	recover.addEventListener("click", () => void run(() => page.recover()), { signal });
	signal.addEventListener("abort", () => {
		for (const row of rows.values()) row.menu.dispose();
		page.dispose();
	}, { once: true });
	render();
	return {
		render,
		refresh,
		heldBy
	};
}
/**
* Decides when a busy mark is visible: only after busy has lasted the delay,
* then for at least the hold, so short work never flashes a mark.
*/
function createBusyMarkGate(onChange) {
	let busy = false;
	let shown = false;
	let shownAt = 0;
	let timer;
	const clear = () => {
		if (timer !== void 0) clearTimeout(timer);
		timer = void 0;
	};
	const show = (value) => {
		shown = value;
		if (value) shownAt = Date.now();
		onChange(value);
	};
	return {
		shown: () => shown,
		set(next) {
			if (next === busy) return;
			busy = next;
			clear();
			if (busy) {
				if (!shown) timer = setTimeout(() => show(true), 400);
				return;
			}
			if (!shown) return;
			const remaining = shownAt + 400 - Date.now();
			if (remaining <= 0) show(false);
			else timer = setTimeout(() => show(false), remaining);
		},
		/** Stops pending timers; a later busy start begins a fresh delay. */
		dispose() {
			clear();
			busy = false;
		}
	};
}
//#endregion
//#region src/settings-page.ts
/** The Remote management tabs (People, My devices and Settings): run once per mount of
* their markup. This bundle is loaded apart from the SDK, so the app hands it its part of the
* shell and the route's one remotes controller. */
async function settingsPage(shell, registry, initial) {
	const signal = shell?.signal;
	if (signal?.aborted) return () => {};
	function element(id) {
		const found = document.getElementById(id);
		if (!found) throw new Error(`Settings page lacks #${id}.`);
		return found;
	}
	const root = element("management");
	const opening = element("opening");
	const mode = element("limit-mode");
	const custom = element("limit-custom");
	const format = element("limit-format");
	const limitHint = format.textContent;
	const devices = element("devices");
	const refresh = element("refresh");
	const removeOthers = element("remove-others");
	const more = element("more");
	const first = element("first");
	const rows = /* @__PURE__ */ new Map();
	let previous;
	let choices;
	let confirmation;
	function targetSignature(target) {
		return JSON.stringify([
			target.name,
			target.revoked,
			target.talkEnabled,
			target.thisBrowser
		]);
	}
	function cancelConfirmation(refocus = false) {
		if (!confirmation) return;
		const { button, clientId } = confirmation;
		const panel = rows.get(clientId)?.querySelector("[data-confirmation]");
		if (panel) panel.hidden = true;
		button.removeAttribute("aria-describedby");
		button.setAttribute("aria-expanded", "false");
		confirmation = void 0;
		if (refocus && button.isConnected && !button.disabled) button.focus({ preventScroll: true });
	}
	/** A second deliberate press confirms only the same currently admitted presentation. */
	function confirmDevice(button, target, kind) {
		page.removalPreview = void 0;
		const signature = targetSignature(target);
		if (confirmation?.button === button && confirmation.signature === signature) {
			cancelConfirmation();
			return true;
		}
		cancelConfirmation();
		const panel = rows.get(target.clientId).querySelector("[data-confirmation]");
		const consequence = panel.querySelector("p");
		consequence.textContent = kind === "talk" ? `${target.name} will be able to send to its permitted agents. Press Enable sending again to confirm. You can disable sending later.` : target.thisBrowser ? `This ends Remote access for this browser (${target.name}). Press Remove again to confirm.` : `This ends Remote access for ${target.name}. Press Remove again to confirm.`;
		panel.hidden = false;
		button.setAttribute("aria-describedby", consequence.id);
		button.setAttribute("aria-expanded", "true");
		confirmation = {
			button,
			clientId: target.clientId,
			signature
		};
		return false;
	}
	let page;
	let people;
	let peopleView;
	const registryState = registry ?? remoteRegistryPage(void 0, shell);
	const otherHold = () => people?.busy ? "A People request is in progress." : people?.outcome?.state === "unknown" ? "A People change is unconfirmed. Check its original outcome first." : "";
	const draftNotice = "Save or restore the unsent device name before changing pages.";
	function unsentName() {
		for (const device of page.devices?.devices ?? []) {
			const name = rows.get(device.clientId)?.querySelector("input");
			if (name && name.value !== device.name) return name;
		}
	}
	registryState.blockedBy(() => {
		if (!page) return "";
		if (page.busy) return "A request is in progress. Wait for its outcome.";
		if (page.outcome?.state === "unknown") return "Another change is still unconfirmed. Check the saved value first.";
		return peopleView?.heldBy() || (unsentName() ? draftNotice : "");
	});
	/** Format fixed CLI hints as literal text, never interpret notice content as HTML. */
	function commandNotice(target, text) {
		target.replaceChildren();
		for (const part of text.split(/(tmt remote (?:pair|devices|settings))/g)) if (/^tmt remote (?:pair|devices|settings)$/.test(part)) {
			const code = document.createElement("code");
			code.className = "tmt-ui-code";
			code.textContent = part;
			target.append(code);
		} else target.append(document.createTextNode(part));
	}
	function capacityCopy(refusal) {
		return refusal?.code === "REMOTE_SESSION_LIMIT" ? "This browser has reached your machine's connection limit. Close another tab, or change the limit on your machine. Your pairing is unchanged." : void 0;
	}
	function openingChanged(value = page.settings?.settings) {
		return !!value && opening.value === "on" !== value.open;
	}
	function savedMode(value) {
		if (value.sessionsPerDeviceSource === "default") return "default";
		return value.sessionsPerDevice === null ? "off" : "custom";
	}
	function limitChanged(value = page.settings?.settings) {
		return !!value && (mode.value !== savedMode(value) || mode.value === "custom" && custom.value !== value.sessionsPerDevice);
	}
	function restoreLimit(value) {
		mode.value = savedMode(value);
		custom.value = value.sessionsPerDevice ?? "";
	}
	/** Busy is not disabled: only an unavailable control is disabled. A busy one keeps its look and
	* focus and is fenced by aria-disabled; every activation handler already refuses while busy. */
	function fence(button, unavailable) {
		button.disabled = unavailable || !!otherHold();
		if (page.busy && !unavailable) button.setAttribute("aria-disabled", "true");
		else button.removeAttribute("aria-disabled");
	}
	/** The action that carries the busy mark: the one the current write started from. */
	let markOwner;
	function markSlot(button) {
		let slot = button.querySelector(":scope > .tmt-ui-action-mark");
		if (!slot) {
			slot = createActionMark();
			button.prepend(slot);
		}
		return slot;
	}
	/** The shared delay and hold: nothing shows for the first 400 ms, then the mark stays 400 ms. */
	const busyMark = createBusyMarkGate((shown) => {
		if (markOwner) markSlot(markOwner).dataset.busy = String(shown);
	});
	function syncBusyMark() {
		for (const button of document.querySelectorAll("button.tmt-ui-action")) if (!button.closest("#remotes, #remote-head, #remote-switcher, #remote-context, #remote-local-name, #people")) markSlot(button);
		busyMark.set(page.busy);
	}
	function saveState(form, hint, changed, valid) {
		const button = element(form).querySelector("button[type=submit]");
		fence(button, !page.writableWhenIdle || !changed || !valid);
		element(hint).hidden = !page.writable || changed;
		const described = button.getAttribute("aria-describedby");
		if (!element(hint).hidden) button.setAttribute("aria-describedby", [described, hint].filter(Boolean).join(" "));
	}
	function recoverOriginal(event) {
		if (page.busy) return;
		run(async () => {
			await page.recover();
			if (page.access === "live") await refreshView();
		}, event.currentTarget);
	}
	/** Mount an empty live region before a device can originate a change. Never move it. */
	function deviceFeedback(clientId) {
		const feedback = document.createElement("div");
		feedback.className = "change-feedback";
		feedback.dataset.feedback = clientId;
		const status = document.createElement("p");
		status.dataset.outcomeSlot = "";
		status.setAttribute("role", "status");
		status.setAttribute("aria-live", "polite");
		status.setAttribute("aria-atomic", "true");
		const original = document.createElement("p");
		original.dataset.original = "";
		original.hidden = true;
		const recover = document.createElement("button");
		recover.type = "button";
		recover.className = "tmt-ui-action";
		recover.dataset.recover = "";
		recover.hidden = true;
		const label = document.createElement("span");
		label.className = "tmt-ui-action-label";
		label.textContent = "Check the saved value";
		recover.append(label);
		recover.addEventListener("click", recoverOriginal);
		feedback.append(status, original, recover);
		return feedback;
	}
	function renderOutcome(message = page.notice) {
		const origin = page.intent?.kind === "setting" ? page.intent.input.setting : page.intent?.kind === "remove-others" ? void 0 : page.intent?.input.clientId;
		const active = origin && [...document.querySelectorAll("[data-feedback]")].find((slot) => slot.dataset.feedback === origin) || document.querySelector("[data-feedback=\"shared\"]");
		for (const slot of document.querySelectorAll("[data-feedback]")) if (slot !== active) {
			const status = slot.querySelector("[data-outcome-slot]");
			if (status.textContent) commandNotice(status, "");
		}
		for (const slot of document.querySelectorAll("[data-feedback]")) {
			const status = slot.querySelector("[data-outcome-slot]");
			const original = slot.querySelector("[data-original]");
			const recover = slot.querySelector("[data-recover]");
			const selected = slot === active;
			status.id = selected ? "outcome" : "";
			original.id = selected ? "original" : "";
			recover.id = selected ? "recover" : "";
			const text = selected ? message : "";
			if (status.textContent !== text) commandNotice(status, text);
			status.dataset.state = selected ? page.outcome?.state ?? "pending" : "";
			slot.dataset.tone = page.busy ? "waiting" : page.outcome?.state === "committed" ? "working" : "blocked";
			original.textContent = selected && page.intent && (page.outcome?.state === "unknown" || page.outcome?.state === "refused") ? `Original change ${page.intent.input.operationId}` : "";
			original.hidden = !original.textContent;
			recover.hidden = !selected || !page.canRecover;
			fence(recover, false);
			recover.setAttribute("aria-busy", String(page.busy));
		}
	}
	function render() {
		if (signal?.aborted) return;
		if (people && page.access === "lost" && people.access !== "lost") people.invalidateAccess(true);
		else if (people && page.access === "unconfirmed" && ["checking", "live"].includes(people.access)) people.invalidateAccess();
		peopleView?.render();
		registryState(page.access === "live" ? "Connected" : page.access === "lost" ? "Access ended" : page.access === "checking" ? "Checking" : "Unconfirmed", void 0, managementRole(page.access, page.settings?.capabilities.settingsWrite) ?? null);
		if (confirmation) {
			const target = page.devices?.devices.find((device) => device.clientId === confirmation.clientId);
			if (!page.writable || !target || targetSignature(target) !== confirmation.signature) cancelConfirmation();
		}
		root.dataset.access = page.access;
		const capacity = capacityCopy(page.accessRefusal);
		const access = capacity ?? {
			checking: "Checking current access…",
			live: "Current browser access confirmed.",
			lost: "Current browser access refused.",
			unconfirmed: "Current browser access unconfirmed."
		}[page.access];
		if (element("access").textContent !== access) element("access").textContent = access;
		const announcement = capacity ?? {
			checking: "",
			live: "Browser access confirmed",
			lost: "Access ended",
			unconfirmed: "Access unconfirmed"
		}[page.access];
		if (announcement && element("access-announcement").textContent !== announcement) element("access-announcement").textContent = announcement;
		const editable = page.access === "live" && page.settings?.capabilities.settingsWrite === true;
		element("read-only").hidden = editable || page.access !== "live";
		const designation = element("designation-command");
		designation.hidden = editable || page.access !== "live";
		if (!designation.hidden) element("designation-code").textContent = `tmt remote members designate ${page.clientId}`;
		element("access-notice").dataset.tone = page.access === "live" ? editable ? "working" : "review" : page.access === "checking" ? "waiting" : "blocked";
		const reason = capacity ?? (otherHold() || (!editable ? page.access === "live" ? "" : "Current browser access could not be confirmed." : page.outcome?.state === "unknown" ? "Another change is still unconfirmed. Check the saved value first." : page.outcome?.state === "refused" && page.outcome.reason === "REMOTE_MANAGEMENT_CAPACITY" ? "Browser change limit reached. Use the local CLI; do not retry or reset storage." : ""));
		element("controls-reason").textContent = reason;
		element("controls-reason").hidden = !reason;
		for (const button of document.querySelectorAll("button")) {
			if (button.closest("#remotes, #remote-head, #remote-switcher, #remote-context, #remote-local-name, #remote-locked, #owner-invitation, #people")) continue;
			if (reason) button.setAttribute("aria-describedby", "controls-reason");
			else button.removeAttribute("aria-describedby");
			button.setAttribute("aria-busy", String(page.busy));
		}
		const openingForm = element("opening-form");
		if (editable) openingForm.removeAttribute("aria-describedby");
		else openingForm.setAttribute("aria-describedby", "read-only");
		element("limit-form").setAttribute("aria-describedby", editable ? "limit-help" : "limit-help read-only");
		let renamed;
		if (page.settings) {
			const value = page.settings.settings;
			element("opening-value").textContent = `${value.open ? "On" : "Off"} · ${value.source}`;
			element("limit-value").textContent = `${value.sessionsPerDevice ?? "Off (unlimited)"} · ${value.sessionsPerDeviceSource}`;
			const warning = element("warning");
			warning.textContent = value.warning ?? "";
			warning.hidden = value.warning === null;
			if (previous?.value !== value) {
				const { outcome } = page;
				if (outcome !== previous?.outcome && outcome?.state === "committed" && page.intent?.kind === "rename") renamed = page.intent.input;
				const saved = outcome !== previous?.outcome ? page.committedSetting : void 0;
				const openingBase = saved?.field === "open" ? saved.value : previous?.value;
				const limitBase = saved?.field === "sessions-per-device" ? saved.value : previous?.value;
				if (!openingBase || !openingChanged(openingBase)) opening.value = value.open ? "on" : "off";
				if (!limitBase || !limitChanged(limitBase)) restoreLimit(value);
				previous = {
					value,
					outcome
				};
			}
		}
		custom.required = mode.value === "custom";
		element("limit-custom-field").hidden = !custom.required;
		if (custom.required) {
			const error = custom.value ? sessionLimitError(custom.value) : "";
			custom.setCustomValidity(error);
			custom.setAttribute("aria-invalid", String(!!error));
			format.className = error ? browserUiClasses.fieldError : browserUiClasses.fieldDescription;
			const message = error || limitHint;
			if (format.textContent !== message) format.textContent = message;
		}
		for (const field of [
			opening,
			mode,
			custom
		]) field.disabled = !editable || field === custom && mode.value !== "custom";
		for (const button of document.querySelectorAll("form button:not(.tmt-ui-menu-trigger):not([role=\"option\"])")) fence(button, !page.writableWhenIdle);
		if (page.settings) {
			choices ??= [settingsChoice(opening, element("opening-options"), signal), settingsChoice(mode, element("limit-mode-options"), signal)];
			for (const update of choices) update();
		}
		element("opening-discard").hidden = !page.writableWhenIdle || !openingChanged();
		element("limit-discard").hidden = !page.writableWhenIdle || !limitChanged();
		saveState("opening-form", "opening-unchanged", openingChanged(), opening.checkValidity());
		saveState("limit-form", "limit-unchanged", limitChanged(), mode.value !== "custom" || custom.checkValidity());
		removeOthers.hidden = page.removalPreview?.count === 0 || page.onFirstPage && page.devices?.nextCursor === null && page.devices.devices.every((device) => device.clientId === page.clientId);
		fence(removeOthers, !page.writableWhenIdle || page.removalPreview?.count === 0);
		const preview = page.removalPreview;
		const panel = element("remove-others-confirmation");
		panel.hidden = !preview || preview.count === 0 || !page.writable;
		removeOthers.setAttribute("aria-expanded", String(!panel.hidden));
		if (!panel.hidden && preview) {
			element("remove-others-consequence").textContent = `This ends Remote access for ${preview.count} other ${preview.count === 1 ? "device" : "devices"}. This browser stays connected. Press Remove the others again to confirm.`;
			removeOthers.setAttribute("aria-describedby", "remove-others-consequence");
		}
		fence(refresh, false);
		more.hidden = !page.devices?.nextCursor;
		fence(more, false);
		first.hidden = page.onFirstPage;
		fence(first, false);
		if (page.devices) {
			const current = new Set(page.devices.devices.map((device) => device.clientId));
			for (const [id, row] of rows) if (!current.has(id)) {
				row.remove();
				rows.delete(id);
			}
			for (const device of page.devices.devices) {
				let row = rows.get(device.clientId);
				if (!row) {
					row = document.createElement("div");
					row.className = "device tmt-ui-list-row";
					const summary = document.createElement("p");
					summary.className = "device-summary";
					const form = document.createElement("form");
					const label = document.createElement("label");
					const name = document.createElement("input");
					name.id = `name-${device.clientId}`;
					name.className = "tmt-ui-field-control";
					label.id = `${name.id}-label`;
					label.className = "tmt-ui-field-label";
					name.setAttribute("aria-labelledby", label.id);
					name.defaultValue = device.name;
					name.required = true;
					name.maxLength = 64;
					label.htmlFor = name.id;
					label.textContent = "Device name";
					const save = document.createElement("button");
					save.type = "submit";
					save.className = "tmt-ui-action";
					const saveLabel = document.createElement("span");
					saveLabel.className = "tmt-ui-action-label";
					saveLabel.textContent = "Rename";
					save.append(saveLabel);
					const restore = document.createElement("button");
					restore.type = "button";
					restore.className = "tmt-ui-action";
					restore.dataset.restoreName = "";
					const restoreLabel = document.createElement("span");
					restoreLabel.className = "tmt-ui-action-label";
					restoreLabel.textContent = "Restore name";
					restore.append(restoreLabel);
					name.addEventListener("input", () => {
						restore.hidden = !page.writableWhenIdle || name.value === name.defaultValue;
						if (restore.hidden) renderOutcome();
					});
					restore.addEventListener("click", () => {
						if (!page.writable || otherHold() || name.disabled) return;
						name.value = name.defaultValue;
						restore.hidden = true;
						renderOutcome();
						name.focus({ preventScroll: true });
					});
					const revoke = document.createElement("button");
					revoke.type = "button";
					revoke.dataset.action = "revoke";
					revoke.className = "tmt-ui-action";
					revoke.dataset.variant = "destructive";
					const revokeLabel = document.createElement("span");
					revokeLabel.className = "tmt-ui-action-label";
					revokeLabel.textContent = "Remove";
					revoke.append(revokeLabel);
					revoke.addEventListener("click", (event) => {
						if (event.detail > 1 || !page.writable) return;
						const target = page.devices?.devices.find((item) => item.clientId === device.clientId);
						if (!target || target.revoked) return;
						if (!confirmDevice(revoke, target, "revoke")) return;
						change({
							kind: "revoke",
							input: {
								operationId: crypto.randomUUID(),
								clientId: device.clientId
							}
						}, revoke);
					});
					form.addEventListener("submit", (event) => {
						event.preventDefault();
						if (!page.writable) return;
						change({
							kind: "rename",
							input: {
								operationId: crypto.randomUUID(),
								clientId: device.clientId,
								name: name.value
							}
						}, save);
					});
					const field = document.createElement("div");
					field.className = "tmt-ui-field";
					field.append(label, name);
					const talk = document.createElement("button");
					talk.type = "button";
					talk.className = "tmt-ui-action";
					talk.dataset.action = "talk";
					const talkLabel = document.createElement("span");
					talkLabel.className = "tmt-ui-action-label";
					talk.append(talkLabel);
					talk.addEventListener("click", (event) => {
						if (event.detail > 1 || !page.writable) return;
						const target = page.devices?.devices.find((item) => item.clientId === device.clientId);
						if (!target || target.revoked) return;
						if (!target.talkEnabled && !confirmDevice(talk, target, "talk")) return;
						change({
							kind: "talk",
							input: {
								operationId: crypto.randomUUID(),
								clientId: target.clientId,
								enabled: !target.talkEnabled
							}
						}, talk);
					});
					form.append(field, save, restore, talk, revoke);
					const panel = document.createElement("div");
					panel.className = browserUiClasses.notice;
					panel.dataset.confirmation = "";
					panel.id = `confirm-${device.clientId}`;
					panel.hidden = true;
					const consequence = document.createElement("p");
					consequence.id = `${panel.id}-consequence`;
					consequence.className = browserUiClasses.noticeBody;
					consequence.setAttribute("role", "status");
					const cancel = document.createElement("button");
					cancel.type = "button";
					cancel.className = "tmt-ui-action";
					const cancelLabel = document.createElement("span");
					cancelLabel.className = "tmt-ui-action-label";
					cancelLabel.textContent = "Cancel";
					cancel.append(cancelLabel);
					cancel.addEventListener("click", () => cancelConfirmation(true));
					const actions = document.createElement("div");
					actions.className = browserUiClasses.noticeActions;
					actions.append(cancel);
					panel.append(consequence, actions);
					for (const button of [talk, revoke]) {
						button.setAttribute("aria-controls", panel.id);
						button.setAttribute("aria-expanded", "false");
						button.addEventListener("keydown", (event) => {
							if ((event.repeat || event.isComposing) && ["Enter", " "].includes(event.key)) event.preventDefault();
						});
					}
					row.addEventListener("keydown", (event) => {
						if (event.key === "Escape" && confirmation?.clientId === device.clientId) {
							event.preventDefault();
							cancelConfirmation(true);
						}
					});
					const disabledReason = document.createElement("p");
					disabledReason.id = `device-reason-${device.clientId}`;
					disabledReason.className = "tmt-ui-field-description";
					row.append(summary, form, panel, deviceFeedback(device.clientId), disabledReason);
					rows.set(device.clientId, row);
					devices.append(row);
				}
				row.querySelector(".device-summary").textContent = `${device.name}${device.thisBrowser ? " · This device" : ""} · ${device.kind} · ${device.revoked ? "Revoked" : `Paired · Sending ${device.talkEnabled ? "on" : "off"}`} · ${device.liveSessionCount} live ${device.liveSessionCount === 1 ? "session" : "sessions"} · Last used ${device.lastUsedAtMs === null ? "Not recorded" : new Date(device.lastUsedAtMs).toLocaleString()}`;
				row.querySelector("[data-action=\"talk\"] .tmt-ui-action-label").textContent = device.talkEnabled ? "Disable sending" : "Enable sending";
				const form = row.querySelector("form");
				form.setAttribute("aria-label", `Device ${device.name}`);
				const name = row.querySelector("input");
				syncDeviceName(name, device.name, renamed?.clientId === device.clientId ? renamed.name : void 0);
				const restore = form.querySelector("[data-restore-name]");
				restore.hidden = !page.writableWhenIdle || device.revoked || name.value === device.name;
				restore.setAttribute("aria-label", `Restore name for ${device.name}`);
				name.removeAttribute("aria-labelledby");
				name.setAttribute("aria-label", `Device name for ${device.name}`);
				row.querySelector("button[type=submit]").setAttribute("aria-label", device.thisBrowser ? `Rename this device (${device.name})` : `Rename ${device.name}`);
				row.querySelector("[data-action=\"talk\"]").setAttribute("aria-label", `${device.talkEnabled ? "Disable" : "Enable"} sending for ${device.name}`);
				row.querySelector("button[data-action=\"revoke\"]").setAttribute("aria-label", `Remove ${device.name}`);
				name.disabled = !editable || device.revoked;
				if (editable) name.removeAttribute("aria-describedby");
				else name.setAttribute("aria-describedby", "read-only");
				const disabledReason = element(`device-reason-${device.clientId}`);
				disabledReason.textContent = page.outcome?.state === "unknown" && page.intent?.kind !== "setting" && page.intent?.kind !== "remove-others" && page.intent?.input.clientId === device.clientId ? "" : device.revoked ? "This device is revoked." : reason;
				disabledReason.hidden = !disabledReason.textContent;
				for (const button of row.querySelectorAll("form button")) {
					fence(button, !page.writableWhenIdle || device.revoked);
					if (disabledReason.textContent) button.setAttribute("aria-describedby", disabledReason.id);
					else if (confirmation?.button === button) button.setAttribute("aria-describedby", `confirm-${device.clientId}-consequence`);
					else button.removeAttribute("aria-describedby");
					button.setAttribute("aria-busy", String(page.busy));
				}
			}
		}
		const currentView = shell ? remoteItem(location.pathname)?.id : void 0;
		const ownName = document.getElementById("current-browser-name");
		for (const device of page.devices?.devices ?? []) {
			const row = rows.get(device.clientId);
			if (!row) continue;
			const destination = currentView === "settings" && device.thisBrowser && ownName ? ownName : devices;
			if (row.parentElement !== destination) destination.append(row);
			row.hidden = currentView === "settings" && !device.thisBrowser;
			for (const action of row.querySelectorAll("[data-action]")) action.hidden = currentView === "settings";
		}
		const ownMissing = document.getElementById("current-browser-name-missing");
		if (ownMissing) ownMissing.hidden = !!page.devices?.devices.some((device) => device.thisBrowser);
		renderOutcome();
		syncBusyMark();
	}
	async function run(action, owner = refresh) {
		if (signal?.aborted || otherHold()) return;
		cancelConfirmation();
		if (!busyMark.shown()) markOwner = owner;
		const pending = action();
		render();
		try {
			await pending;
		} catch (error) {
			page.notice = error instanceof Error ? error.message : "Action unavailable.";
		}
		render();
	}
	/** Paint management first; only the optional section changes when its read completes. */
	async function refreshView(cursor) {
		await page.refresh(cursor);
		render();
	}
	async function change(intent, owner) {
		if (otherHold()) return;
		await run(() => page.submit(intent), owner);
		if (page.outcome?.state === "committed" && !page.outcome.sessionEnded) await run(() => refreshView(), owner);
	}
	function submitButton(form) {
		return form.querySelector("button[type=submit]");
	}
	element("opening-discard").addEventListener("click", () => {
		if (!page.writable || !page.settings || otherHold()) return;
		opening.value = page.settings.settings.open ? "on" : "off";
		render();
		opening.focus();
	});
	element("limit-discard").addEventListener("click", () => {
		if (!page.writable || !page.settings || otherHold()) return;
		restoreLimit(page.settings.settings);
		render();
		mode.focus();
	});
	element("opening-form").addEventListener("submit", (event) => {
		event.preventDefault();
		if (!page.writable) return;
		if (!openingChanged()) {
			render();
			return;
		}
		change({
			kind: "setting",
			input: {
				operationId: crypto.randomUUID(),
				setting: "open",
				value: opening.value === "on"
			}
		}, submitButton(element("opening-form")));
	});
	element("limit-form").addEventListener("submit", (event) => {
		event.preventDefault();
		if (!page.writable) return;
		if (mode.value === "default" || !limitChanged()) {
			render();
			return;
		}
		if (mode.value === "custom" && !custom.checkValidity()) return;
		const value = mode.value === "off" ? null : custom.value;
		change({
			kind: "setting",
			input: {
				operationId: crypto.randomUUID(),
				setting: "sessions-per-device",
				value
			}
		}, submitButton(element("limit-form")));
	});
	for (const field of [
		opening,
		mode,
		custom
	]) {
		field.addEventListener("input", render);
		field.addEventListener("change", render);
	}
	refresh.addEventListener("click", () => {
		if (page.busy) return;
		const ownedFocus = document.activeElement === refresh;
		let moved = false;
		const trackFocus = (event) => {
			if (event.target !== refresh && event.target !== document.body) moved = true;
		};
		const trackPointer = (event) => {
			if (!refresh.contains(event.target)) moved = true;
		};
		document.addEventListener("focusin", trackFocus, { signal });
		document.addEventListener("pointerdown", trackPointer, { signal });
		run(() => refreshView()).finally(() => {
			document.removeEventListener("focusin", trackFocus);
			document.removeEventListener("pointerdown", trackPointer);
			if (ownedFocus && !moved && refresh.isConnected && !refresh.disabled && (document.activeElement === document.body || document.activeElement === refresh)) refresh.focus({ preventScroll: true });
		});
	});
	function deviceDraftBlocks() {
		const name = unsentName();
		if (!name) return false;
		renderOutcome(draftNotice);
		name.focus();
		return true;
	}
	function navigate(cursor, owner) {
		if (page.busy || deviceDraftBlocks()) return;
		run(() => refreshView(cursor), owner);
	}
	element("copy-designation").addEventListener("click", () => {
		if (page.access !== "live") return;
		navigator.clipboard.writeText(`tmt remote members designate ${page.clientId}`).then(() => {
			element("designation-copy-feedback").textContent = "Copied.";
		}, () => {
			element("designation-copy-feedback").textContent = "Copy failed. Select the command and copy it manually.";
		});
	});
	element("remove-others").addEventListener("click", (event) => {
		if (event.detail > 1 || !page.writable) return;
		if (deviceDraftBlocks()) return;
		if (page.removalPreview && page.removalPreview.count > 0) {
			const fingerprint = page.removalPreview.fingerprint;
			page.removalPreview = void 0;
			change({
				kind: "remove-others",
				input: {
					operationId: crypto.randomUUID(),
					fingerprint
				}
			}, removeOthers);
		} else {
			cancelConfirmation();
			run(() => page.previewRemoval(), removeOthers);
		}
	});
	element("cancel-remove-others").addEventListener("click", () => {
		page.removalPreview = void 0;
		render();
		element("remove-others").focus();
	});
	element("remove-others").addEventListener("keydown", (event) => {
		const key = event;
		if ((key.repeat || key.isComposing) && ["Enter", " "].includes(key.key)) event.preventDefault();
		if (key.key === "Escape") {
			page.removalPreview = void 0;
			render();
		}
	});
	more.addEventListener("click", () => navigate(page.devices?.nextCursor ?? null, more));
	first.addEventListener("click", () => navigate(null, first));
	for (const button of document.querySelectorAll("[data-recover]")) button.addEventListener("click", recoverOriginal);
	if (shell) window.addEventListener("popstate", () => {
		if (!page) return;
		render();
		if (remoteItem(location.pathname)?.id === "members" && page.access === "live" && peopleView && !people?.roster && !people?.busy) peopleView.refresh();
	}, { signal });
	async function initialize(session) {
		if (page) return;
		shell?.observedSession?.(session);
		const reopen = async () => {
			signal?.throwIfAborted();
			const next = await reopenSession(session, { retry: "bounded" });
			signal?.throwIfAborted();
			if (management(next).clientId !== page.clientId) throw new Error("The paired browser changed.");
			session = next;
			shell?.observedSession?.(session);
			return session;
		};
		page = new ManagementPage(management(session), async () => management(await reopen()));
		const peopleRoot = shell && document.getElementById("people-content");
		if (shell && peopleRoot) {
			people = new MembersPage(members(session), async () => members(await reopen()), (error) => error instanceof RefusalError && [
				"REMOTE_GRANT_CHANGED",
				"REMOTE_SESSION_ENDED",
				"REMOTE_SESSION_EVICTED"
			].includes(error.code), accessRefused);
			peopleView = mountMembersPage(peopleRoot, people, shell.signal, () => page.access !== "live" || page.busy || page.outcome?.state === "unknown", () => {
				if (page) render();
			});
		}
		await run(() => refreshView());
		if (!signal?.aborted && page.access === "live") {
			if (remoteItem(location.pathname)?.id === "members") await peopleView?.refresh();
		}
	}
	function unavailable(error, report = true) {
		if (signal?.aborted) return;
		const capacity = capacityCopy(error instanceof RefusalError ? error : void 0);
		const ended = error instanceof RefusalError && [
			"REMOTE_DEVICE_REVOKED",
			"REMOTE_GRANT_EXPIRED",
			"REMOTE_SESSION_ENDED",
			"REMOTE_SESSION_EVICTED"
		].includes(error.code);
		commandNotice(element("access"), capacity ?? (ended ? "Current browser access refused. Use the local CLI." : "Remote may have stopped, or its reply couldn't be verified. Whether this browser is still paired could not be checked."));
		element("access-announcement").textContent = capacity ?? (ended ? "Access ended" : "Access unconfirmed");
		const verifiedEnded = error instanceof RefusalError && ["REMOTE_DEVICE_REVOKED", "REMOTE_GRANT_EXPIRED"].includes(error.code);
		if (report) registryState(verifiedEnded ? "Access ended" : "Unconfirmed");
		refresh.disabled = true;
		root.dataset.access = "unconfirmed";
		element("access-notice").dataset.tone = "blocked";
		element("controls-reason").textContent = capacity ?? "Current access is unavailable. Use the local CLI.";
	}
	try {
		if (shell && !initial) unavailable(void 0, false);
		else await initialize(initial ?? await reopenSession());
	} catch (error) {
		unavailable(error);
	}
	return (session) => {
		if (signal?.aborted) return;
		if (page && management(session).clientId !== page.clientId) {
			registryState("Unconfirmed", void 0, null);
			return;
		}
		if (!page) initialize(session).catch(unavailable);
		else if (page.access === "live") render();
	};
}
//#endregion
export { settingsPage };
