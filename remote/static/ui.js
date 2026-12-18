// What every section shares: DOM building, the words and number formats the Mac app uses, and the
// one confirmation sheet.

export const byId = (id) => document.getElementById(id);

export function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === undefined || value === null || value === false) continue;
    if (key === "class") node.className = value;
    else if (key === "text") node.textContent = value;
    else if (key.startsWith("on")) node.addEventListener(key.slice(2), value);
    else if (key in node) node[key] = value;
    else node.setAttribute(key, value === true ? "" : value);
  }
  node.append(...children.filter((child) => child !== undefined && child !== null && child !== false));
  return node;
}

export const button = (text, onclick, props = {}) => el("button", { type: "button", text, onclick, ...props });

const gib = 1073741824;
const decimals = (value, digits, locale) => value.toLocaleString(locale, { maximumFractionDigits: digits });
export const bytes = (value, locale) => `${decimals(value / gib, 2, locale)} GiB`;
export const cores = (value) => {
  const count = decimals(value, 1);
  return `${count} CPU ${count === "1" ? "core" : "cores"}`;
};
/** The over-headroom notice: the controller's template with its numbers formatted as the job rows format theirs. */
export function overHeadroomText(scheduler, locale) {
  const template = scheduler?.overHeadroomText ?? "";
  const values = scheduler?.overHeadroomValues;
  if (!values) return template;
  const percent = (share) => share.toLocaleString(locale, { style: "percent", maximumFractionDigits: 0 });
  const filled = { memoryFree: bytes(values.memoryFreeBytes, locale), memoryFreeShare: percent(values.memoryFreeShare), cpuIdleShare: percent(values.cpuIdleShare) };
  return template.replace(/\{(memoryFree|memoryFreeShare|cpuIdleShare)\}/g, (_, name) => filled[name]);
}
// An operator's minimum is exact, so a tiny one is not rounded away.
export const memoryMinimum = (value) => value === null ? "automatic" : value < 1048576 ? `${value.toLocaleString()} bytes` : value < gib ? `${decimals(value / 1048576, 2)} MiB` : bytes(value);
export const cpuMinimum = (value) => value === null ? "automatic" : `${value} CPU ${value === 1 ? "core" : "cores"}`;
/** The busy cores of the Mac's total: "2.5/8 cores". */
export const cpuLoad = (busy, total) => `${busy.toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 })}/${total} cores`;
export const plural = (count, word) => `${count.toLocaleString()} ${word}${count === 1 ? "" : "s"}`;
// One date format everywhere, as in the Mac app: abbreviated date and short time, no seconds.
const dateFormat = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
export const dateTime = (value) => dateFormat.format(new Date(value));
const dayFormat = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });
export const day = (value) => dayFormat.format(new Date(value));
export const capitalized = (value) => value.replaceAll("_", " ").replace(/^./, (letter) => letter.toUpperCase());

// The controller's tone as the dashboard's color class.
export const toneClass = (tone) => ({ positive: "green", caution: "orange", critical: "red", neutral: "" })[tone];

/** The fold's button while it hides waiting jobs. */
export const moreWaitingText = (hidden) => `Show ${hidden} more waiting`;
/** The app using the most, as the meters' caption names it. */
export const topAppText = (hog) => `Using the most: ${hog.name} ${bytes(hog.memoryBytes)}`;
// What a group's estimate rests on: its successful runs on this Mac in the last 30 days.
export function estimateBasis({ confidence, familySamples }) {
  const runs = familySamples === undefined ? "" : `, from ${plural(familySamples, "successful run")} on this Mac in the last 30 days`;
  return `${capitalized(confidence)} confidence${runs}. A workload new to the group borrows this estimate.`;
}

/** A duration such as "4m 35s": the two largest units, rounded to the smaller one. */
export function durationText(seconds) {
  const units = [["d", 86400], ["h", 3600], ["m", 60], ["s", 1]];
  let total = Math.round(seconds);
  const first = units.findIndex(([, size]) => total >= size);
  if (first < 0) return "0s";
  const smallest = units[Math.min(first + 1, units.length - 1)][1];
  total = Math.round(total / smallest) * smallest;
  const parts = [];
  for (const [unit, size] of units) {
    const count = Math.floor(total / size);
    total -= count * size;
    if (count) parts.push(`${count}${unit}`);
  }
  return parts.slice(0, 2).join(" ");
}

/** A short label. The accent marks a learned group or a significant parameter. */
export const chip = (text, accent = false) => el("span", { class: accent ? "chip accent" : "chip", text });

/** A parameter that changes the cost, marked by a weight as well as the accent; never a warning sign. */
export const featureChip = (feature, significant) => significant
  ? el("span", { class: "chip accent" }, el("span", { "aria-hidden": "true", text: "\u2696\ufe0e " }), el("span", { class: "visually-hidden", text: "Significant parameter " }), feature)
  : chip(feature);

export const card = (title, subtitle, ...children) => el("section", { class: "card" },
  el("div", { class: "section-header" }, el("h3", { text: title }), subtitle && el("p", { text: subtitle })), ...children);

export const emptyState = (title, message, ...extra) => el("div", { class: "empty-state" }, el("p", { class: "empty-title", text: title }), el("p", { text: message }), ...extra);

export const facts = (rows) => el("dl", { class: "facts" }, ...rows.flatMap(([label, value]) => [el("dt", { text: label }), el("dd", { text: value })]));

/**
 * Asks before a change. The dialog element traps focus, closes on Escape and returns focus.
 * Resolves true only for the confirm button.
 */
export function confirmSheet({ title, copy, body = [], action, cancel = "Cancel", destructive = false, ready = true }) {
  const dialog = byId("sheet");
  byId("sheet-title").textContent = title;
  byId("sheet-copy").textContent = copy;
  byId("sheet-body").replaceChildren(...body);
  const confirm = byId("sheet-confirm");
  confirm.textContent = action;
  confirm.className = destructive ? "primary destructive-fill" : "primary";
  confirm.disabled = !ready;
  byId("sheet-cancel").textContent = cancel;
  // Escape leaves the previous return value in place, so it is cleared first.
  dialog.returnValue = "";
  dialog.showModal();
  return new Promise((resolve) => dialog.addEventListener("close", () => resolve(dialog.returnValue === "confirm"), { once: true }));
}
