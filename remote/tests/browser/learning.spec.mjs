import { readFileSync } from "node:fs";
import { test, expect } from "./fixtures.mjs";
import { z } from "../../static/vendor/zod.mjs";

// The preview serves these Go golden files.
const golden = (name) => JSON.parse(readFileSync(new URL(`../../../native/tests/fixtures/${name}.json`, import.meta.url), "utf8"));
const catalog = golden("learning-catalog");
const detail = golden("learning-detail");
const [edited, bench] = catalog.profiles;
const [firstFamily] = detail.members.map((member) => member.family);
const revision = catalog.revision;
const editSchema = z.object({ revision: z.number().int(), label: z.string(), memoryFloorBytes: z.number().int().nullable(), cpuFloorCores: z.number().nullable() });
const combineSchema = z.object({ revision: z.number().int(), profileIds: z.array(z.string()), families: z.array(z.string()) });

async function openLearning(page) {
  await page.goto("/");
  await expect(page.locator("#connection-text")).toContainText("Connected");
  await page.getByRole("link", { name: "Learning", exact: true }).click();
  await expect(page.locator("#profiles-list .row")).toHaveCount(8);
}
async function openGroup(page, label = edited.label) {
  await openLearning(page);
  await page.getByRole("button", { name: label, exact: true }).click();
  await expect(page.locator("#profile-name")).toHaveText(label);
}
const groups = (page) => page.locator("#profiles-list .row-open");
const add = (page, label) => page.getByRole("button", { name: `Add to merge selection: ${label}`, exact: true });
const posted = (page, path) => page.waitForRequest((request) => request.method() === "POST" && request.url().endsWith(path));
const sheet = (page) => page.getByRole("dialog");

test("groups list their tags and confidence, and a row opens its measured detail", async ({ page, queueFixture }) => {
  await openLearning(page);
  // Nothing measured yet reads as words, and the list carries no controller sentence.
  await expect(page.locator("#profiles-list .row", { hasText: bench.label })).toContainText("0 runs · 0 incomplete · peak 0 GiB · 0 CPU cores");
  await expect(page.locator("#learning")).not.toContainText("revision");
  const significant = page.locator("#profiles-list .row", { hasText: "project · go tests" });
  await expect(significant).toContainText("Low confidence");
  await expect(significant).toContainText(/16 runs · 0 incomplete · peak 8 GiB · 1 CPU core · last run [A-Z][a-z]{2} \d+, 2026/);
  await expect(significant.locator(".chip")).toHaveText(["project", "Go", "tests", "⚖︎ Significant parameter flag:-race", "⚖︎ Significant parameter scope:all", "⚖︎ Significant parameter scope:subset"]);
  await significant.getByRole("button", { name: "project · go tests", exact: true }).press("Enter");
  await expect(page.locator("#profile-name")).toBeFocused();
  const view = page.locator("#profile-detail");
  await expect(page.locator("#profiles-controller")).toHaveText("Controller has applied these corrections.");
  await expect(view).toContainText("1 workload · 4 variants");
  await expect(view).toContainText(/Low confidence, from \d+ successful runs? on this Mac in the last 30 days\./);
  await expect(view).toContainText("Pinned as significant");
  // Both disclosures are tall enough to tap, and dates carry no seconds.
  for (const summary of await view.locator("summary").all()) expect((await summary.boundingBox()).height).toBeGreaterThanOrEqual(44);
  await view.getByText(/^Recent runs/).click();
  await expect(view).not.toContainText(/\d:\d\d:\d\d/);
  await expect(view).toContainText("Runs with it use 8× more memory than runs without it (8 against 8 runs).");
  await expect(view).toContainText("Runs with it use 8× less memory than runs without it");
  // Pinning stays on the Mac.
  await expect(view.getByRole("button", { name: /Pin|Ignore/ })).toHaveCount(0);
  await page.getByRole("button", { name: "‹ Learning", exact: true }).click();
  await page.getByRole("button", { name: edited.label, exact: true }).click();
  await expect(view).toContainText("Your minimums: RAM 4 GiB · CPU 3.5 CPU cores");
  await expect(page.locator("#profile-members .row")).toHaveCount(2);
  expect(await queueFixture.events()).toEqual([]);
});

test("search and the tool, confidence, project and significant filters combine server side", async ({ page, queueFixture }) => {
  const queries = [];
  page.on("request", (request) => { if (request.url().includes("/api/profiles?offset")) queries.push(Object.fromEntries(new URL(request.url()).searchParams)); });
  await openLearning(page);
  await expect(page.getByLabel("Project filter").locator("option")).toHaveText(["Any project", "big", "legacy", "small"]);
  await page.getByLabel("Project filter").selectOption("big");
  await expect(groups(page)).toHaveCount(3);
  await page.getByLabel("Tool filter").selectOption("go");
  await expect(groups(page)).toHaveCount(2);
  await page.getByLabel("Search groups, workloads and projects").fill("bench");
  await page.getByRole("button", { name: "Search", exact: true }).click();
  await expect(groups(page)).toHaveText(["Go bench"]);
  expect(queries.at(-1)).toEqual({ offset: "0", limit: "100", query: "bench", project: "big", tool: "go" });
  await page.getByLabel("Confidence filter").selectOption("high");
  await expect(page.locator("#profiles-list")).toContainText("No matching groups");
  await page.getByLabel("Confidence filter").selectOption("");
  await page.getByLabel("Tool filter").selectOption("");
  await page.getByLabel("Project filter").selectOption("");
  await page.getByLabel("Search groups, workloads and projects").fill("");
  await page.getByRole("button", { name: "Search", exact: true }).click();
  await page.getByLabel("Significant", { exact: true }).check();
  await expect(groups(page)).toHaveText(["project · go tests"]);
  expect(queries.at(-1)).toEqual({ offset: "0", limit: "100", query: "", significant: "true" });
  expect(await queueFixture.events()).toEqual([]);
});

test("selected groups merge into the kept one only after confirmation", async ({ page, queueFixture }) => {
  await openLearning(page);
  await add(page, edited.label).click();
  await add(page, bench.label).click();
  await expect(page.locator("#selection")).toContainText("To merge: 2 groups");
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  await expect(sheet(page)).toContainText("Merge 2 items?");
  await sheet(page).getByLabel("Keep").selectOption(bench.id);
  await expect(sheet(page)).toContainText(`Everything else selected moves into ‘${bench.label}’`);
  await expect(sheet(page).getByRole("listitem")).toHaveText([`Group: ${edited.label}`, `Group: ${bench.label} (kept)`]);
  await sheet(page).getByRole("button", { name: "Cancel", exact: true }).click();
  expect(await queueFixture.events()).toEqual([]);
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  await sheet(page).getByLabel("Keep").selectOption(bench.id);
  const request = posted(page, `/api/profiles/${bench.id}/combine`);
  await sheet(page).getByRole("button", { name: "Merge", exact: true }).click();
  expect(combineSchema.parse((await request).postDataJSON())).toEqual({ revision, profileIds: [edited.id], families: [] });
  await expect(page.locator("#profile-name")).toHaveText(bench.label);
  await expect(page.locator("#profile-members .row")).toHaveCount(3);
  await expect(page.locator("#selection")).toBeHidden();
  expect(await queueFixture.events()).toEqual([["profiles", "combine", bench.id, "--json"]]);
});

test("one workload moves with a merge, and a selection of workloads alone has nothing to keep", async ({ page, queueFixture }) => {
  await openGroup(page);
  await page.locator("#profile-members").getByRole("button", { name: /^Add to merge/ }).first().click();
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  await expect(sheet(page)).toContainText("Add the group to keep to the selection first.");
  await expect(sheet(page).getByRole("button", { name: "Merge", exact: true })).toBeDisabled();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "‹ Learning", exact: true }).click();
  await add(page, bench.label).click();
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  const request = posted(page, `/api/profiles/${bench.id}/combine`);
  await sheet(page).getByRole("button", { name: "Merge", exact: true }).click();
  expect(combineSchema.parse((await request).postDataJSON())).toEqual({ revision, profileIds: [], families: [firstFamily] });
  await expect(page.locator("#profile-members .row")).toHaveCount(2);
  expect(await queueFixture.events()).toEqual([["profiles", "combine", bench.id, "--json"]]);
});

test("a stale merge keeps the selection and applies nothing", async ({ page, queueFixture }) => {
  await openLearning(page);
  await add(page, edited.label).click();
  await add(page, bench.label).click();
  await queueFixture.update({ profileRevision: revision + 1 });
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  await sheet(page).getByRole("button", { name: "Merge", exact: true }).click();
  await expect(page.locator("#profiles-error")).toContainText("Learning changed");
  await expect(page.locator("#profiles-error")).toContainText("Your edits are preserved.");
  await expect(page.locator("#selection")).toContainText("To merge: 2 groups");
  expect(await queueFixture.events()).toEqual([]);
  await page.getByRole("button", { name: "Clear", exact: true }).click();
  await expect(page.locator("#selection")).toBeHidden();
});

test("split and reset confirm first and follow the returned group", async ({ page, queueFixture }) => {
  await openGroup(page);
  const split = page.locator("#profile-members").getByRole("button", { name: /^Split into its own group/ }).first();
  await split.click();
  await expect(sheet(page)).toContainText("It stays out of automatic grouping");
  await page.keyboard.press("Escape");
  await expect(split).toBeFocused();
  expect(await queueFixture.events()).toEqual([]);
  await split.click();
  const request = posted(page, `/api/profiles/${edited.id}/split`);
  await sheet(page).getByRole("button", { name: "Split", exact: true }).click();
  expect((await request).postDataJSON()).toEqual({ revision, family: firstFamily });
  await expect(page.locator("#profile-name")).toHaveText(detail.members[0].label);
  await expect(page.getByRole("button", { name: `Back to ${edited.label}`, exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Reset Measurements…", exact: true }).click();
  await sheet(page).getByRole("button", { name: "Reset", exact: true }).click();
  await expect(page.locator("#profile-detail")).toContainText("No retained runs.");
  const events = await queueFixture.events();
  expect(events.map((event) => event[1])).toEqual(["split", "reset"]);
});

test("corrections save exact minimums, refuse invalid ones and survive polls until reloaded", async ({ page, queueFixture }) => {
  await page.clock.install();
  await openGroup(page);
  const name = page.getByLabel("Name", { exact: true });
  const ram = page.getByLabel("Minimum RAM (GiB)", { exact: true });
  const cpu = page.getByLabel("Minimum CPU (cores)", { exact: true });
  const save = page.getByRole("button", { name: "Save Corrections", exact: true });
  await cpu.fill("0");
  await save.click();
  await expect(page.locator("#profiles-error")).toContainText("Minimum CPU must be a positive number, or blank for automatic.");
  await cpu.fill("3.5");
  // An unparsable number reads as blank; it must not clear the stored minimum.
  await ram.fill("");
  await ram.pressSequentially("1e");
  await save.click();
  expect(await ram.evaluate((input) => input.validity.badInput)).toBe(true);
  await ram.fill("4");
  await name.fill("My unsaved correction");
  const poll = page.waitForResponse((response) => response.url().endsWith("/api/status"));
  await page.clock.runFor(5100);
  await (await poll).finished();
  await expect(name).toHaveValue("My unsaved correction");
  // A draft blocks the changes that would discard it.
  await page.getByRole("button", { name: "Reset Measurements…", exact: true }).click();
  await expect(page.locator("#profiles-error")).toContainText("Save your correction draft first.");
  // The header's Refresh keeps the draft; Reload Group drops it, neither asking, as in the Mac app.
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(sheet(page)).toBeHidden();
  await expect(name).toHaveValue("My unsaved correction");
  await page.getByRole("button", { name: "Reload Group", exact: true }).click();
  await expect(name).toHaveValue(edited.label);
  await expect(sheet(page)).toBeHidden();
  expect(await queueFixture.events()).toEqual([]);
  await ram.fill("");
  await name.fill("Renamed");
  const request = posted(page, `/api/profiles/${edited.id}/edit`);
  await save.click();
  // The untouched CPU minimum is sent exactly as stored.
  expect(editSchema.parse((await request).postDataJSON())).toEqual({ revision, label: "Renamed", memoryFloorBytes: null, cpuFloorCores: 3.5 });
  await expect(page.locator("#profile-name")).toHaveText("Renamed");
  await expect(page.locator("#profile-detail")).toContainText("RAM automatic");
  await expect(page.locator("#profiles-controller")).toHaveText("Controller: Current controller predictions include these corrections. Corrections take effect on its next fresh pass. Active jobs continue.");
});

test("tiny stored minimums are shown and resent without rounding", async ({ page }) => {
  await page.route(`**/api/profiles/${edited.id}`, (route) => route.fulfill({ json: { ...detail, profile: { ...detail.profile, memoryFloorBytes: 1, cpuFloorCores: 1e-20 } } }));
  await openGroup(page);
  await expect(page.locator("#profile-detail")).toContainText("RAM 1 bytes · CPU 1e-20 CPU cores");
  await page.getByLabel("Name", { exact: true }).fill("Renamed without rounding");
  const request = posted(page, `/api/profiles/${edited.id}/edit`);
  await page.getByRole("button", { name: "Save Corrections", exact: true }).click();
  expect(editSchema.parse((await request).postDataJSON())).toEqual({ revision, label: "Renamed without rounding", memoryFloorBytes: 1, cpuFloorCores: 1e-20 });
});

test("the catalog pages within bounds and a failed load leaves nothing stale", async ({ page }) => {
  const offsets = [];
  let failing = false;
  await page.route("**/api/profiles?offset=*", (route) => {
    const offset = Number(new URL(route.request().url()).searchParams.get("offset"));
    offsets.push(offset);
    return failing ? route.fulfill({ status: 500, json: { error: "Unavailable" } }) : route.fulfill({ json: { ...catalog, total: 101, offset, profiles: offset ? [bench] : [edited] } });
  });
  await page.goto("/");
  await page.getByRole("link", { name: "Learning", exact: true }).click();
  await expect(page.locator("#profiles-count")).toHaveText("1–1 of 101");
  await expect(page.getByRole("button", { name: "Previous page", exact: true })).toBeDisabled();
  await page.getByRole("button", { name: "Next page", exact: true }).click();
  await expect(page.locator("#profiles-count")).toHaveText("101–101 of 101");
  await expect(page.getByRole("button", { name: "Next page", exact: true })).toBeDisabled();
  expect(offsets).toEqual([0, 100]);
  failing = true;
  await page.getByRole("button", { name: "Previous page", exact: true }).click();
  await expect(page.locator("#profiles-error")).toContainText("Unavailable");
  await expect(groups(page)).toHaveCount(0);
  await expect(page.locator("#profiles-count")).toHaveText("");
  await expect(page.getByRole("button", { name: "Next page", exact: true })).toBeDisabled();
});

test("a slow earlier answer cannot replace a later filter", async ({ page }) => {
  await openLearning(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route("**/api/profiles?offset=*tool=python*", async (route) => { await held; await route.fulfill({ json: { ...catalog, profiles: [] , total: 0 } }); });
  await page.getByLabel("Tool filter").selectOption("python");
  await page.getByLabel("Tool filter").selectOption("go");
  await expect(groups(page)).toHaveCount(4);
  const late = page.waitForResponse((response) => response.url().includes("tool=python"));
  release();
  await (await late).finished();
  await expect(groups(page)).toHaveCount(4);
});

test("large groups page and search their workloads without losing a draft", async ({ page }) => {
  await page.route(`**/api/profiles/${edited.id}*`, (route) => {
    const url = new URL(route.request().url());
    const offset = Number(url.searchParams.get("membersOffset") ?? 0);
    const query = url.searchParams.get("membersQuery") ?? "";
    return route.fulfill({ json: { ...detail, members: [{ ...detail.members[0], label: `Member ${offset}${query}` }], memberPage: { limit: 1, offset, query, total: query ? 1 : 2 } } });
  });
  await openGroup(page);
  const members = page.locator("#profile-members");
  await expect(members).toContainText("1–1 of 2");
  await page.getByLabel("Name", { exact: true }).fill("Unsaved group correction");
  await members.getByRole("button", { name: "Next workloads", exact: true }).click();
  await expect(members).toContainText("2–2 of 2");
  await expect(members.getByRole("button", { name: "Next workloads", exact: true })).toBeDisabled();
  await members.getByLabel("Find a workload in this group").fill("x");
  await members.getByRole("button", { name: "Search", exact: true }).click();
  await expect(members).toContainText("Member 0x");
  await expect(members.getByLabel("Find a workload in this group")).toBeFocused();
  await expect(page.getByLabel("Name", { exact: true })).toHaveValue("Unsaved group correction");
});

test("a job links to its group, and empty, malformed and long responses stay actionable", async ({ page, queueFixture }) => {
  await queueFixture.update({ resources: { prediction: { memoryBytes: 2147483648, cpuCores: 2, durationSeconds: null, samples: 0, confidence: "unknown", source: "prior" }, observed: null, decision: null, learning: { id: edited.id, label: edited.label, reason: "Operator shared these job families" } } });
  await page.goto("/");
  await page.locator('[data-focus-key="102-details"]').click();
  await expect(page.locator("#job-learning")).toContainText("Operator shared these job families");
  await page.getByRole("button", { name: `Open learned workload: ${edited.label}`, exact: true }).click();
  await expect(page.locator("#profile-name")).toHaveText(edited.label);
  await page.route("**/api/profiles?offset=*", (route) => route.fulfill({ json: { profiles: "malformed" } }), { times: 1 });
  await page.getByRole("button", { name: "‹ Learning", exact: true }).click();
  await expect(page.locator("#profiles-error")).toContainText("unexpected response");
  await page.route("**/api/profiles?offset=*", (route) => route.fulfill({ json: golden("learning-empty-catalog") }), { times: 1 });
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(page.locator("#profiles-list")).toContainText("Nothing learned yet");
  await expect(page.locator("#profiles-error")).toBeHidden();
  const label = "x".repeat(120);
  await page.setViewportSize({ width: 375, height: 844 });
  await page.route("**/api/profiles?offset=*", (route) => route.fulfill({ json: { ...catalog, total: 1, profiles: [{ ...edited, label, project: "p".repeat(120) }] } }), { times: 1 });
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await add(page, label).click();
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  await expect(sheet(page)).toContainText(label);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  expect(await queueFixture.events()).toEqual([]);
});

test("a selection survives paging, so the kept group can come from page two", async ({ page, queueFixture }) => {
  await page.route("**/api/profiles?offset=*", (route) => {
    const offset = Number(new URL(route.request().url()).searchParams.get("offset"));
    return route.fulfill({ json: { ...catalog, total: 101, offset, profiles: offset ? [bench] : [edited] } });
  });
  await page.goto("/#learning");
  await add(page, edited.label).click();
  await page.getByRole("button", { name: "Next page", exact: true }).click();
  await add(page, bench.label).click();
  await expect(page.locator("#selection")).toContainText("To merge: 2 groups");
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  await sheet(page).getByLabel("Keep").selectOption(bench.id);
  const request = posted(page, `/api/profiles/${bench.id}/combine`);
  await sheet(page).getByRole("button", { name: "Merge", exact: true }).click();
  expect(combineSchema.parse((await request).postDataJSON())).toEqual({ revision, profileIds: [edited.id], families: [] });
  await expect(page.locator("#profile-name")).toHaveText(bench.label);
  expect(await queueFixture.events()).toEqual([["profiles", "combine", bench.id, "--json"]]);
});

test("a merge that leaves the list below the open page shows the last page", async ({ page }) => {
  const offsets = [];
  let total = 101;
  await page.route("**/api/profiles?offset=*", (route) => {
    const offset = Number(new URL(route.request().url()).searchParams.get("offset"));
    offsets.push(offset);
    return route.fulfill({ json: { ...catalog, total, offset, profiles: offset >= total ? [] : offset ? [bench] : [edited] } });
  });
  await page.goto("/#learning");
  await add(page, edited.label).click();
  await page.getByRole("button", { name: "Next page", exact: true }).click();
  await add(page, bench.label).click();
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  await sheet(page).getByLabel("Keep").selectOption(bench.id);
  await sheet(page).getByRole("button", { name: "Merge", exact: true }).click();
  await expect(page.locator("#profile-name")).toHaveText(bench.label);
  total = 100;
  offsets.length = 0;
  await page.getByRole("button", { name: "‹ Learning", exact: true }).click();
  await expect(page.locator("#profiles-count")).toHaveText("1–1 of 100");
  expect(offsets).toEqual([100, 0]);
});

test("a workload whose own group is merged too is sent once", async ({ page }) => {
  await openGroup(page);
  await page.locator("#profile-members").getByRole("button", { name: /^Add to merge/ }).first().click();
  await page.getByRole("button", { name: "‹ Learning", exact: true }).click();
  await add(page, edited.label).click();
  await add(page, bench.label).click();
  // It moves with its group, so it is not counted on its own.
  await expect(page.locator("#selection-summary")).toHaveText("To merge: 2 groups");
  await page.getByRole("button", { name: "Merge…", exact: true }).click();
  await expect(sheet(page)).toContainText("Merge 2 items?");
  await sheet(page).getByLabel("Keep").selectOption(bench.id);
  await expect(sheet(page).getByRole("listitem")).toHaveText([`Workload: ${detail.members[0].label} (moves with its group)`, `Group: ${edited.label}`, `Group: ${bench.label} (kept)`]);
  const request = posted(page, `/api/profiles/${bench.id}/combine`);
  await sheet(page).getByRole("button", { name: "Merge", exact: true }).click();
  expect(combineSchema.parse((await request).postDataJSON())).toEqual({ revision, profileIds: [edited.id], families: [] });
});
