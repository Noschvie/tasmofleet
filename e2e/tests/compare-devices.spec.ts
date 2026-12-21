import { mkdirSync } from "node:fs";
import type { Page } from "@playwright/test";
import { deviceBox, deviceEntry } from "../support/devicelist";
import { test, expect } from "../support/fixtures";
import { expectNoOverflow } from "../support/layout";
import { seedDecodedPair } from "../support/seed";
import { App, Devenv, startApp, startDevenv, writeTasmoAdminDir } from "../support/stack";

// Why (#1202): after a device was replaced, the question is what is set differently on the new one. Two ticked devices
// lead to the answer; one or three offer no comparison. The stack runs without a decoder, so the decoded copies are
// stored rows (seedDecodedPair). UX_SHOTS=<dir> keeps screenshots.
const shots = process.env.UX_SHOTS;
const adam = { "X-authentik-username": "adam", "X-authentik-groups": "adm" };
const [first, second, third] = ["lamp-1m", "plug-4m", "esp32-safeboot-layout"];
let app: App;
let env: Devenv;

test.beforeAll(async () => {
  test.setTimeout(120_000);
  env = await startDevenv();
  app = await startApp({
    env: { TASMOFLEET_AUTH_MODE: "header", TASMOFLEET_TRUSTED_PROXIES: "127.0.0.1/32", TASMOFLEET_ADMIN_GROUPS: "adm", TASMOFLEET_POLL_INTERVAL: "5s" },
  });
  app.cli(["import", "tasmoadmin", writeTasmoAdminDir(env.devices)]);
});
test.afterAll(async () => {
  await app?.stop();
  await env?.stop();
});
test.use({ extraHTTPHeaders: adam });

async function shoot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  for (const width of [1280, 375])
    for (const colorScheme of ["light", "dark"] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme });
      await page.screenshot({ path: `${shots}/${name}-${width}-${colorScheme}.png`, fullPage: true });
    }
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.emulateMedia({ colorScheme: "light" });
}

async function backUp(page: Page, name: string, doc: object) {
  await page.goto(app.url + "/devices");
  await deviceEntry(page, name).getByRole("link", { name, exact: true }).click();
  const id = page.url().match(/devices\/(\d+)/)![1];
  const csrf = await page.locator("input[name=csrf]").first().inputValue();
  const took = await page.request.post(`${app.url}/devices/${id}/backup`, { form: { csrf }, maxRedirects: 0 });
  expect(took.status(), "backup taken").toBe(303);
  await seedDecodedPair(app, Number(id), [0], () => doc);
}

test("two ticked devices are compared by their newest backups", async ({ page }) => {
  test.setTimeout(90_000);
  await page.setViewportSize({ width: 1280, height: 900 });
  const same = { mqtt_port: 1883, tele_period: 300, poweronstate: 3 };
  await backUp(page, first, { ...same, mqtt_host: "mqtt.house.example", hostname: "lamp", mqtt_topic: "lamp", mqtt_pwd: "never-a", ntp_server: ["pool.ntp.org", "", ""] });
  await backUp(page, second, { ...same, mqtt_host: "mqtt.typo.example", hostname: "plug", mqtt_topic: "plug", mqtt_pwd: "never-b", ntp_server: ["", "", ""] });

  await page.goto(app.url + "/devices");
  const button = page.getByRole("button", { name: "Compare settings" });
  await deviceBox(page, first).check();
  await expect(button).toBeHidden();
  await deviceBox(page, second).check();
  await expect(button).toBeEnabled();
  await deviceBox(page, third).check();
  await expect(button).toBeHidden();
  await deviceBox(page, third).uncheck();
  for (const width of [1280, 1024, 768, 375]) {
    await page.setViewportSize({ width, height: 900 });
    await expectNoOverflow(page, `bulk bar with Compare settings at ${width}`);
  }
  await shoot(page, "bar");
  await button.click();

  await expect(page).toHaveURL(/\/devices\/compare\?a=\d+&b=\d+$/); // no token in the address
  const diff = page.locator(".diff");
  await expect(diff).toContainText("mqtt.house.example");
  await expect(diff).toContainText("mqtt.typo.example");
  await expect(diff).not.toContainText("hostname");
  await expect(page.locator("main")).not.toContainText("never-");
  for (const width of [1280, 768, 375, 320]) {
    await page.setViewportSize({ width, height: 900 });
    await expectNoOverflow(page, `compare devices at ${width}`);
  }
  await shoot(page, "compare");
  await page.getByRole("checkbox", { name: /Show names, addresses and counters/ }).check();
  await expect(diff).toContainText("hostname");

  // the way in from a device, with the second one still to be chosen
  await page.goto(app.url + "/devices");
  await deviceEntry(page, first).getByRole("link", { name: first, exact: true }).click();
  await page.getByRole("link", { name: "Backups", exact: true }).click();
  await page.getByRole("link", { name: "compare the settings with another device" }).click();
  await expect(page.getByText("Choose two devices.")).toBeVisible();
  await page.getByRole("combobox", { name: "Second device" }).selectOption({ label: second });
  await expect(page.locator(".diff")).toContainText("mqtt.typo.example");
});
