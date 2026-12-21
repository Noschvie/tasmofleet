import { createServer, type Server, type Socket } from "node:net";
import { test, expect } from "../support/fixtures";
import { App, Devenv, startApp, startDevenv, writeTasmoAdminDir } from "../support/stack";

// The on-demand live check is a background job (#1715). Twelve devices of the fleet accept the connection and never
// answer, so a check runs long enough to be looked at (each of them costs a few seconds, four at a time). Each test has its own server: a check may run once a minute.
let env: Devenv;
let app: App;
let dead: Server[] = [];
let sockets: Socket[] = [];

test.beforeAll(async () => {
  env = await startDevenv();
});
test.afterAll(async () => {
  await env?.stop();
});
test.beforeEach(async () => {
  sockets = [];
  dead = [];
  const devices = { ...env.devices };
  // named to come last: the devices that answer are read first, so the count moves at once
  for (let i = 1; i <= 12; i++) {
    const srv = createServer((s) => {
      s.on("error", () => {}); // the app gives the connection up
      sockets.push(s);
    });
    await new Promise<void>((ok) => srv.listen(0, "127.0.0.1", ok));
    dead.push(srv);
    devices[`zz-dead-${i}`] = { addr: `127.0.0.1:${(srv.address() as { port: number }).port}`, topic: `zz-dead-${i}`, profile: "" };
  }
  app = await startApp({
    env: {
      TASMOFLEET_AUTH_MODE: "header",
      TASMOFLEET_TRUSTED_PROXIES: "127.0.0.1/32",
      TASMOFLEET_ADMIN_GROUPS: "adm",
      TASMOFLEET_POLICY_RULES: JSON.stringify([{ command: "PowerOnState", want: "2" }]),
    },
  });
  expect(app.cli(["import", "tasmoadmin", writeTasmoAdminDir(devices)])).toContain("created: zz-dead-12");
});
test.afterEach(async () => {
  release();
  for (const srv of dead) srv.close();
  await app?.stop();
});
test.use({ extraHTTPHeaders: { "X-authentik-username": "adam", "X-authentik-groups": "adm" } });

/** release lets the dead devices refuse from now on, so a running check ends. */
function release(): void {
  for (const srv of dead) {
    srv.removeAllListeners("connection");
    srv.on("connection", (s) => s.destroy());
  }
  for (const s of sockets) s.destroy();
}

// Why: Run now blocked the page until every device had answered or timed out. It must answer at once, show how far the
// check is, survive leaving the page, and be something a person can end.
test("Run now shows its progress, goes on without the page and can be cancelled", async ({ page }) => {
  await page.goto(app.url + "/policy");
  await page.getByRole("button", { name: "Run now" }).click();
  const tile = page.locator("#live-tile");
  await expect(tile).toContainText("started by adam", { timeout: 5_000 });
  await expect(tile).toContainText(/[1-9]\d* of \d+ devices/); // it counts up without a reload
  await expect(tile.getByRole("button", { name: "Run now" })).toHaveCount(0);

  await page.goto(app.url + "/devices");
  await page.goto(app.url + "/policy/deviations");
  await expect(page.locator("#live-tile")).toContainText("started by adam");
  await page.locator("#live-tile").getByRole("button", { name: "Cancel" }).click();
  await expect(page).toHaveURL(/\/policy\/deviations\?ok=checkcancelled$/);
  await expect(page.locator("#deviations [data-dev-group]").first()).toBeVisible(); // what was read counts

  await page.goto(app.url + "/transactions");
  const row = page.locator("tr", { hasText: "Policy live check" });
  await expect(row).toContainText("Cancelled");
  await expect(row).toContainText("adam");
});

// Why: the rule page can hold an edit when the check ends. Loading the page again would throw it away; the result has
// to arrive around it.
test("the end of a check updates the rule page without losing an unsaved edit", async ({ page }) => {
  await page.goto(app.url + "/policy/rules/r1");
  await page.getByRole("button", { name: "Check now" }).click();
  await expect(page.locator("#rule-check")).toContainText("Live check running", { timeout: 5_000 });
  const note = page.locator("#rule-form textarea[name=note]");
  await note.fill("half a sentence");
  release();
  await expect(page.locator("#rule-check")).toContainText("Live check finished", { timeout: 40_000 });
  await expect(page.locator("#rule-check").getByRole("button")).toHaveCount(0);
  await expect(page.locator("#rule-devices")).toContainText("live ·");
  await expect(page.locator("[data-tile='deviate'] .itile-v")).not.toHaveText("0");
  await expect(note).toHaveValue("half a sentence");
});

// Why: Cancel left the page, so ending a check threw the edit away or the browser asked whether to.
test("Cancel on the rule page keeps an unsaved edit", async ({ page }) => {
  await page.goto(app.url + "/policy/rules/r1");
  await page.getByRole("button", { name: "Check now" }).click();
  const check = page.locator("#rule-check");
  await expect(check).toContainText("Live check running", { timeout: 5_000 });
  const note = page.locator("#rule-form textarea[name=note]");
  await note.fill("half a sentence");
  await check.getByRole("button", { name: "Cancel" }).click();
  await expect(check).toContainText("Live check cancelled", { timeout: 10_000 });
  await expect(note).toHaveValue("half a sentence");
});
