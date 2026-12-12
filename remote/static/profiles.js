import { profileCatalogSchema, profileDetailSchema, profileHierarchySchema } from "./schema.mjs";
import { byId, el, button, bytes, cores, memoryMinimum, cpuMinimum, plural, capitalized, dateTime, durationText, chip, featureChip, card, emptyState, facts, confirmSheet } from "./ui.js";

const gib = 1073741824;
const PAGE = 100;
const toolNames = { javascript: "JavaScript", gmake: "GNU make" };
const when = (value) => value === null ? "No runs yet" : dateTime(value * 1000);
const jobFamilies = (count) => count === 1 ? "1 job family" : `${count} job families`;
const hasRuns = (stats) => stats.successCount + stats.incompleteCount > 0;

// The Mac app's line about whether the resource controller has these corrections.
function controllerMessage({ controllerAppliedRevision: applied, controllerStatus: status, revision }) {
  if (applied !== null && applied >= revision) return "Controller has applied these corrections.";
  if (status && status !== "applied") return `Controller: ${status}. Corrections take effect on its next fresh pass. Active jobs continue.`;
  return "Waiting for the controller to apply these corrections. Active jobs continue.";
}
const message = (error) => error instanceof Error ? error.message : "The learning request could not be completed.";

function confidenceWord(value = "unknown") {
  return el("span", { class: value === "high" ? "green" : value === "low" ? "orange" : "secondary", text: `${capitalized(value)} confidence` });
}

// Project, tool and operation, then each parameter that changes the cost.
function tags(profile) {
  const plain = [profile.project, profile.tool && (toolNames[profile.tool] ?? capitalized(profile.tool)), profile.operation && capitalized(profile.operation.replaceAll("-", " "))];
  return el("p", { class: "tags" }, ...plain.filter(Boolean).map((tag) => chip(tag)), ...(profile.significantFeatures ?? []).map((feature) => featureChip(feature, true)));
}

const findingWord = (finding) => finding.pinned === "significant" ? "Pinned as significant" : finding.pinned === "ignored" ? "Ignored" : finding.significant ? "Significant" : "Not significant";
function findingSentence(finding) {
  const difference = finding.differences[0];
  let sentence;
  if (difference) {
    const metric = { memory: "memory", cpu: "CPU", duration: "time" }[difference.metric];
    const amount = (difference.ratio >= 1 ? difference.ratio : 1 / difference.ratio).toLocaleString(undefined, { maximumFractionDigits: 1 });
    sentence = `Runs with it use ${amount}× ${difference.ratio >= 1 ? "more" : "less"} ${metric} than runs without it (${difference.runs} against ${difference.otherRuns} runs).`;
  } else sentence = finding.significant ? "Kept apart by your pin." : "Not enough difference measured to keep it apart.";
  if (finding.pinned === "ignored") sentence += " Ignored by you, so estimates borrow across it.";
  if (finding.pinned === "significant" && difference) sentence += " Pinned by you.";
  return finding.oneWorkload ? `${sentence} Only one workload has it.` : sentence;
}

export function setupProfiles({ request, post, announce, show, queueBusy, navigate, moved, focusView }) {
  const state = { catalog: null, detail: null, selected: null, query: "", offset: 0, busy: false, loading: false, dirty: false,
    generation: 0, memberQuery: "", memberOffset: 0, ungroupedFrom: null };
  // The merge selection holds groups and workloads across pages and filters, all seen at one revision.
  const picked = new Map();
  let pickedRevision = null;

  const fail = (text = "") => { byId("profiles-error").textContent = text; byId("profiles-error").hidden = !text; };
  const blocked = () => state.busy || state.loading || queueBusy();
  const filterSelects = () => ["project", "tool", "confidence"].map((name) => [name, byId(`filter-${name}`)]);
  const filtered = () => Boolean(state.query || byId("filter-significant").checked || filterSelects().some(([, select]) => select.value));

  function controls() {
    const detail = byId("profile-detail");
    for (const control of byId("learning").querySelectorAll("button, input, select")) control.disabled = state.busy || control.dataset.unavailable === "true" || state.loading && detail.contains(control);
    byId("profiles-previous").disabled = state.busy || state.loading || state.offset === 0 || !state.catalog?.total;
    byId("profiles-next").disabled = state.busy || state.loading || !state.catalog || state.offset + state.catalog.profiles.length >= state.catalog.total;
  }

  function renderSelection() {
    const items = Array.from(picked.values());
    byId("selection").hidden = !items.length;
    byId("selection-summary").textContent = items.length ? `${items.length} selected across groups and pages` : "";
    byId("selection-list").replaceChildren(...items.map((item) => el("li", {},
      el("span", { text: `${item.kind === "group" ? "Group" : "Workload"}: ${item.label}` }),
      button("Remove", () => {
        toggle(item, pickedRevision);
        // The button goes with its row, so focus moves to the next one.
        (byId("selection-list").querySelector("button") ?? byId("learning-title")).focus();
      }, { "aria-label": `Remove ${item.label} from the merge selection` }))));
    for (const control of document.querySelectorAll("[data-merge-key]")) markPicked(control);
  }

  function markPicked(control) {
    const text = picked.has(control.dataset.mergeKey) ? "Remove from merge selection" : "Add to merge selection";
    control.textContent = text;
    control.setAttribute("aria-label", `${text}: ${control.dataset.label}`);
  }

  function toggle(item, revision) {
    if (state.busy) return;
    const key = `${item.kind}:${item.id}`;
    if (picked.has(key)) picked.delete(key);
    else {
      if (picked.size >= 32) { fail("Select at most 32 groups or workloads per merge."); return; }
      if (pickedRevision !== null && pickedRevision !== revision) { fail("Learning changed. Clear the selection, reload and review the items again."); return; }
      picked.set(key, item);
      pickedRevision = revision;
    }
    if (!picked.size) pickedRevision = null;
    renderSelection();
  }

  function clearSelection() { picked.clear(); pickedRevision = null; renderSelection(); }

  function mergeToggle(item, revision) {
    const control = button("", () => toggle(item, revision), { "data-merge-key": `${item.kind}:${item.id}`, "data-label": item.label });
    markPicked(control);
    return control;
  }

  function groupRow(profile) {
    const open = button(profile.label, () => navigate(`#learning/${profile.id}`), { class: "row-open" });
    return el("li", { class: "row" },
      el("div", { class: "row-main" }, el("h3", {}, open), el("p", { class: "row-detail" }, confidenceWord(profile.confidence)), tags(profile),
        el("p", { class: "row-detail", text: hasRuns(profile) ? `${plural(profile.successCount, "run")} · ${profile.incompleteCount} incomplete · peak ${bytes(profile.peakMemoryBytes)} · ${cores(profile.peakCpuCores)}` : "No runs yet" })),
      el("div", { class: "row-actions" }, mergeToggle({ kind: "group", id: profile.id, label: profile.label, group: profile.id }, state.catalog.revision)));
  }

  function catalogQuery() {
    const query = new URLSearchParams({ offset: String(state.offset), limit: String(PAGE), query: state.query });
    for (const [name, select] of filterSelects()) if (select.value) query.set(name, select.value);
    if (byId("filter-significant").checked) query.set("significant", "true");
    return query;
  }

  async function loadCatalog() {
    const generation = ++state.generation;
    state.loading = true;
    state.catalog = null;
    byId("profiles-count").textContent = "";
    byId("profiles-list").replaceChildren(el("li", { class: "empty-state", text: "Loading…" }));
    fail(); controls();
    try {
      let data = await request(`/api/profiles?${catalogQuery()}`, profileCatalogSchema);
      if (generation !== state.generation) return;
      if (data.total > 0 && data.offset >= data.total) {
        // A merge shrank the list below this page: show the last page that exists.
        state.offset = Math.floor((data.total - 1) / PAGE) * PAGE;
        data = await request(`/api/profiles?${catalogQuery()}`, profileCatalogSchema);
        if (generation !== state.generation) return;
      }
      state.catalog = data;
      byId("profiles-count").textContent = data.profiles.length ? `${data.offset + 1}–${data.offset + data.profiles.length} of ${plural(data.total, "group")}` : "";
      byId("profiles-list").replaceChildren(...(data.profiles.length ? data.profiles.map(groupRow) : [el("li", {}, filtered()
        ? emptyState("No matching workloads", "Try another search or refresh the list.")
        : emptyState("No learned workloads", "Run jobs with resource monitoring enabled to build a local history."))]));
    } catch (failure) {
      if (generation === state.generation) {
        // Nothing from the failed view stays behind: no placeholder, stale count or Next into another filter.
        byId("profiles-list").replaceChildren();
        fail(`Could not load learned workloads. ${message(failure)}`);
      }
    } finally { if (generation === state.generation) { state.loading = false; controls(); } }
  }

  // The project menu lists the overview's named projects; smaller ones are found by search.
  async function loadProjects() {
    try {
      const data = await request("/api/profiles?hierarchy=true&limit=100", profileHierarchySchema);
      const select = byId("filter-project");
      const chosen = select.value;
      const names = data.projects.filter((row) => !row.collapsed).map((row) => row.project);
      if (chosen && !names.includes(chosen)) names.push(chosen);
      select.replaceChildren(el("option", { value: "", text: "Any project" }), ...names.map((name) => el("option", { value: name, text: name })));
      select.value = chosen;
    } catch (failure) { fail(message(failure)); }
  }

  const memberName = (data, family) => data.members.find((member) => member.family === family)?.label || `Workload ${family.slice(0, 12)}`;

  function memberCard(data) {
    const page = data.memberPage;
    const search = page && (page.total > page.limit || page.query);
    const significant = new Set(data.profile.significantFeatures);
    const rows = data.members.map((member) => {
      const stats = member.measurements;
      const split = data.profile.memberCount > 1 && button("Ungroup workload…", () => void splitOut(member), { "aria-label": `Ungroup workload…: ${member.label}` });
      return el("li", { class: "row" },
        el("div", { class: "row-main" }, el("p", { class: "row-name", text: member.label }), el("p", { class: "row-detail", text: [member.project, member.executable].filter(Boolean).join(" · ") }),
          el("p", { class: "tags" }, ...(member.features ?? []).map((feature) => featureChip(feature, significant.has(feature)))),
          stats && el("p", { class: "row-detail", text: hasRuns(stats) ? `${stats.successCount} successful · ${stats.incompleteCount} incomplete or failed · ${bytes(stats.peakMemoryBytes)} peak · ${cores(stats.peakCpuCores)}` : "No runs yet" })),
        el("div", { class: "row-actions" }, mergeToggle({ kind: "workload", id: member.family, label: member.label, group: data.profile.id }, data.revision), split));
    });
    const result = card("Group members", plural(page?.total ?? data.members.length, "member"),
      search && el("form", { id: "member-search", onsubmit: (event) => { event.preventDefault(); void loadMembers(byId("member-query").value.trim().normalize("NFC"), 0); } },
        el("label", { htmlFor: "member-query", text: "Find a member in this group" }),
        el("div", { class: "search-row" }, el("input", { id: "member-query", type: "search", maxLength: 120, value: page.query, autocomplete: "off" }), el("button", { type: "submit", text: "Search members" }))),
      el("ul", { class: "rows", role: "list" }, ...rows),
      !data.members.length && el("p", { class: "secondary", text: "No members match this search. Try another name or clear the search." }),
      search && el("div", { class: "pager" },
        button("Previous members", () => void loadMembers(page.query, Math.max(0, page.offset - page.limit)), { "data-unavailable": String(page.offset === 0) }),
        el("p", { class: "secondary", text: data.members.length ? `${page.offset + 1}–${page.offset + data.members.length} of ${page.total} members` : "No members on this page" }),
        button("Next members", () => void loadMembers(page.query, page.offset + page.limit), { "data-unavailable": String(page.offset + data.members.length >= page.total) })),
      !page && data.truncated.members && el("p", { class: "secondary", text: "Update the app to search and page through every group member." }));
    result.id = "profile-members";
    return result;
  }

  async function loadMembers(query, offset) {
    if (blocked() || !state.detail) return;
    const generation = ++state.generation;
    const id = state.detail.profile.id, revision = state.detail.revision;
    state.loading = true; fail(); controls();
    try {
      const data = await request(`/api/profiles/${id}?${new URLSearchParams({ membersQuery: query, membersOffset: String(offset) })}`, profileDetailSchema);
      if (generation !== state.generation || state.selected !== id) return;
      if (data.profile.id !== id || data.revision !== revision) throw new Error("This group changed. Reload it to review the latest members; your draft is preserved.");
      if (!data.memberPage || data.memberPage.offset !== offset || data.memberPage.query !== query) throw new Error("The backend did not return the requested member page. Update the app and reload the group.");
      state.detail = data;
      state.memberQuery = query; state.memberOffset = offset;
      // Only the workload list changes, so unsaved corrections stay as typed.
      byId("profile-members").replaceWith(memberCard(data));
      byId("member-query")?.focus();
    } catch (failure) { if (generation === state.generation) fail(message(failure)); }
    finally { if (generation === state.generation) { state.loading = false; controls(); } }
  }

  function correctionsCard(data) {
    const profile = data.profile;
    const memoryText = profile.memoryFloorBytes === null ? "" : String(profile.memoryFloorBytes / gib);
    const cpuText = profile.cpuFloorCores === null ? "" : String(profile.cpuFloorCores);
    const field = (label, id, value, props) => {
      const input = el("input", { id, ...props, value });
      return [input, el("div", { class: "field" }, el("label", { htmlFor: id, text: label }), input)];
    };
    const [name, nameField] = field("Name", "profile-label", profile.label, { required: true, maxLength: 120, autocomplete: "off" });
    const [memory, memoryField] = field("Minimum RAM (GiB)", "profile-memory", memoryText, { type: "number", min: "0", max: String(2 ** 50 / gib), step: "any", inputMode: "decimal", placeholder: "Automatic" });
    const [cpu, cpuField] = field("Minimum CPU (cores)", "profile-cpu", cpuText, { type: "number", min: "0", max: "1024", step: "any", inputMode: "decimal", placeholder: "Automatic" });
    name.addEventListener("input", () => name.setCustomValidity(""));
    const submit = (event) => {
      event.preventDefault();
      const label = name.value.trim();
      if (!label) { name.setCustomValidity("Enter a group name."); name.reportValidity(); return; }
      // An untouched field sends the stored minimum exactly, without a round trip through its text.
      const memoryFloorBytes = memory.value === memoryText ? profile.memoryFloorBytes : memory.value === "" ? null : Math.ceil(Number(memory.value) * gib);
      const cpuFloorCores = cpu.value === cpuText ? profile.cpuFloorCores : cpu.value === "" ? null : Number(cpu.value);
      if (memoryFloorBytes !== null && (!Number.isSafeInteger(memoryFloorBytes) || memoryFloorBytes <= 0 || memoryFloorBytes > 2 ** 50) || cpuFloorCores !== null && (!Number.isFinite(cpuFloorCores) || cpuFloorCores <= 0 || cpuFloorCores > 1024)) {
        fail("Enter positive minimums within the shown limits, or leave them blank for automatic."); return;
      }
      void mutate("edit", { label, memoryFloorBytes, cpuFloorCores }, "Workload corrections saved.");
    };
    return card("Corrections for future jobs", "", el("form", { id: "profile-edit-form", onsubmit: submit, oninput: () => { state.dirty = true; fail(); } },
      nameField, memoryField, cpuField,
      el("p", { class: "secondary", text: "Minimums only raise the learned reservation. Leave a field blank to return it to automatic. Measurements stay unchanged." }),
      el("button", { type: "submit", class: "primary", text: "Save corrections" })));
  }

  function renderDetail(data) {
    state.detail = data;
    state.selected = data.profile.id;
    state.dirty = false;
    const profile = data.profile;
    const prediction = data.prediction;
    const heading = el("h3", { id: "profile-name", class: "detail-name", tabIndex: -1, text: profile.label });
    const group = state.ungroupedFrom;
    const significance = data.significance ?? [];
    byId("profile-detail").replaceChildren(
      el("div", { class: "button-row" }, button("‹ Learning", () => navigate("#learning"), { class: "link" }),
        group && group.id !== profile.id && button(`Back to group: ${group.label}`, () => navigate(`#learning/${group.id}`), { class: "link" })),
      heading,
      el("p", {}, confidenceWord(profile.confidence), ` · ${jobFamilies(profile.memberCount)} · ${plural(profile.variantCount, "variant")}`),
      tags(profile),
      el("p", { class: "secondary", text: "Jobs match a worktree-independent family. Families in this profile share conservative estimates; exact variants keep their own success counts." }),
      el("p", { id: "profiles-controller", class: "secondary", role: "status", text: controllerMessage(data) }),
      card("Group estimate on this Mac", "",
        prediction ? el("p", { text: `${bytes(prediction.memoryBytes)} · ${cores(prediction.cpuCores)}` }) : el("p", { class: "secondary", text: "Unavailable until a current machine identity is known. No estimate has been invented." }),
        prediction && el("p", { class: "secondary", text: `${capitalized(prediction.confidence)} confidence · ${prediction.samples} successful exact-variant runs · ${prediction.source}` }),
        prediction && prediction.durationSeconds !== null && el("p", { class: "secondary", text: `Expected duration ${durationText(prediction.durationSeconds)}` }),
        prediction && el("p", { class: "secondary", text: "What a workload new to this group would borrow. With ten or more other workloads, the highest tenth of their peaks is set aside. Each workload keeps its own measured peaks, and a job can use its exact variant's better-established history." }),
        el("p", { class: "secondary", text: `Operator minimums: RAM ${memoryMinimum(profile.memoryFloorBytes)} · CPU ${cpuMinimum(profile.cpuFloorCores)}` })),
      card("Measured history", "", ...(hasRuns(profile)
        ? [facts([["Successful runs", String(profile.successCount)], ["Incomplete or failed", String(profile.incompleteCount)],
          ["Peak RAM", bytes(profile.peakMemoryBytes)], ["Peak CPU", cores(profile.peakCpuCores)], ["Latest observation", when(profile.lastRunAt)]]),
        el("p", { class: "secondary", text: "Measured peaks span retained machine histories. Incomplete runs can raise reservations, but never count as successful evidence." })]
        : [el("p", { class: "secondary", text: "No runs yet" })])),
      card("Parameters", "", significance.length
        ? el("ul", { class: "plain", role: "list" }, ...significance.map((finding) => el("li", {},
          el("p", {}, featureChip(finding.feature, finding.significant), " ", el("strong", { class: finding.significant && !finding.pinned ? "orange" : "secondary", text: findingWord(finding) })),
          el("p", { class: "secondary", text: findingSentence(finding) }))))
        : el("p", { class: "secondary", text: "No parameter changes the cost yet. One counts once 8 runs with it and 8 without differ by half again or more." })),
      memberCard(data),
      correctionsCard(data),
      el("details", { class: "card" }, el("summary", { text: `Variants (${data.variants.length})` }),
        ...data.variants.map((variant) => el("p", { class: "secondary", text: `${memberName(data, variant.family)} · ${variant.successCount} successful · ${variant.incompleteCount} incomplete · ${bytes(variant.peakMemoryBytes)} · ${cores(variant.peakCpuCores)}` })),
        data.truncated.variants && el("p", { class: "secondary", text: "Showing a bounded selection of retained variants." })),
      el("details", { class: "card" }, el("summary", { text: `Recent measured runs (${data.runs.length})` }),
        ...data.runs.map((run) => el("p", { class: "secondary", text: `${memberName(data, run.family)} · ${when(run.sampledAt)} · ${run.success ? "Successful" : "Incomplete or failed"} · ${bytes(run.memoryBytes)} · ${cores(run.cpuCores)} · ${durationText(run.durationSeconds)}` })),
        !data.runs.length && el("p", { class: "secondary", text: "No retained measurements." }),
        data.truncated.runs && el("p", { class: "secondary", text: "Showing a bounded selection of retained runs." })),
      el("div", { class: "button-row" }, button("Reset measurements…", () => void reset(), { class: "destructive" }), button("Reload selected", () => void reload())));
    controls();
  }

  async function loadDetail(id) {
    const generation = ++state.generation;
    state.loading = true; fail(); controls();
    try {
      const query = new URLSearchParams();
      if (state.memberQuery) query.set("membersQuery", state.memberQuery);
      if (state.memberOffset) query.set("membersOffset", String(state.memberOffset));
      const data = await request(`/api/profiles/${id}${query.size ? `?${query}` : ""}`, profileDetailSchema);
      if (generation !== state.generation) return;
      renderDetail(data);
      focusView(byId("profile-name"));
    } catch (failure) {
      if (generation !== state.generation) return;
      fail(`Could not load this workload. ${message(failure)}`);
      if (state.detail?.profile.id !== id) byId("profile-detail").replaceChildren(button("‹ Learning", () => navigate("#learning"), { class: "link" }), emptyState("Workload unavailable", "Reload the selected workload to try again."));
    } finally { if (generation === state.generation) { state.loading = false; controls(); } }
  }

  // Changes are refused while a draft is unsaved, so none of them silently discards it.
  function draftBlocks(text = "Save your correction draft first.") {
    if (state.dirty) fail(text);
    return state.dirty;
  }

  async function mutate(action, payload, done, id = state.detail?.profile.id, revision = state.detail?.revision) {
    if (blocked()) return;
    state.busy = true; fail(); controls();
    try {
      const data = await post(`/api/profiles/${id}/${action}`, { revision, ...payload }, profileDetailSchema);
      if (action === "combine" && data.profile.id !== id) throw new Error("The server returned another group. Refresh to check the result before retrying.");
      state.ungroupedFrom = action === "split" ? { id, label: state.detail.profile.label } : null;
      state.memberQuery = ""; state.memberOffset = 0;
      // Every correction moves the revision the selection was made at.
      clearSelection();
      byId("profiles-catalog").hidden = true;
      byId("profile-detail").hidden = false;
      renderDetail(data);
      moved(`#learning/${data.profile.id}`);
      announce(done);
      byId("profile-name").focus();
    } catch (failure) {
      fail(`Could not confirm the correction. ${message(failure)} Reload to check whether it was applied before retrying. Your edits are preserved.`);
    } finally { state.busy = false; controls(); }
  }

  async function splitOut(member) {
    if (blocked() || draftBlocks()) return;
    const { profile: { id }, revision } = state.detail;
    if (await confirmSheet({ title: "Ungroup this workload?", action: "Ungroup workload",
      copy: `Move ‘${member.label}’ to its own group with all of its variants and measurements. It will stay excluded from automatic grouping. Active jobs continue.` })) {
      void mutate("split", { family: member.family }, "Workload ungrouped. Its measurements are preserved and it stays out of automatic grouping.", id, revision);
    }
  }

  async function reset() {
    if (blocked() || draftBlocks()) return;
    const { profile: { id }, revision } = state.detail;
    if (await confirmSheet({ title: "Reset measured history?", action: "Reset measurements", destructive: true,
      copy: "Remove this workload's measured history and return it to conservative cold-start learning. Names, grouping and minimum reservations stay in place. Active jobs continue and can add new measurements." })) {
      void mutate("reset", { confirm: true }, "Measurements reset. Naming, grouping and minimum reservations are preserved.", id, revision);
    }
  }

  async function merge() {
    if (blocked() || draftBlocks("Save your correction draft before merging the selection.")) return;
    const items = Array.from(picked.values());
    const revision = pickedRevision;
    const targets = items.filter((item) => item.kind === "group");
    const keep = el("select", { id: "merge-keep" }, ...targets.map((item) => el("option", { value: item.id, text: item.label })));
    const effect = el("p", { class: "secondary" });
    const names = `${items.slice(0, 3).map((item) => item.label).join(", ")}${items.length > 3 ? ` and ${items.length - 3} more` : ""}`;
    const describe = () => { effect.textContent = `Merge ${items.length} selected groups and workloads into ‘${keep.selectedOptions[0]?.textContent}’. Keep its name and preserve the highest minimum reservations. All matching history moves together and future runs share learning. Unselected workloads stay in their source group. Active jobs continue. Selected: ${names}. Review the full list before confirming.`; };
    keep.addEventListener("change", describe);
    describe();
    const accepted = await confirmSheet({ title: "Merge selected items?", action: "Merge selected items", ready: targets.length > 0,
      copy: targets.length ? "Choose the group to keep." : "Add the group to keep to the selection first.",
      body: targets.length ? [el("label", { htmlFor: "merge-keep", text: "Keep" }), keep, effect] : [] });
    if (!accepted) return;
    const id = keep.value;
    const profileIds = items.filter((item) => item.kind === "group" && item.id !== id).map((item) => item.id);
    const families = items.filter((item) => item.kind === "workload").map((item) => item.id);
    if (items.some((item) => item.kind === "workload" && item.group === id)) { fail("A selected workload already belongs to this destination. Remove it from the selection first."); return; }
    if (!profileIds.length && !families.length) { fail("Select another group or workload for this destination."); return; }
    void mutate("combine", { profileIds, families }, "Selected groups and workloads merged. History and minimum reservations are preserved.", id, revision);
  }

  // Reads again, asking first if that would discard an unsaved correction.
  async function reload() {
    if (state.busy) return;
    if (state.selected === null) { void loadProjects(); void loadCatalog(); return; }
    if (state.dirty && !await confirmSheet({ title: "Discard unsaved corrections?", action: "Discard and reload", cancel: "Keep editing", destructive: true,
      copy: "Reloading replaces your draft with the saved group." })) return;
    state.dirty = false;
    void loadDetail(state.selected);
  }

  async function openDetail(id) {
    if (state.busy) return;
    if (state.ungroupedFrom?.id === id) state.ungroupedFrom = null;
    state.selected = id; state.detail = null; state.dirty = false; state.memberQuery = ""; state.memberOffset = 0;
    byId("profiles-catalog").hidden = true;
    byId("profile-detail").hidden = false;
    byId("profile-detail").replaceChildren(el("p", { class: "secondary", text: "Loading group…" }));
    window.scrollTo(0, 0);
    await loadDetail(id);
  }

  async function open(id = null) {
    if (state.busy) return;
    show();
    document.title = "Learning | Agent Queue";
    if (id !== null) { await openDetail(id); return; }
    state.selected = null; state.detail = null; state.dirty = false; state.ungroupedFrom = null;
    byId("profiles-catalog").hidden = false;
    byId("profile-detail").hidden = true;
    focusView(byId("learning-title"));
    void loadProjects();
    await loadCatalog();
  }

  const refilter = () => {
    state.query = byId("profiles-query").value.trim().normalize("NFC");
    state.offset = 0;
    void loadCatalog();
  };
  byId("profiles-search").addEventListener("submit", (event) => { event.preventDefault(); refilter(); });
  for (const id of ["filter-project", "filter-tool", "filter-confidence", "filter-significant"]) byId(id).addEventListener("change", refilter);
  byId("profiles-previous").addEventListener("click", () => { state.offset = Math.max(0, state.offset - PAGE); void loadCatalog(); });
  byId("profiles-next").addEventListener("click", () => { state.offset += PAGE; void loadCatalog(); });
  byId("selection-clear").addEventListener("click", clearSelection);
  byId("selection-merge").addEventListener("click", () => void merge());

  return {
    open,
    refresh: () => void reload(),
    // A change in flight keeps the operator here until it is answered.
    leave() { if (state.busy) return false; state.generation += 1; state.loading = false; return true; },
    isBusy: () => state.busy,
  };
}
