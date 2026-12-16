import { setupProfiles } from "./profiles.js";
import { snapshotSchema, csrfSchema, resultSchema, errorSchema, logSchema, settingsSchema, adviceSchema, waiting, running, eligible, atLaneEnd } from "./schema.mjs";
import { byId, el, button, bytes, cores, cpuLoad, plural, capitalized, dateTime, statusWord, activeText, adviceHint, overHeadroomText, moreWaitingText, topAppText, memoryHeadroomShare, memoryHeadroomLabel, durationText, chip, card, emptyState, facts, confirmSheet, pausedBanner } from "./ui.js";

const POLL_MS = 5000;
const STALE_MS = 20000;
const state = { snapshot: null, lastSuccess: 0, error: "", busy: false, readController: null, generation: 0, timer: null, staleTimer: null,
  section: "queue", job: null, confirmation: null, logController: null, logJob: null, listKey: "", jobKey: "", renderKey: "",
  hash: "", settings: null, advice: null, extrasError: "", extrasLoading: false, extrasGeneration: 0, headroomDirty: false, allWaiting: false };
// Past this many waiting jobs the rest fold away, so Finished and its failures stay in reach.
const WAITING_PREVIEW = 5;
const timeFormat = new Intl.DateTimeFormat(undefined, { timeStyle: "short" });
const stale = () => !state.snapshot || Boolean(state.error) || Date.now() - state.lastSuccess > STALE_MS;
const actionsDisabled = () => state.busy || profiles.isBusy() || stale();
const errorMessage = (error) => error instanceof Error ? error.message : "The request could not be completed.";
const jobName = (job) => job.title || job.executable || `Job #${job.id}`;
const failed = (job) => job.state === "failed" || (job.exitCode ?? 0) !== 0;
const distinctPhase = (job) => job.phase && job.phase.replaceAll("_", " ").toLowerCase() !== job.state.replaceAll("_", " ").toLowerCase() ? capitalized(job.phase) : "";
const predictionText = (prediction) => `Estimate ${bytes(prediction.memoryBytes)} · ${cores(prediction.cpuCores)} · ${prediction.confidence} confidence (${prediction.samples} runs, ${prediction.source})`;
const observedText = (observed) => `Memory ${bytes(observed.memoryBytes)} · peak ${bytes(observed.peakMemoryBytes)} · ${cores(observed.cpuCores)}${observed.complete ? "" : observed.samples ? " · partial sample coverage" : " · collecting"}`;

const statusTone = (job) => failed(job) ? "red" : job.state === "paused" || waiting(job) ? "orange" : running(job) ? "green" : "";

async function request(path, schema, options = {}) {
  const controller = new AbortController();
  const abort = () => controller.abort();
  options.signal?.addEventListener("abort", abort, { once: true });
  if (options.signal?.aborted) abort();
  let timedOut = false;
  const timeout = setTimeout(() => { timedOut = true; controller.abort(); }, 25000);
  try {
    const response = await fetch(path, { credentials: "same-origin", cache: "no-store", ...options, signal: controller.signal });
    if (!response.ok) {
      if (response.status === 401) throw new Error("Access expired. Reload this page to sign in again.");
      const result = errorSchema.safeParse(await response.json().catch(() => null));
      throw new Error(result.success ? result.data.error : `Your Mac could not complete the request (${response.status}).`);
    }
    const result = schema.safeParse(await response.json());
    if (!result.success) throw new Error("The queue returned an unexpected response. Refresh to try again.");
    return result.data;
  } catch (error) {
    if (timedOut) throw new Error("The request timed out. Refresh to check the queue before trying again.", { cause: error });
    throw error;
  } finally {
    clearTimeout(timeout);
    options.signal?.removeEventListener("abort", abort);
  }
}

async function post(path, body, schema = resultSchema) {
  const { token } = await request("/api/csrf", csrfSchema);
  return request(path, schema, { method: "POST", headers: { "Content-Type": "application/json", "X-CSRFToken": token }, body: JSON.stringify(body) });
}

function announce(message) { byId("announcement").textContent = message; }

const profiles = setupProfiles({ request, post, announce, queueBusy: () => state.busy, show: () => show("learning"), navigate: go, moved, focusView });

function show(section) {
  if (section !== "job") { state.logController?.abort(); state.logController = null; byId("refresh-log").disabled = false; state.job = null; state.jobKey = ""; }
  state.section = section;
  for (const id of ["queue", "job", "learning", "system", "settings"]) byId(id).hidden = id !== section;
  // A job is part of the Queue section.
  const current = section === "job" ? "queue" : section;
  for (const item of document.querySelectorAll("[data-section]")) {
    if (item.dataset.section === current) item.setAttribute("aria-current", "page");
    else item.removeAttribute("aria-current");
  }
  if (section !== "job") document.title = `${capitalized(section)} | Agent Queue`;
  render();
}

// Focus follows the operator to a new view; a page that has only just loaded leaves it alone.
let interacted = false;
for (const type of ["pointerdown", "keydown", "hashchange"]) window.addEventListener(type, () => { interacted = true; }, { capture: true, once: true });
function focusView(node) { if (interacted) node.focus({ preventScroll: true }); }

// The address holds the view, so Back and a reload stay in place.
function go(hash) { if (location.hash === hash) route(); else location.hash = hash; }
// Records where a view already on screen now is, without loading it again.
function moved(hash) { history.pushState(null, "", hash); state.hash = hash; }

function route({ initial = false } = {}) {
  const [, section = "queue", id] = /^#(queue|learning|system|settings|job)(?:\/([^/]*))?$/.exec(location.hash) ?? [];
  // A question asked on one view is never answered from another.
  byId("sheet").close();
  // A learning change in flight keeps the operator on its view until it is answered.
  if (state.section === "learning" && !profiles.leave()) { history.replaceState(null, "", state.hash); return; }
  state.hash = location.hash;
  if (section === "learning") { void profiles.open(/^[0-9a-f]{64}$/.test(id) ? id : null); return; }
  if (section === "job" && id !== undefined) { openJob(/^\d+$/.test(id) ? Number(id) : null); return; }
  const view = section === "job" ? "queue" : section;
  const left = state.job;
  show(view);
  // Queue shows the advice beside the Parallel menu.
  if (view === "queue" || view === "system" || view === "settings") void loadExtras();
  if (initial) return;
  // Coming back from a job, its row takes the focus again.
  const row = view === "queue" && left !== null && document.querySelector(`[data-focus-key="${left}-details"]`);
  if (row) row.focus();
  else {
    focusView(byId(`${view}-title`));
    window.scrollTo(0, 0);
  }
}

// The controls show what the queue reports, never a choice it has not taken.
function syncControls() {
  for (const select of document.querySelectorAll("select.limit")) select.value = String(state.snapshot.queue.limit);
  for (const select of document.querySelectorAll("select.mode")) select.value = state.snapshot.scheduler?.mode ?? "";
}

function remember(snapshot) {
  state.snapshot = snapshot;
  state.lastSuccess = Date.now();
  clearTimeout(state.staleTimer);
  state.staleTimer = setTimeout(render, STALE_MS + 1);
  state.error = "";
  syncControls();
  if (state.confirmation && !eligible(snapshot.jobs.find((job) => job.id === state.confirmation.id), state.confirmation.action)) {
    state.confirmation = null;
    byId("sheet").close();
    announce("That job has changed. The queue has been updated.");
  }
}

function schedule() {
  clearTimeout(state.timer);
  state.timer = null;
  if (!document.hidden && !state.busy) state.timer = setTimeout(refresh, POLL_MS);
}

async function refresh({ manual = false } = {}) {
  if (state.busy || state.readController || document.hidden) return;
  clearTimeout(state.timer);
  const controller = new AbortController();
  const generation = ++state.generation;
  state.readController = controller;
  if (manual) byId("refresh").textContent = "Refreshing…";
  try {
    const snapshot = await request("/api/status", snapshotSchema, { signal: controller.signal });
    if (generation === state.generation) remember(snapshot);
  } catch (error) {
    if (!controller.signal.aborted && generation === state.generation) state.error = `Can't reach your queue. ${errorMessage(error)}${state.snapshot ? " Showing the last received data." : ""}`;
  } finally {
    if (generation === state.generation) {
      state.readController = null;
      if (manual) byId("refresh").textContent = "Refresh";
      render();
      schedule();
    }
  }
}

/** Runs one change between two status reads, so it is checked against and shown as current data. */
async function mutate(send, message, check) {
  if (actionsDisabled()) return false;
  // Reserve the action before any await. Polls never discard or compete with a click.
  state.busy = true;
  clearTimeout(state.timer);
  state.readController?.abort();
  state.readController = null;
  state.generation += 1;
  byId("refresh").textContent = "Refresh";
  render();
  try {
    remember(await request("/api/status", snapshotSchema));
    check?.(state.snapshot);
    await send();
    remember(await request("/api/status", snapshotSchema));
    announce(message);
    return true;
  } catch (error) {
    if (state.snapshot) syncControls();
    state.error = errorMessage(error);
    return false;
  } finally {
    state.busy = false;
    render();
    schedule();
  }
}

const jobMessages = { start: "was requested to start now", cancel: "was cancelled", next: "was moved to the front of its lane", last: "was moved to the end of its lane" };
function jobAction(id, action) {
  return mutate(() => post(`/api/jobs/${id}/${action}`, {}), `Job #${id} ${jobMessages[action]}.`, (snapshot) => {
    if (!eligible(snapshot.jobs.find((job) => job.id === id), action)) throw new Error("That job has changed. Check its current state before trying again.");
  });
}

async function confirmJob(id, action) {
  const job = state.snapshot?.jobs.find((item) => item.id === id);
  if (actionsDisabled() || !eligible(job, action)) return;
  const start = action === "start";
  const copy = start ? "This bypasses the parallel limit and adaptive resource checks and may increase CPU and memory pressure. Other queued jobs keep their order."
    : job.kind === "lease" ? "This ends the lease or its request. No process is stopped."
      : running(job) ? "This stops the running command and its managed child processes. Work already written to disk remains."
        : "This removes the waiting command before it starts.";
  state.confirmation = { id, action };
  const accepted = await confirmSheet({ title: start ? "Start this job now?" : "Cancel this job?", copy,
    body: [el("p", { class: "sheet-subject", text: jobName(job) }), el("p", { class: "secondary", text: `Job #${id} · ${statusWord(job)}` })],
    action: start ? "Start now" : "Cancel job", cancel: start ? "Keep waiting" : "Keep job", destructive: !start });
  state.confirmation = null;
  if (accepted) void jobAction(id, action);
}

function actionButton(text, job, action) {
  const run = () => action === "start" || action === "cancel" ? void confirmJob(job.id, action) : void jobAction(job.id, action);
  const result = button(text, run, { class: action === "cancel" ? "destructive" : "" });
  result.dataset.focusKey = `${job.id}-${action}`;
  result.setAttribute("aria-label", `${text}: ${jobName(job)}, job ${job.id}`);
  result.disabled = actionsDisabled();
  return result;
}

function elapsedText(node) {
  const elapsed = Math.max(0, (Date.now() - Number(node.dataset.start)) / 1000);
  const expected = node.dataset.expected ? Number(node.dataset.expected) : null;
  const over = expected !== null && elapsed > expected;
  const text = over ? `${durationText(elapsed)}, over ~${durationText(expected)}` : `${durationText(elapsed)}${expected === null ? "" : ` of ~${durationText(expected)}`}`;
  // Unchanged text is not rewritten, so a quiet queue leaves the page alone.
  if (node.textContent !== text) node.textContent = text;
  node.classList.toggle("orange", over);
}

// Running: elapsed time and memory against the prediction. Waiting: why it waits.
// Finished: the outcome, how long it ran and when it finished.
function detailLine(job) {
  const word = el("span", { class: statusTone(job), text: statusWord(job) });
  const prediction = job.resources?.prediction;
  // Under Running, beside its green mark, a running job need not say Running again; screen readers still hear it.
  const parts = [statusWord(job) === "Running" ? el("span", { class: "visually-hidden", text: "Running, " }) : word];
  if (running(job)) {
    if (job.startedAt) {
      const elapsed = el("span", { "data-start": String(Date.parse(job.startedAt)), "data-expected": prediction?.durationSeconds?.toString() });
      elapsedText(elapsed);
      parts.push(elapsed);
    }
    const observed = job.resources?.observed;
    if (observed) parts.push(`${bytes(observed.memoryBytes)}${prediction ? ` of est. ${bytes(prediction.memoryBytes)}` : ""}`);
  } else if (waiting(job)) {
    const reason = job.resources?.decision?.reason || distinctPhase(job) || "Waiting for a free slot";
    if (reason.toLowerCase().startsWith("waiting ")) parts.splice(0, 1, el("span", {}, word, ` ${reason.slice(8)}`));
    else parts.push(reason);
    if (prediction) parts.push(`est. ${bytes(prediction.memoryBytes)}`);
  } else {
    if (job.startedAt && job.finishedAt) parts.push(`ran ${durationText(Math.max(0, (Date.parse(job.finishedAt) - Date.parse(job.startedAt)) / 1000))}`);
    if (job.finishedAt) {
      const finished = new Date(job.finishedAt);
      parts.push(`finished ${finished.toDateString() === new Date().toDateString() ? timeFormat.format(finished) : dateTime(finished)}`);
    }
  }
  const separated = parts.flatMap((part, index) => index ? [" · ", part] : [part]);
  if (parts[0].className === "visually-hidden") separated.splice(1, 1);
  return el("p", { class: "row-detail" }, ...separated);
}

function renderJob(job) {
  const positioned = waiting(job) && job.queuePosition;
  const lead = el("span", { class: `lead ${statusTone(job)}` }, ...positioned
    ? [el("span", { class: "visually-hidden", text: "Position " }), String(job.queuePosition)]
    : [el("span", { "aria-hidden": "true", text: job.state === "paused" ? "❚❚" : running(job) ? "▶" : waiting(job) ? "◷" : failed(job) ? "!" : statusWord(job) === "Succeeded" || statusWord(job) === "Released" ? "✓" : "✕" })]);
  const openButton = button(jobName(job), () => go(`#job/${job.id}`), { class: "row-open" });
  openButton.dataset.focusKey = `${job.id}-details`;
  const learning = job.resources?.learning;
  // "other" says nothing, and a label such as "Browser tests" already names its operation.
  const operation = learning?.operation !== "other" && !learning?.label.toLowerCase().includes(learning?.operation?.replaceAll("-", " ")) && learning?.operation;
  const tags = [learning && chip(learning.label, true), ...[operation, ...(learning?.features ?? []), job.project, job.branch, job.lane !== "default" && job.lane, job.kind === "lease" && "Lease"].filter(Boolean).map((tag) => chip(tag))].filter(Boolean);
  const actions = [];
  if (running(job) && job.canCancel) actions.push(actionButton("Cancel", job, "cancel"));
  if (waiting(job)) {
    if (job.canReorder && !atLaneEnd(job, state.snapshot?.jobs ?? [], "next")) actions.push(actionButton("Run next", job, "next"));
    if (job.canStart) actions.push(actionButton("Start now", job, "start"));
    if (job.canCancel) actions.push(actionButton("Cancel", job, "cancel"));
  }
  return el("li", { class: "row" }, lead,
    el("div", { class: "row-main" }, el("h4", {}, openButton), detailLine(job), tags.length > 0 && el("p", { class: "tags" }, ...tags)),
    actions.length > 0 && el("div", { class: "row-actions" }, ...actions));
}

function renderList(name, jobs, empty, more) {
  byId(`${name}-count`).textContent = String(jobs.length);
  byId(`${name}-jobs`).replaceChildren(...(jobs.length ? jobs.map(renderJob) : [el("li", {}, empty)]), ...(more ? [el("li", { class: "more" }, more)] : []));
}

function renderLists(jobs, paused) {
  const active = jobs.filter(running);
  const queued = jobs.filter(waiting).sort((a, b) => (a.queuePosition ?? Number.MAX_SAFE_INTEGER) - (b.queuePosition ?? Number.MAX_SAFE_INTEGER) || a.id - b.id);
  const finished = jobs.filter((job) => !waiting(job) && !running(job)).sort((a, b) => (Date.parse(b.finishedAt ?? "") || 0) - (Date.parse(a.finishedAt ?? "") || 0) || b.id - a.id);
  renderList("running", active, emptyState(paused ? "Queue paused" : "Nothing running",
    paused ? "Resume the queue to start waiting jobs." : queued.length ? "Waiting jobs start when the queue has room." : "Agents add heavy commands by running them through the queue:",
    !paused && !queued.length && el("code", { text: "agent-heavy run -- <command>" })));
  const folded = queued.length > WAITING_PREVIEW;
  const more = folded && button(state.allWaiting ? "Show fewer" : moreWaitingText(queued.length - WAITING_PREVIEW), () => {
    state.allWaiting = !state.allWaiting;
    state.listKey = "";
    render();
  }, { class: "link" });
  if (more) more.dataset.focusKey = "waiting-more";
  renderList("waiting", folded && !state.allWaiting ? queued.slice(0, WAITING_PREVIEW) : queued, emptyState("Nothing waiting", "Jobs wait here while the queue is full or paused."), more);
  byId("waiting-count").textContent = String(queued.length);
  renderList("finished", finished, emptyState("Nothing finished yet", "Jobs appear here with their outcome once they end."));
}

function drainText(queue) {
  if (queue.drainError) return queue.drainError;
  const until = new Date(queue.drainUntil);
  const tomorrow = new Date();
  tomorrow.setDate(tomorrow.getDate() + 1);
  const when = Number.isNaN(until.getTime()) ? queue.drainUntil
    : until.toDateString() === new Date().toDateString() ? timeFormat.format(until)
      : until.toDateString() === tomorrow.toDateString() ? `tomorrow ${timeFormat.format(until)}` : dateTime(until);
  return `Draining until ${when}. New jobs are not accepted; queued and running jobs are unaffected.`;
}

function renderBanners(queue) {
  const banner = (text, label, path, message) => {
    const act = label && button(label, () => void mutate(() => post(path, {}), message), { disabled: actionsDisabled() });
    if (act) act.dataset.focusKey = path;
    return el("div", { class: "notice warning banner" }, el("p", { text }), act);
  };
  byId("banners").replaceChildren(...[
    queue.status === "paused" && banner(pausedBanner(queue), "Resume queue", "/api/resume", "Queue resumed."),
    (queue.drainUntil || queue.drainError) && banner(drainText(queue), queue.drainError ? "Remove drain" : "Stop draining", "/api/undrain", "Drain removed. New jobs are accepted."),
    queue.legacyOccupied && banner("The shared job slot has no valid owner record, so jobs cannot start. Inspect it before clearing anything."),
  ].filter(Boolean));
}

function renderPill(queue, scheduler, jobs) {
  // Running needs no word: the green dot and "3 running" say it.
  const [word, tone] = stale() ? ["Unavailable", "red"] : queue.drainError ? ["Drain needs attention", "red"]
    : queue.status === "paused" ? ["Paused", "orange"] : queue.drainUntil ? ["Draining", "orange"] : queue.running > 0 ? ["", "green"] : ["Idle", ""];
  const notes = stale() ? [] : [scheduler?.floorOverHeadroom && "Over headroom", scheduler?.mode === "adaptive" && scheduler.brake?.engaged && "Swap brake"].filter(Boolean);
  byId("status-pill").replaceChildren(el("span", { class: `pill-word ${tone}`, text: word }),
    ...(queue && !state.error ? [el("span", { class: "secondary", text: `${activeText(jobs)} · ${jobs.filter(waiting).length} waiting` })] : []),
    // One link to System, which explains both.
    ...(notes.length ? [el("a", { class: "orange pill-notes", href: "#system", text: `${notes.join(" · ")} ›`, "aria-label": `${notes.join(", ")}: open System` })] : []));
}

const pressureWords = { normal: ["Pressure normal", "green"], warning: ["Pressure high", "orange"], critical: ["Pressure critical", "red"] };

// A bar is decoration: the text beside it says the same numbers. The mark sits where the kept-free share starts.
function bar(headroom, ...segments) {
  const track = el("span", { class: "bar", "aria-hidden": "true" });
  for (const [kind, fraction] of segments) {
    const part = el("span", { class: kind });
    part.style.width = `${Math.min(Math.max(fraction, 0), 1) * 100}%`;
    track.append(part);
  }
  if (headroom !== undefined) {
    const mark = el("span", { class: "headroom-mark" });
    mark.style.left = `${(1 - Math.min(headroom.share, 1)) * 100}%`;
    track.append(mark);
  }
  return track;
}

function renderHostMeters(scheduler) {
  const host = scheduler?.host;
  if (!host) {
    byId("host-meters").textContent = scheduler ? "Host measurements unavailable." : "Resource monitoring unavailable. Update the queue controller to enable scheduling controls.";
    return;
  }
  const [pressure, tone] = pressureWords[host.memoryPressure];
  byId("host-meters").replaceChildren(
    el("span", {}, "Memory ", bar(undefined, [`fill ${tone}`, 1 - host.availableMemoryBytes / host.totalMemoryBytes]), ` ${bytes(host.availableMemoryBytes)} free`, host.memoryPressure !== "normal" && el("span", { class: tone, text: ` · ${pressure.toLowerCase()}` })),
    el("span", {}, "CPU ", bar(undefined, ["fill", host.cpuBusyCores / host.cpuCores]), ` ${cpuLoad(host.cpuBusyCores, host.cpuCores)}`),
    ...(scheduler.hogs?.length ? [el("span", { class: "hog", text: topAppText(scheduler.hogs[0]) })] : []));
}

function capacity(title, stateWords, headroom, queueShare, otherShare, legend) {
  return el("div", { class: "meter" },
    el("p", {}, el("strong", { text: title }), " ", stateWords && el("span", { class: stateWords[1], text: stateWords[0] }),
      headroom !== undefined && el("span", { class: "secondary meter-headroom", text: headroom.label })),
    bar(headroom, ["queue", queueShare], ["other", Math.min(otherShare, 1 - queueShare)]),
    el("p", { class: "secondary", text: legend }));
}

function resourcesCard(scheduler, jobs) {
  const host = scheduler.host;
  const content = [];
  if (host) {
    const observed = jobs.filter(running).map((job) => job.resources?.observed).filter(Boolean);
    const queueMemory = observed.reduce((sum, sample) => sum + sample.memoryBytes, 0);
    const otherMemory = Math.max(host.totalMemoryBytes - host.availableMemoryBytes - queueMemory, 0);
    const queueCPU = observed.reduce((sum, sample) => sum + sample.cpuCores, 0);
    const otherCPU = Math.max(host.cpuBusyCores - queueCPU, 0);
    content.push(
      capacity("Memory", pressureWords[host.memoryPressure], state.settings ? { label: memoryHeadroomLabel(state.settings["headroom.memory"], host.totalMemoryBytes),
        share: memoryHeadroomShare(state.settings["headroom.memory"], host.totalMemoryBytes) } : undefined, queueMemory / host.totalMemoryBytes, otherMemory / host.totalMemoryBytes,
        `Queue jobs ${bytes(queueMemory)} · other apps ${bytes(otherMemory)} · ${bytes(host.availableMemoryBytes)} free of ${bytes(host.totalMemoryBytes)}`),
      capacity("CPU", null, state.settings ? { label: `Headroom ${state.settings["headroom.cpu"]}%`, share: state.settings["headroom.cpu"] / 100 } : undefined, queueCPU / host.cpuCores, otherCPU / host.cpuCores,
        `Queue jobs ${cores(queueCPU)} · other apps ${cores(otherCPU)} · ${host.cpuCores} cores`));
    const brake = !scheduler.brake ? ["Unknown", "The resource controller has not reported the swap brake.", "secondary"]
      : scheduler.mode === "fixed" ? ["Off in Fixed", "The swap brake only holds back the extra jobs Adaptive adds.", "secondary"]
        : scheduler.brake.engaged ? ["Holding extra jobs", scheduler.brake.reason, "orange"] : ["Not needed", "The Mac is not swapping, so Adaptive may add jobs.", "green"];
    content.push(el("p", {}, el("strong", { text: "Swap brake" }), " ", el("strong", { class: brake[2], text: brake[0] }), ` ${brake[1]}`),
      el("p", { class: "secondary", text: `Swap ${bytes(host.swapUsedBytes)} used · disk ${bytes(host.diskFreeBytes)} free${host.complete === false ? " · collecting rates" : ""}` }));
  } else content.push(el("p", { class: "secondary", text: "Host measurements unavailable." }));
  // Labelled, so the controller's word on this moment is not read as the 7-day advice.
  // Only while the controller is unavailable or still collecting: otherwise the brake and the notice say it.
  if (scheduler.reason && !scheduler.available) content.push(el("p", {}, el("strong", { text: "Scheduler now" }), " ", el("span", { class: scheduler.available ? "secondary" : "orange", text: scheduler.reason })));
  return card("Resources", `${capitalized(scheduler.mode)} · Resource monitoring ${scheduler.available ? "active" : "unavailable"}`, ...content);
}

const hogCategories = { containers: "Containers", simulators: "Simulators", agents: "Agents", browsers: "Browsers", ides: "Editors", queue: "Queue jobs", other: "App" };
function hogsCard(hogs) {
  return card("Using the most", "Listed while the Mac is short of memory or CPU", hogs?.length
    ? el("ul", { class: "plain", role: "list" }, ...hogs.map((hog) => el("li", {},
      el("p", {}, el("strong", { text: hog.name }), " ", chip(hogCategories[hog.category])),
      el("p", { class: "secondary", text: `${bytes(hog.memoryBytes)} · ${cores(hog.cpuCores)} · ${hog.processes} ${hog.processes === 1 ? "process" : "processes"}` }),
      hog.suggestion && el("p", { class: "secondary", text: hog.suggestion }))))
    : emptyState(hogs ? "No single app stands out" : "Nothing to point at", hogs ? "The Mac is short, but no one app is large enough to name." : "The Mac has room, so no app is named."));
}

function adviceCard() {
  const advice = state.advice;
  if (!advice) return card("Queue advice", "From the last 7 days at the current limit", el("p", { class: "secondary", text: state.extrasLoading ? "Reading the advice…" : "No advice yet. Use Refresh to read it." }));
  const signals = advice.signals;
  return card("Queue advice", "From the last 7 days at the current limit",
    el("p", {}, el("strong", { class: advice.action === "keep" ? "green" : "orange", text: capitalized(advice.action) }), ` ${advice.reason}`),
    el("p", { class: "secondary", text: `${signals.finishedJobs} finished jobs · at the limit ${Math.round(signals.fullShare * 100)}% of the time · ${durationText(signals.waitSeconds)} waiting · ${plural(signals.kills, "kill")}` }),
    advice.otherAppsPressure && el("p", { class: "secondary", text: "The pressure came from other apps, not the queue. The apps using the most are below while the Mac is short." }),
    el("p", { class: "secondary" }, "Advice only; nothing changes by itself.", " ", el("a", { href: "#settings", text: "Change the limit in Settings" })));
}

function renderSystem() {
  const scheduler = state.snapshot?.scheduler;
  const over = overHeadroomText(state.snapshot, state.settings);
  byId("system-error").textContent = state.extrasError;
  byId("system-error").hidden = !state.extrasError;
  byId("system-content").replaceChildren(...(scheduler ? [
    resourcesCard(scheduler, state.snapshot.jobs),
    ...(over ? [el("div", { class: "notice warning" }, el("p", { text: over }), el("a", { href: "#settings", text: "Lower the limit or the headroom in Settings" }))] : []),
    hogsCard(scheduler.hogs),
    adviceCard(),
  ] : [emptyState("Resource monitoring unavailable", state.snapshot ? "Update the queue controller to enable resource monitoring." : "The queue cannot be read right now.")]));
}

function renderSettings(disabled) {
  byId("settings-error").textContent = state.extrasError;
  byId("settings-error").hidden = !state.extrasError;
  for (const key of ["memory", "cpu"]) {
    const input = byId(`headroom-${key}`);
    input.disabled = disabled || !state.settings;
    if (state.settings && !state.headroomDirty) input.value = String(state.settings[`headroom.${key}`]);
  }
  byId("headroom-save").disabled = disabled || !state.settings;
  const over = overHeadroomText(state.snapshot, state.settings);
  byId("settings-over").hidden = !over;
  byId("settings-over").textContent = over;
}

async function loadExtras() {
  const generation = ++state.extrasGeneration;
  state.extrasLoading = true;
  state.extrasError = "";
  render();
  const [settings, advice] = await Promise.allSettled([request("/api/settings", settingsSchema), request("/api/advice", adviceSchema)]);
  if (generation !== state.extrasGeneration) return;
  state.extrasLoading = false;
  state.settings = settings.status === "fulfilled" ? settings.value : null;
  state.advice = advice.status === "fulfilled" ? advice.value : null;
  state.extrasError = [settings.status === "rejected" && `Could not read the headroom. ${errorMessage(settings.reason)}`,
    advice.status === "rejected" && `Could not read the queue advice. ${errorMessage(advice.reason)}`].filter(Boolean).join(" ");
  render();
}

async function saveHeadroom() {
  const changes = [];
  for (const [key, name] of [["memory", "Memory"], ["cpu", "CPU"]]) {
    const input = byId(`headroom-${key}`);
    const invalid = !input.checkValidity();
    input.setAttribute("aria-invalid", String(invalid));
    if (invalid) {
      byId("headroom-error").textContent = `${name} headroom is a whole percent from 5 to 50.`;
      byId("headroom-error").hidden = false;
      input.focus();
      return;
    }
    if (input.valueAsNumber !== state.settings[`headroom.${key}`]) changes.push({ key: `headroom.${key}`, percent: input.valueAsNumber });
  }
  byId("headroom-error").hidden = true;
  if (!changes.length) return;
  const saved = await mutate(async () => { for (const change of changes) await post("/api/settings", change); }, "Headroom saved. The next admission decision uses it.");
  // The typed values stay in place until the saved ones are read back, and a refused one stays to be corrected.
  await loadExtras();
  if (saved) state.headroomDirty = false;
}

function render() {
  const disabled = actionsDisabled();
  const scheduler = state.snapshot?.scheduler;
  // Response timestamps change on every poll. Only rendered data and interaction
  // state should invalidate the view, preserving focus, selection and scroll.
  const content = scheduler && { ...scheduler, updatedAt: null, host: scheduler.host && { ...scheduler.host, sampledAt: 0 } };
  const renderKey = JSON.stringify({ queue: state.snapshot?.queue, jobs: state.snapshot?.jobs, scheduler: content, disabled, error: state.error,
    busy: state.busy, stale: stale(), section: state.section, settings: state.settings, advice: state.advice, extrasError: state.extrasError, loading: state.extrasLoading, allWaiting: state.allWaiting });
  if (renderKey === state.renderKey) return;
  state.renderKey = renderKey;
  byId("error").hidden = !state.error;
  byId("error").textContent = state.error;
  byId("refresh").disabled = state.busy;
  byId("drain").disabled = disabled;
  for (const select of document.querySelectorAll("select.limit")) select.disabled = disabled;
  for (const select of document.querySelectorAll("select.mode")) select.disabled = disabled || !scheduler;
  for (const control of document.querySelectorAll(".mode-control")) control.hidden = Boolean(state.snapshot) && !scheduler;
  byId("connection").className = `connection ${stale() ? "stale" : "live"}`;
  byId("connection-text").textContent = state.busy ? "Updating queue…" : !state.snapshot ? state.error ? "Disconnected" : "Connecting to your Mac…" : stale() ? `Offline · Last updated ${dateTime(state.lastSuccess)}` : "Connected · Updates every 5 seconds";
  if (state.confirmation) byId("sheet-confirm").disabled = disabled;
  if (!state.snapshot) return;
  const { queue, jobs } = state.snapshot;
  renderPill(queue, scheduler, jobs);
  renderHostMeters(scheduler);
  const hint = adviceHint(state.advice, queue.limit);
  byId("advice-hint").hidden = !hint;
  byId("advice-hint").textContent = hint;
  byId("advice-hint").title = hint ? state.advice.reason : "";
  const listKey = JSON.stringify({ jobs, disabled, status: queue.status, drain: [queue.drainUntil, queue.drainError], legacy: queue.legacyOccupied });
  if (listKey !== state.listKey) {
    const focused = document.activeElement?.dataset.focusKey;
    state.listKey = listKey;
    renderBanners(queue);
    renderLists(jobs, queue.status === "paused");
    if (focused) Array.from(document.querySelectorAll("[data-focus-key]")).find((node) => node.dataset.focusKey === focused && !node.disabled)?.focus({ preventScroll: true });
  }
  if (state.section === "job") renderJobDetail(disabled);
  else if (state.section === "system") renderSystem();
  else if (state.section === "settings") renderSettings(disabled);
}

function openJob(id) {
  // A log still loading for another job must not block this one's.
  state.logController?.abort();
  state.logController = null;
  byId("refresh-log").disabled = false;
  show("job");
  state.job = id;
  state.jobKey = "";
  state.renderKey = "";
  // A null job is an address that names none: there is nothing to act on or read.
  for (const node of document.querySelectorAll("#job .section-header, #log-output")) node.hidden = id === null;
  if (id === null) {
    byId("job-title").textContent = "Job not found";
    byId("job-status").textContent = "This address does not name a job.";
    for (const name of ["actions", "facts", "learning"]) byId(`job-${name}`).replaceChildren();
    byId("log-error").hidden = true;
    document.title = "Job not found | Agent Queue";
  }
  render();
  focusView(byId("job-title"));
  window.scrollTo(0, 0);
  void refreshLog();
}

function renderJobDetail(disabled) {
  if (state.job === null) return;
  const job = state.snapshot.jobs.find((item) => item.id === state.job);
  const jobKey = JSON.stringify({ id: state.job, job, disabled });
  if (jobKey === state.jobKey) return;
  state.jobKey = jobKey;
  const learning = job?.resources?.learning;
  byId("job-learning").replaceChildren(...(learning ? [
    button(`Open learned workload: ${learning.label}`, () => go(`#learning/${learning.id}`)),
    el("p", { class: "secondary", text: learning.reason })] : []));
  if (!job) {
    byId("job-title").textContent = `Job #${state.job}`;
    byId("job-status").textContent = "This job is no longer in the recent queue.";
    byId("job-actions").replaceChildren();
    byId("job-facts").replaceChildren();
    return;
  }
  byId("job-title").textContent = jobName(job);
  byId("job-status").replaceChildren(`Job #${job.id} · `, el("span", { class: statusTone(job), text: statusWord(job) }));
  document.title = `${jobName(job)} | Agent Queue`;
  const actions = [["Run next", "next"], ["Move to end", "last"], ["Start now", "start"], ["Cancel", "cancel"]]
    .filter(([, action]) => eligible(job, action) && !atLaneEnd(job, state.snapshot?.jobs ?? [], action))
    .map(([text, action]) => actionButton(text, job, action));
  byId("job-actions").replaceChildren(...actions);
  const when = (value) => value ? dateTime(value) : null;
  const resources = job.resources;
  const observed = resources?.observed;
  // A waiting job's phase is usually its admission reason, which is listed as such below.
  const phase = distinctPhase(job);
  const repeated = phase.toLowerCase() === resources?.decision?.reason.toLowerCase();
  const rows = [["Project", job.project || "Not provided"], ["Branch", job.branch || "Not provided"], ["Directory", job.directory || "Not provided"], ["Executable", job.executable || "Not provided"],
    ["Phase", repeated ? "" : phase], ["Submitted", when(job.submittedAt)], ["Started", when(job.startedAt)], ["Finished", when(job.finishedAt)],
    ...(resources ? [["Prediction", predictionText(resources.prediction)],
      ["Expected duration", resources.prediction.durationSeconds === null ? null : durationText(resources.prediction.durationSeconds)],
      ["Measured usage", observed ? observedText(observed) : "No measurements available."],
      ["CPU cost", observed ? `${observed.cpuSeconds.toFixed(1)} CPU-seconds over ${durationText(observed.durationSeconds)} (${observed.samples} samples)` : null],
      ["Admission", resources.decision?.reason]] : [["Resources", "No measurements or predictions available."]])];
  byId("job-facts").replaceChildren(...facts(rows.filter(([, value]) => value)).children);
}

async function refreshLog() {
  const id = state.job;
  if (id === null || state.logController) return;
  const controller = new AbortController();
  state.logController = controller;
  byId("refresh-log").disabled = true;
  byId("log-error").hidden = true;
  if (state.logJob !== id) byId("log-output").textContent = "Loading output…";
  try {
    const log = await request(`/api/jobs/${id}/log`, logSchema, { signal: controller.signal });
    if (state.job !== id) return;
    const output = log.output || "No output yet.";
    if (byId("log-output").textContent !== output) byId("log-output").textContent = output;
    state.logJob = id;
    byId("log-size").textContent = log.truncated ? "Latest 64 KB · Older output omitted" : "Latest output · Up to 64 KB";
  } catch (error) {
    if (!controller.signal.aborted && state.job === id) {
      byId("log-error").textContent = errorMessage(error);
      byId("log-error").hidden = false;
      if (state.logJob !== id) byId("log-output").textContent = "Output could not be loaded.";
    }
  } finally {
    if (state.logController === controller) {
      state.logController = null;
      byId("refresh-log").disabled = false;
    }
  }
}

// The skip link moves focus without changing the address, which names the view.
document.querySelector(".skip-link").addEventListener("click", (event) => { event.preventDefault(); byId("content").focus(); });
window.addEventListener("hashchange", () => route());
byId("refresh").addEventListener("click", () => {
  void refresh({ manual: true });
  if (state.section === "learning") profiles.refresh();
  else if (state.section === "queue" || state.section === "system" || state.section === "settings") { state.headroomDirty = false; void loadExtras(); }
  else if (state.section === "job") void refreshLog();
});
for (const select of document.querySelectorAll("select.limit")) {
  select.replaceChildren(...[1, 2, 3, 4, 5, 6, 7, 8].map((value) => el("option", { value: String(value), text: String(value) })));
  // The choice is taken now: the status read before sending puts the control back to the current value.
  select.addEventListener("change", () => {
    const limit = Number(select.value);
    void mutate(() => post("/api/limit", { limit }), `Parallel limit set to ${limit}.`);
  });
}
for (const select of document.querySelectorAll("select.mode")) {
  select.addEventListener("change", () => {
    const mode = select.value;
    void mutate(() => post("/api/scheduling", { mode }), `Scheduling set to ${capitalized(mode)}.`);
  });
}
byId("drain").addEventListener("change", (event) => {
  const minutes = Number(event.target.value);
  const label = event.target.selectedOptions[0].textContent;
  event.target.value = "";
  if (minutes) void mutate(() => post("/api/drain", { minutes }), `Draining for ${label}.`);
});
byId("headroom-form").addEventListener("input", () => { state.headroomDirty = true; byId("headroom-error").hidden = true; });
byId("headroom-form").addEventListener("submit", (event) => { event.preventDefault(); if (state.settings) void saveHeadroom(); });
byId("back").addEventListener("click", () => go("#queue"));
byId("refresh-log").addEventListener("click", () => void refreshLog());
setInterval(() => { if (!document.hidden) for (const node of document.querySelectorAll("[data-start]")) elapsedText(node); }, 1000);
document.addEventListener("visibilitychange", () => {
  clearTimeout(state.timer);
  if (document.hidden) {
    state.readController?.abort();
    state.readController = null;
    state.generation += 1;
    byId("refresh").textContent = "Refresh";
  } else { render(); void refresh(); }
});
route({ initial: true });
void refresh();
