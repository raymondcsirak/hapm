import { get, type IncomingMessage } from "node:http";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { connect } from "node:tls";
import { expect, type Page, test } from "@playwright/test";

const proxy = process.env.HAPM_PROXY!;

/** Asks HAProxy for a domain, and returns the status and which server answered. */
async function visit(domain: string, url = proxy) {
  const response = await new Promise<IncomingMessage>((resolve, reject) =>
    get(url, { headers: { host: domain }, agent: false }, resolve).on("error", reject),
  );
  const body = (await response.toArray()).join("");
  return { status: response.statusCode, server: /^Name: (.*)$/m.exec(body)?.[1] };
}

/** Makes a self-signed certificate, and returns the paths of its files. */
function selfSigned(...domains: string[]) {
  const dir = mkdtempSync(`${tmpdir()}/hapm-`);
  const [certificate, key] = [`${dir}/cert.pem`, `${dir}/key.pem`];
  const names = domains.map((d) => `DNS:${d}`).join(",");
  execFileSync("openssl", ["req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "60",
    "-subj", "/CN=test", "-addext", `subjectAltName=${names}`, "-out", certificate, "-keyout", key], { stdio: "pipe" });
  return { certificate, key };
}

/** The domains of the certificate that HAProxy shows for a name. */
const servedFor = (servername: string) =>
  new Promise<string | undefined>((resolve, reject) => {
    const [host, port] = process.env.HAPM_HTTPS!.split(":");
    const socket = connect({ host, port: Number(port), servername, rejectUnauthorized: false }, () => {
      resolve(socket.getPeerCertificate().subjectaltname);
      socket.destroy();
    }).on("error", reject);
  });

const shot = async (page: Page, name: string) => {
  if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/${name}.png`, fullPage: true });
};

test("from first run to restore", async ({ page }) => {
  const problems: string[] = [];
  page.on("pageerror", (e) => problems.push(e.message));
  page.on("console", (m) => m.type() === "error" && !m.text().startsWith("Failed to load resource") && problems.push(m.text()));

  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Set up HAPM" })).toBeVisible();
  await shot(page, "setup");
  await page.getByLabel("Setup token").fill("wrong");
  await page.getByLabel("User name").fill("me");
  await page.getByLabel("Password", { exact: true }).fill("correct horse");
  await page.getByRole("button", { name: "Create user" }).click();
  await expect(page.getByRole("alert")).toContainText("wrong setup token");
  await page.getByLabel("Setup token").fill(process.env.HAPM_TOKEN!);
  await page.getByRole("button", { name: "Create user" }).click();
  await expect(page.getByRole("heading", { name: "What do you want to put online?" })).toBeVisible();
  await shot(page, "welcome");

  const dialog = page.getByRole("dialog");
  const panel = page.getByRole("complementary");
  const toast = page.locator(".toast.done");
  const link = (name: string) => page.getByRole("link", { name, exact: true }).first();
  const block = (name: string) => page.locator(".node", { hasText: name });
  const settings = (name: string) => block(name).locator("button.face");
  const node = (name: string) => page.getByRole("button", { name, exact: true });
  /** Waits until HAProxy has the last change. */
  const live = async (text: string) => {
    await expect(toast).toContainText(text);
    await page.getByRole("button", { name: "Dismiss" }).click();
  };
  const newApp = async (name: string) => {
    await page.getByRole("button", { name: "New app" }).first().click();
    await dialog.getByLabel("Name").fill(name);
    await dialog.getByRole("button", { name: "Create app" }).click();
    await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
    await live(`Create app ${name}`);
  };

  // An app, its address, and a backend that grows out of the node.
  await newApp("Shop");
  await expect(page.getByRole("heading", { name: "How do people reach Shop?" })).toBeVisible();
  await shot(page, "first-frontend");
  await page.getByRole("button", { name: /^Web address/ }).click();
  await page.getByLabel("Domain").fill("not a domain!");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("alert")).toContainText("domain! is not a domain");
  await page.getByLabel("Domain").fill("App.test, *.app.test");
  await page.keyboard.press("Enter");
  await live("Add app.test");
  expect((await visit("app.test")).status).toBe(404);
  await node("Attach a backend to app.test").click();
  await shot(page, "draft-backend");
  await page.getByLabel("Backend", { exact: true }).fill("http://one/");
  await page.keyboard.press("Enter");
  await live("Connect app.test");
  await expect(block("one:80")).toContainText("Up");
  expect(await visit("app.test")).toEqual({ status: 200, server: "one" });

  // With a second backend, the load balancer appears.
  await node("Attach a backend to app.test").click();
  await page.getByLabel("Backend", { exact: true }).fill("one:80");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("alert")).toContainText("already here");
  await page.getByLabel("Backend", { exact: true }).fill("missing:80");
  await page.getByRole("button", { name: "Add", exact: true }).click();
  await live("Add missing:80");
  await expect(block("missing:80")).toContainText("Name not found");
  await expect(page.getByText("missing is not found")).toBeVisible();
  await page.getByRole("button", { name: /^Load balancing/ }).click();
  await panel.getByRole("radio", { name: /^Least connections/ }).check();
  await expect(page.locator(".hub .caption")).toHaveText("Least connections");
  await live("Balance app.test");
  await shot(page, "load-balancer");
  await page.keyboard.press("Escape");
  await expect(panel).toBeHidden();

  // A second address, linked by dragging its node onto the load balancer.
  await page.getByRole("button", { name: "Add frontend" }).click();
  await page.getByRole("menuitem", { name: /^Web address/ }).click();
  await page.getByLabel("Domain").fill("app.test");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("alert")).toContainText("app.test already belongs to Shop");
  await page.getByLabel("Domain").fill("second.test");
  await page.keyboard.press("Enter");
  await live("Add second.test");
  await page.waitForTimeout(1000); // until the blocks stand still
  const from = (await node("Attach a backend to second.test").boundingBox())!;
  const to = (await page.locator(".hub .face").boundingBox())!;
  await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
  await page.mouse.down();
  await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, { steps: 8 });
  await page.mouse.up();
  await live("Connect second.test");
  expect((await visit("second.test")).server).toBe("one");

  // One change to a backend counts for both, and a refused one stays in the field.
  await settings("missing:80").click();
  await panel.getByLabel("Address").fill("two:80");
  await panel.getByLabel("Address").press("Enter");
  await live("two:80");
  await expect(block("two:80")).toContainText("Up");
  await settings("one:80").click();
  await panel.getByText("Pause").click();
  await live("one:80");
  await expect(block("one:80")).toContainText("In maintenance");
  await shot(page, "backend");
  expect((await visit("app.test")).server).toBe("two");
  expect((await visit("second.test")).server).toBe("two");
  await panel.getByText("Active").click();
  await live("one:80");
  await page.getByRole("button", { name: /^Load balancing/ }).click();
  await panel.getByLabel("Health check path").fill("/health");
  await panel.getByLabel("Health check path").press("Enter");
  await live("Change the health check of app.test");
  await panel.getByLabel("Keep each visitor on one backend").check();
  await live("Keep visitors on one backend for app.test");
  await panel.getByText("More HAProxy lines").click();
  const lines = panel.getByLabel("Lines for this backend");
  await lines.fill("bind :99");
  await lines.blur();
  await expect(panel.getByRole("alert")).toContainText('line 1 of the advanced field: "bind" is not allowed');
  await expect(lines).toHaveValue("bind :99");
  await lines.fill("http-response set-status 201");
  await lines.blur();
  await live("Change the HAProxy lines of app.test");
  expect((await visit("app.test")).status).toBe(201);

  // Off, removed, and back again with undo.
  await settings("second.test").click();
  await panel.getByRole("switch", { name: "On" }).click();
  await live("second.test");
  expect((await visit("second.test")).status).toBe(404);
  await settings("app.test").first().click();
  await panel.getByRole("button", { name: "Remove frontend" }).click();
  await expect(toast).toContainText("Remove app.test, *.app.test");
  await expect(block("app.test")).toHaveCount(0);
  expect((await visit("app.test")).status).toBe(404);
  await toast.getByRole("button", { name: "Undo" }).click();
  await live("Undo: Remove app.test, *.app.test");
  expect((await visit("app.test")).status).toBe(201);
  await page.keyboard.press("Control+z");
  await live("second.test");
  expect((await visit("second.test")).status).toBe(201);

  // A tab that missed a change cannot take it back by accident.
  const tab = await page.context().newPage();
  await tab.goto(page.url());
  await expect(tab.locator(".node", { hasText: "two:80" })).toContainText("Up");
  await tab.route("**/api/v1/status", (route) => route.abort());
  await settings("two:80").click();
  await panel.getByText("Pause").click();
  await live("two:80");
  await tab.getByRole("button", { name: /^Load balancing/ }).click();
  await tab.getByRole("radio", { name: /^Round robin/ }).check();
  await expect(tab.locator(".toast.error")).toContainText("something else has changed in the meantime");
  await expect(tab.locator(".hub .caption")).toHaveText("Least connections");
  await tab.close();
  await expect(block("two:80")).toContainText("In maintenance");
  await panel.getByText("Active").click();
  await live("two:80");
  await page.keyboard.press("Escape");

  // A TCP port in the same app.
  await page.getByRole("button", { name: "Add frontend" }).click();
  await page.getByRole("menuitem", { name: /^TCP port/ }).click();
  await page.getByLabel("Port to open").fill("80");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("alert")).toContainText("Port 80 is for web addresses");
  await page.getByLabel("Port to open").fill("9000");
  await page.keyboard.press("Enter");
  await live("9000");
  await node("Attach a backend to Port 9000").click();
  await page.getByLabel("Backend", { exact: true }).fill("one:80");
  await page.keyboard.press("Enter");
  await live("Connect");
  expect((await visit("any", process.env.HAPM_TCP)).server).toBe("one");
  await expect(page.getByRole("img", { name: /^Requests over the last hour/ })).toBeVisible();
  await expect(page.getByRole("table").getByRole("row")).toHaveCount(4);
  await page.mouse.move(0, 0);
  await page.waitForTimeout(1000);
  await shot(page, "app");

  // A connection that is cut, and taken back.
  await page.locator(".wire .hit").last().dispatchEvent("click");
  await page.getByRole("button", { name: "Disconnect" }).click();
  await live("Disconnect");
  await expect(block("Port 9000")).toContainText("attach a backend");
  await page.getByRole("button", { name: "Undo" }).first().click();
  await live("Undo");
  await settings("Port 9000").click();
  await panel.getByLabel("Sends visitors to").selectOption("one:80, two:80");
  await live("Connect");
  await panel.getByLabel("Sends visitors to").selectOption({ index: 2 });
  await live("Connect");
  await page.keyboard.press("Escape");
  expect((await visit("any", process.env.HAPM_TCP)).server).toBe("one");

  // A moved block stays where it was put, also after a reload.
  await page.evaluate(() => scrollTo(0, 0));
  const place = async () => (await block("Port 9000").boundingBox())!;
  await page.waitForTimeout(1000);
  const before = await place();
  await page.mouse.move(before.x + 90, before.y + 12);
  await page.mouse.down();
  await page.mouse.move(before.x + 60, before.y + 42, { steps: 5 });
  const saved = page.waitForResponse((r) => r.url().endsWith("/layout"));
  await page.mouse.up();
  expect((await saved).status()).toBe(204);
  await page.reload();
  await expect(page.getByRole("button", { name: "Tidy up" })).toBeVisible();
  await page.getByRole("button", { name: "Tidy up" }).click();
  await expect(page.getByRole("button", { name: "Tidy up" })).toBeHidden();

  // An access list, and a redirect that it limits.
  await link("Access lists").click();
  await page.getByRole("button", { name: "Add access list" }).click();
  await dialog.getByLabel("Name", { exact: true }).fill("Office");
  await dialog.getByRole("button", { name: "Add address" }).click();
  await dialog.getByLabel("Address of rule 1").fill("198.51.100.0/24");
  await dialog.getByRole("button", { name: "Add user" }).click();
  await dialog.getByLabel("Name of user 1").fill("ann");
  await dialog.getByLabel("Password of user 1").fill("correct horse");
  await dialog.getByLabel("Allowed addresses need no password").check();
  await expect(dialog.getByRole("status")).toHaveText("Lets in 198.51.100.0/24, and everyone else with a password (ann).");
  await shot(page, "access-list");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  await newApp("Old site");
  await page.getByRole("button", { name: /^Web address/ }).click();
  await page.getByLabel("Domain").fill("old.test");
  await page.keyboard.press("Enter");
  await live("Add old.test");
  await settings("old.test").click();
  await panel.getByText("A redirect").click();
  await panel.getByLabel("Redirect to").fill("https://new.test");
  await panel.getByLabel("Redirect to").press("Enter");
  await live("old.test");
  await expect(block("old.test")).toContainText("To new.test");
  expect((await visit("old.test")).status).toBe(302);
  await panel.getByLabel("Who can use it").selectOption("Office");
  await live("old.test");
  expect((await visit("old.test")).status).toBe(401);
  await panel.getByLabel("Who can use it").selectOption("Everyone");
  await live("old.test");
  await shot(page, "redirect");

  // HTTPS with an uploaded certificate.
  await link("Certificates").click();
  await page.getByRole("button", { name: "Upload certificate" }).click();
  const pem = selfSigned("app.test", "*.app.test");
  await dialog.getByLabel("Certificate file").setInputFiles(pem.certificate);
  await dialog.getByLabel("Private key", { exact: true }).fill(readFileSync(pem.key, "utf8"));
  await dialog.getByRole("button", { name: "Upload" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Valid until")).toBeVisible();
  await link("Shop").click();
  await settings("second.test").click();
  await expect(panel.getByRole("option", { name: "app.test, *.app.test" })).toBeDisabled();
  await settings("app.test").first().click();
  await panel.getByLabel("Certificate").selectOption("app.test, *.app.test");
  await live("app.test");
  await expect(panel.getByText("Valid until")).toBeVisible();
  await shot(page, "https");
  await expect(page.getByRole("link", { name: "Open" })).toHaveAttribute("href", "https://app.test");
  expect(await servedFor("x.app.test")).toContain("DNS:app.test");
  expect((await visit("app.test")).status).toBe(308);

  // A Cloudflare account, and an automatic certificate from an authority that is down.
  await link("Certificates").click();
  await page.getByRole("button", { name: "Add Cloudflare account" }).click();
  await dialog.getByLabel("API token").fill("s3cr3t");
  await shot(page, "dns-account");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("button", { name: "Edit Cloudflare" })).toBeVisible();
  await link("Shop").click();
  await settings("second.test").click();
  await panel.getByLabel("Certificate").selectOption("New, from Let's Encrypt");
  await panel.getByLabel("How to prove").selectOption("DNS check with Cloudflare");
  await panel.getByLabel("How to prove").selectOption("HTTP check");
  await expect(panel.getByText("port 80 must be reachable")).toBeVisible();
  await panel.getByLabel("How to prove").selectOption("HTTPS check");
  await expect(panel.getByText("port 443 must be reachable")).toBeVisible();
  await panel.getByRole("button", { name: "Get certificate" }).click();
  await live("second.test");
  await expect(block("second.test")).toContainText("No certificate yet");
  expect((await visit("second.test")).status).toBe(201);
  await link("Certificates").click();
  await expect(page.getByText("The last attempt failed")).toBeVisible();
  await expect(page.getByText("Automatic, HTTPS check")).toBeVisible();
  await page.getByRole("button", { name: "Try again now" }).click();
  await expect(page.getByText("The last attempt failed")).toBeVisible();
  await shot(page, "certificates");

  // The history can go back further than one step.
  await link("History").click();
  await shot(page, "history");
  await page.getByRole("button", { name: "Go back to change 3", exact: true }).click();
  await dialog.getByRole("button", { name: "Go back" }).click();
  await expect(dialog).toBeHidden();
  await live("Roll back to change 3");
  expect(await visit("app.test")).toEqual({ status: 200, server: "one" });
  expect((await visit("second.test")).status).toBe(404);
  await page.getByRole("button", { name: "Undo the last change" }).click();
  await live("Undo: Roll back to change 3");
  expect((await visit("second.test")).status).toBe(201);

  await link("Apps").click();
  await expect(page.getByRole("listitem")).toHaveCount(2);
  await shot(page, "apps");

  // On a phone, the settings are a sheet below the map.
  await page.setViewportSize({ width: 390, height: 800 });
  const fits = async () => expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await fits();
  await shot(page, "apps-phone");
  await page.locator(".card", { hasText: "Shop" }).click();
  await settings("two:80").click();
  await expect(panel.getByLabel("Weight")).toBeVisible();
  await fits();
  await shot(page, "app-phone");
  await page.keyboard.press("Escape");
  await link("Certificates").click();
  await expect(page.getByRole("heading", { name: "Cloudflare accounts" })).toBeVisible();
  await fits();
  await page.setViewportSize({ width: 1280, height: 720 });

  // Deleting an app.
  await link("Old site").click();
  await page.getByRole("button", { name: "Delete app" }).click();
  await dialog.getByRole("button", { name: "Delete app" }).click();
  await expect(page.getByRole("heading", { name: "Apps" })).toBeVisible();
  await live("Delete app Old site");
  expect((await visit("old.test")).status).toBe(404);

  await link("Settings").click();
  await page.getByRole("button", { name: "Add user" }).click();
  await page.getByLabel("User name").fill("ann");
  await page.getByRole("dialog").getByLabel("Password").fill("correct horse");
  await page.getByRole("dialog").getByRole("button", { name: "Add user" }).click();
  await page.getByRole("button", { name: "Delete ann" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
  await expect(page.getByRole("button", { name: "Delete ann" })).toBeHidden();
  await expect(page.getByText("Delete user ann")).toBeVisible();

  await page.getByLabel("Password for the backup").fill("backup password");
  await page.getByLabel("Your own password").fill("correct horse");
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download backup" }).click();
  const backup = await (await download).path();

  await page.getByLabel("Current password").fill("correct horse");
  await page.getByLabel("New password").fill("battery staple");
  await page.getByRole("button", { name: "Change password" }).click();
  await expect(page.getByRole("status")).toHaveText("Password changed.");
  await shot(page, "settings");
  await page.getByRole("button", { name: "Log out" }).click();
  await page.getByLabel("User name").fill("me");
  await page.getByLabel("Password").fill("correct horse");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByRole("alert")).toContainText("wrong user name or password");
  await page.getByLabel("Password").fill("battery staple");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByRole("heading", { name: "Backup" })).toBeVisible();

  // The backup is from before the new password.
  await page.getByLabel("Backup file").setInputFiles(backup);
  await page.getByLabel("Password of the backup").fill("wrong password");
  await page.getByRole("button", { name: "Replace everything" }).click();
  await expect(page.getByRole("alert")).toContainText("the backup password is wrong");
  await page.getByLabel("Password of the backup").fill("backup password");
  await page.getByRole("button", { name: "Replace everything" }).click();
  await page.getByLabel("User name").fill("me", { timeout: 30_000 });
  await page.getByLabel("Password").fill("correct horse");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByText("Restore a backup")).toBeVisible();

  expect(problems).toEqual([]);
});
