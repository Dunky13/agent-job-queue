import { readFileSync } from "node:fs";
import { test, expect } from "./fixtures.mjs";

const golden = JSON.parse(readFileSync(new URL("../../../native/tests/fixtures/queue.json", import.meta.url), "utf8"));
const section = (page, name) => page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name, exact: true });

async function openSection(page, name) {
  await page.goto("/");
  await expect(page.locator("#connection-text")).toContainText("Connected");
  await section(page, name).click();
  await expect(page.getByRole("heading", { level: 2, name, exact: true })).toBeVisible();
}

test("the four sections work from the keyboard and match the Mac app's names and copy", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("#connection-text")).toContainText("Connected");
  await expect(page.getByRole("navigation", { name: "Sections" }).getByRole("link")).toHaveText(["Queue", "Learning", "System", "Settings"]);
  for (const [name, subtitle] of [
    ["Learning", "Measured costs, and how future jobs share them."],
    ["System", "This Mac's memory and CPU as the scheduler sees them."],
    ["Settings", "How many jobs run, and how much of the Mac stays free."],
    // Queue spends no height on a subtitle; its title says enough.
    ["Queue", null],
  ]) {
    await section(page, name).press("Enter");
    await expect(section(page, name)).toHaveAttribute("aria-current", "page");
    await expect(page.getByRole("heading", { level: 2, name, exact: true })).toBeFocused();
    if (subtitle) await expect(page.getByText(subtitle)).toBeVisible();
    await expect(page).toHaveTitle(`${name} | Agent Queue`);
  }
});

test("System reports headroom, the swap brake, hogs and advice without changing anything", async ({ page, queueFixture }) => {
  await queueFixture.update({ snapshot: golden });
  await openSection(page, "System");
  const content = page.locator("#system-content");
  await expect(content).toContainText("Adaptive · Resource monitoring active");
  await expect(content).toContainText("Memory Pressure high");
  await expect(content).toContainText("Headroom 10%");
  await expect(content).toContainText("Queue jobs 1 GiB · other apps 13.8 GiB · 1.2 GiB free of 16 GiB");
  await expect(content).toContainText("other apps 1 CPU core · 8 cores");
  await expect(content).toContainText("Holding extra jobs Paused extra jobs: the Mac is swapping");
  await expect(content).toContainText("The jobs your limit guarantees keep running; no extra job starts until it clears.");
  // The controller says memory is over, so the notice speaks of memory.
  await expect(content).toContainText("Over headroom: 2 queue jobs are running and 1.2 GiB of memory is free (7%), less than your 10% headroom.");
  await expect(content.getByRole("link", { name: "Lower the limit or the headroom in Settings" })).toHaveAttribute("href", "#settings");
  // The controller is available, so its reason would only repeat the brake and the notice.
  await expect(content).not.toContainText("Scheduler now");
  await expect(content).toContainText("Docker Containers");
  await expect(content).toContainText("4 GiB · 1.3 CPU cores · 5 processes");
  await expect(content).toContainText("Stop idle containers");
  await expect(content).toContainText("Lower Lower the limit to 1");
  await expect(content).toContainText("Advice only; nothing changes by itself.");
  await expect(content).toContainText("40 finished jobs · at the limit 15% of the time · 5m waiting · 0 kills");
  // Read-only: no assist, apply or other control.
  await expect(content.locator("button, input, select")).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Ask agent|Apply|Suggestion/ })).toHaveCount(0);
  expect(await queueFixture.events()).toEqual([]);
});

test("System renders app names as text and says why nothing is listed", async ({ page, queueFixture }) => {
  const hostile = "<img src=x onerror=alert(1)>";
  await queueFixture.update({ snapshot: { ...golden, scheduler: { ...golden.scheduler, hogs: [{ ...golden.scheduler.hogs[0], name: hostile }] } } });
  await openSection(page, "System");
  // A name holding a slash never leaves the Mac, so this one has none.
  await expect(page.locator("#system-content")).toContainText(hostile);
  await expect(page.locator("#system-content img")).toHaveCount(0);
  const roomy = { ...golden.scheduler, mode: "fixed", floorOverHeadroom: false };
  delete roomy.hogs;
  await queueFixture.update({ snapshot: { ...golden, scheduler: roomy } });
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(page.locator("#system-content")).toContainText("Nothing to point at");
  await expect(page.locator("#system-content")).toContainText("Off in Fixed");
  await queueFixture.update({ snapshot: null });
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(page.locator("#system-content")).toContainText("Resource monitoring unavailable");
});

test("a failed advice read is reported and leaves the meters", async ({ page, queueFixture }) => {
  await queueFixture.update({ snapshot: golden });
  // Queue reads the advice too, for the hint beside Parallel; System's own read is the one that fails.
  const queueAdvice = page.waitForResponse("**/api/advice");
  await page.goto("/");
  await queueAdvice;
  await page.route("**/api/advice", (route) => route.fulfill({ status: 502, json: { error: "Queue action failed" } }), { times: 1 });
  await section(page, "System").click();
  await expect(page.locator("#system-error")).toHaveText("Could not read the queue advice. Queue action failed");
  await expect(page.locator("#system-content")).toContainText("Queue jobs 1 GiB");
  await expect(page.locator("#system-content")).toContainText("No advice yet.");
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(page.locator("#system-error")).toBeHidden();
  await expect(page.locator("#system-content")).toContainText("Lower the limit to 1");
});

test("Settings saves only changed headroom and refuses values outside 5 to 50", async ({ page, queueFixture }) => {
  await openSection(page, "Settings");
  const memory = page.getByLabel("Memory headroom (%)");
  const cpu = page.getByLabel("CPU headroom (%)");
  const save = page.getByRole("button", { name: "Save headroom", exact: true });
  await expect(memory).toHaveValue("10");
  for (const value of ["4", "51", "10.5", ""]) {
    await memory.fill(value);
    await save.click();
    await expect(page.locator("#headroom-error")).toHaveText("Memory headroom is a whole percent from 5 to 50.");
    await expect(memory).toHaveAttribute("aria-invalid", "true");
    await expect(memory).toBeFocused();
  }
  expect(await queueFixture.events()).toEqual([]);
  await memory.fill("20");
  await save.click();
  await expect(page.locator("#announcement")).toHaveText("Memory headroom saved. The next admission decision uses it.");
  await expect(memory).toHaveValue("20");
  await expect(cpu).toHaveValue("10");
  expect(await queueFixture.events()).toEqual([["settings", "set", "headroom.memory", "20"]]);
});

test("a refused headroom keeps the typed value and says why", async ({ page, queueFixture }) => {
  await openSection(page, "Settings");
  await page.route("**/api/settings", (route) => route.request().method() === "POST" ? route.fulfill({ status: 502, json: { error: "Queue action failed" } }) : route.continue());
  await page.getByLabel("CPU headroom (%)").fill("25");
  await page.getByRole("button", { name: "Save headroom", exact: true }).click();
  await expect(page.locator("#error")).toHaveText("Queue action failed");
  await expect(page.getByLabel("CPU headroom (%)")).toHaveValue("25");
  expect(await queueFixture.events()).toEqual([]);
});

test("Settings holds the limit and mode, and no assist or agent controls", async ({ page, queueFixture }) => {
  await queueFixture.update({ scheduler: { ...golden.scheduler, mode: "fixed" } });
  await openSection(page, "Settings");
  const settings = page.locator("#settings");
  await settings.getByLabel("Parallel job limit").selectOption("3");
  await expect(page.locator("#announcement")).toHaveText("Parallel job limit changed to 3.");
  await expect(page.locator("#queue select.limit")).toHaveValue("3");
  await expect(settings.locator("input, select")).toHaveCount(4);
  await expect(settings).not.toContainText("Agents");
  await expect(settings).not.toContainText("Phone access");
  expect(await queueFixture.events()).toEqual([["limit", "3"]]);
});

test("the address keeps the view through Back and a reload", async ({ page, queueFixture }) => {
  await page.goto("/");
  await expect(page.locator("#connection-text")).toContainText("Connected");
  await section(page, "Learning").click();
  await page.getByRole("button", { name: "project · go tests", exact: true }).click();
  await expect(page).toHaveURL(/#learning\/[0-9a-f]{64}$/);
  await page.reload();
  await expect(page.locator("#profile-name")).toHaveText("project · go tests");
  // A page that has only just loaded does not move focus.
  await expect(page.locator("#profile-name")).not.toBeFocused();
  await page.goBack();
  await expect(page.locator("#profiles-list .row")).toHaveCount(8);
  await page.goBack();
  await expect(page.getByRole("heading", { level: 2, name: "Queue", exact: true })).toBeVisible();
  for (const name of ["System", "Settings"]) {
    await section(page, name).click();
    await page.reload();
    await expect(section(page, name)).toHaveAttribute("aria-current", "page");
    await expect(page.getByRole("heading", { level: 2, name, exact: true })).toBeVisible();
  }
  await section(page, "Queue").click();
  await page.locator('[data-focus-key="102-details"]').click();
  await page.reload();
  await expect(page.locator("#job-title")).toHaveText("Run browser tests");
  await expect(page.locator("#log-output")).toContainText("Passed fixture step");
  await page.goBack();
  await expect(page.locator('[data-focus-key="102-details"]')).toBeFocused();
  // A question asked on a view that Back leaves is withdrawn, not left to be answered elsewhere.
  await section(page, "System").click();
  await section(page, "Queue").click();
  await page.locator('#queue [data-focus-key="102-start"]').click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.goBack();
  await expect(page.getByRole("dialog")).toBeHidden();
  await expect(page.getByRole("heading", { level: 2, name: "System", exact: true })).toBeVisible();
  await page.locator(".skip-link").focus();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/#system$/);
  await expect(page.locator("#content")).toBeFocused();
  await page.goto("/#nonsense");
  await expect(page.getByRole("heading", { level: 2, name: "Queue", exact: true })).toBeVisible();
  expect(await queueFixture.events()).toEqual([]);
});

test("the section bar stays on screen while a page scrolls", async ({ page, queueFixture }) => {
  await queueFixture.update({ snapshot: golden });
  await page.goto("/#system");
  await expect(page.locator("#system-content")).toContainText("Lower the limit");
  await page.mouse.wheel(0, 4000);
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(300);
  const bar = await page.getByRole("navigation", { name: "Sections" }).boundingBox();
  expect(bar.y).toBeGreaterThanOrEqual(0);
  expect(bar.y).toBeLessThan(20);
  await section(page, "Queue").click();
  await expect(page.getByRole("heading", { level: 2, name: "Queue", exact: true })).toBeVisible();
});

test("an address that names no job says so and offers nothing", async ({ page, queueFixture }) => {
  const reads = [];
  page.on("request", (request) => { if (request.url().includes("/api/jobs/")) reads.push(request.url()); });
  for (const id of ["ab", "102x", "-1", ""]) {
    await page.goto(`/#job/${id}`);
    await page.reload();
    await expect(page.locator("#connection-text")).toContainText("Connected");
    await expect(page.locator("#job-title")).toHaveText("Job not found");
    await expect(page.locator("#job-actions button")).toHaveCount(0);
    await expect(page.locator("#log-output")).toBeHidden();
  }
  expect(reads).toEqual([]);
  await page.goto("/#job/102");
  await expect(page.locator("#job-title")).toHaveText("Run browser tests");
  await expect(page.locator("#log-output")).toContainText("Passed fixture step");
  expect(await queueFixture.events()).toEqual([]);
});

// The WCAG AA ratio of every rendered text against the surface behind it.
const lowContrast = () => {
  const channels = (value) => value.match(/[\d.]+/g).map(Number);
  const luminance = ([r, g, b]) => [r, g, b].map((c) => c / 255).map((c) => c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4).reduce((sum, c, index) => sum + c * [0.2126, 0.7152, 0.0722][index], 0);
  const background = (node) => {
    for (let at = node; at; at = at.parentElement) {
      const color = channels(getComputedStyle(at).backgroundColor);
      if (color.length === 3 || color[3] === 1) return color;
    }
    return channels(getComputedStyle(document.body).backgroundColor);
  };
  return Array.from(document.body.querySelectorAll("*")).filter((node) => node.checkVisibility() && node.getClientRects().length && !node.closest(":disabled, .visually-hidden, .skip-link") && !node.matches("option")
    && (node.matches("input, select") || Array.from(node.childNodes).some((child) => child.nodeType === 3 && child.textContent.trim()))).flatMap((node) => {
    const style = getComputedStyle(node);
    const [light, dark] = [luminance(channels(style.color)), luminance(background(node))].sort((a, b) => b - a);
    const ratio = (light + 0.05) / (dark + 0.05);
    const large = parseFloat(style.fontSize) >= 24 || parseFloat(style.fontSize) >= 18.66 && Number(style.fontWeight) >= 700;
    return ratio < (large ? 3 : 4.5) ? [`${node.tagName}.${node.className} "${node.textContent.trim().slice(0, 40)}" ${ratio.toFixed(2)}`] : [];
  });
};

test("text keeps WCAG AA contrast and fits a phone in light and dark", async ({ page, queueFixture }) => {
  await queueFixture.update({ snapshot: golden });
  for (const colorScheme of ["light", "dark"]) {
    await page.emulateMedia({ colorScheme });
    await page.setViewportSize({ width: 375, height: 844 });
    await page.goto("/");
    await expect(page.locator("#connection-text")).toContainText("Connected");
    const check = async (where) => {
      expect(await page.evaluate(lowContrast), `${where} ${colorScheme}`).toEqual([]);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${where} fits`).toBe(true);
    };
    await check("queue");
    await page.locator('[data-focus-key="2-details"]').click();
    await check("job");
    await page.locator("#job-actions").getByRole("button", { name: /^Cancel/ }).click();
    await check("confirmation");
    await page.keyboard.press("Escape");
    await section(page, "Learning").click();
    await expect(page.locator("#profiles-list .row").first()).toBeVisible();
    await page.getByRole("button", { name: /^Add to merge/ }).first().click();
    await check("learning");
    await page.getByRole("button", { name: "project · go tests", exact: true }).click();
    await expect(page.locator("#profile-name")).toBeVisible();
    await check("learning detail");
    await section(page, "System").click();
    await expect(page.locator("#system-content")).toContainText("Lower the limit");
    await check("system");
    await section(page, "Settings").click();
    await expect(page.getByLabel("CPU headroom (%)")).toHaveValue("10");
    await check("settings");
  }
});
