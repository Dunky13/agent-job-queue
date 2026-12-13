import { running, waiting } from "./schema.mjs";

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
const decimals = (value, digits) => value.toLocaleString(undefined, { maximumFractionDigits: digits });
// The paused banner tells a pause the restart took from one the operator chose.
export const pausedBanner = (queue) => queue.pausedByRestart ? "Paused after a restart; resume to run queued jobs." : "Queue paused. Waiting jobs will not start automatically.";
export const bytes = (value) => `${decimals(value / gib, 2)} GiB`;
export const cores = (value) => {
  const count = decimals(value, 1);
  return `${count} CPU ${count === "1" ? "core" : "cores"}`;
};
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

// The same word on a row, its detail and the Mac app: the state while running, Waiting while it
// waits, the outcome once finished.
export function statusWord(job) {
  if (running(job)) return job.kind === "lease" ? "Leased" : capitalized(job.state);
  if (waiting(job)) return "Waiting";
  if ((job.exitCode ?? 0) !== 0) return exitWord(job.exitCode);
  if (job.state === "done" || job.state === "succeeded") return "Succeeded";
  if (job.state === "released") return (job.reason ?? "released") === "released" ? "Released" : "Cancelled";
  return job.state === "canceled" ? "Cancelled" : capitalized(job.state);
}

// A kill and a stop are not the command's own failure.
const exitWord = (code) => code === 137 ? "Killed (exit 137)" : code === 143 ? "Stopped (exit 143)" : `Failed (exit ${code})`;

/** The active jobs by kind, so the pill and the Running count agree: "3 running · 1 lease · 1 paused". */
export function activeText(jobs) {
  const active = jobs.filter(running);
  const leases = active.filter((job) => job.kind === "lease").length;
  const paused = active.filter((job) => job.kind !== "lease" && job.state === "paused").length;
  return [`${active.length - leases - paused} running`, leases && plural(leases, "lease"), paused && `${paused} paused`].filter(Boolean).join(" · ");
}

/** The fold's button while it hides waiting jobs. */
export const moreWaitingText = (hidden) => `Show ${hidden} more waiting`;
/** The app using the most, as the meters' caption names it. */
export const topAppText = (hog) => `Using the most: ${hog.name} ${bytes(hog.memoryBytes)}`;
/** The share of memory the controller keeps free: the operator's headroom, at least 1 GiB. */
export const memoryHeadroomShare = (percent, total) => Math.max(percent / 100, gib / total);
/** The memory headroom's label, naming the 1 GiB minimum while it is the larger. */
export const memoryHeadroomLabel = (percent, total) => memoryHeadroomShare(percent, total) > percent / 100 ? `Headroom ${percent}%, at least 1 GiB` : `Headroom ${percent}%`;

/** The queue advice in a few words beside the Parallel menu, while it says to change the current limit. */
export function adviceHint(advice, limit) {
  if (!advice || advice.limit === null || advice.limit !== limit) return "";
  if (advice.action === "raise") return `Advice: raise to ${advice.limit + 1}`;
  return advice.action === "lower" && advice.limit > 1 ? `Advice: lower to ${advice.limit - 1}` : "";
}

/** The over-headroom notice in numbers for the resource the controller says is over; empty while it is not. */
export function overHeadroomText(snapshot, settings) {
  const scheduler = snapshot?.scheduler;
  const host = scheduler?.host;
  if (!scheduler?.floorOverHeadroom || !host) return "";
  const free = host.availableMemoryBytes / host.totalMemoryBytes;
  const percent = (share) => `${Math.round(share * 100)}%`;
  const jobs = snapshot.queue.running === 1 ? "1 queue job is" : `${snapshot.queue.running} queue jobs are`;
  // The controller keeps at least 1 GiB free, more than a small headroom on a small Mac.
  const memoryLimit = !settings ? "" : host.totalMemoryBytes * settings["headroom.memory"] / 100 < gib ? ", less than the 1 GiB minimum headroom" : `, less than your ${settings["headroom.memory"]}% headroom`;
  const memory = `${bytes(host.availableMemoryBytes)} of memory is free (${percent(free)})${memoryLimit}`;
  const cpu = `${percent(1 - host.cpuBusyCores / host.cpuCores)} of the CPU is idle${settings ? `, less than your ${settings["headroom.cpu"]}% headroom` : ""}`;
  // A controller that does not say which resource is over: claim neither.
  const state = { memory, cpu, both: `${memory}, and ${cpu}` }[scheduler.overHeadroom] ?? "less than your headroom is free";
  return `Over headroom: ${jobs} running and ${state}. The jobs your limit guarantees keep running; no extra job starts until it clears.`;
}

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
