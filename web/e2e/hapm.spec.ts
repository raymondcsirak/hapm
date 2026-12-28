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

test("from first run to rollback", async ({ page }) => {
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
  await expect(page.getByText("A host sends the visitors")).toBeVisible();
  await shot(page, "empty");

  // A host and its backend in one form. The address is pasted as a URL.
  const dialog = page.getByRole("dialog");
  await page.getByRole("button", { name: "Add host" }).click();
  await dialog.getByLabel("Domains").fill("App.test, *.app.test");
  await dialog.getByLabel("Address").fill("http://one:80/");
  await dialog.getByRole("button", { name: "Add server" }).click();
  await expect(dialog.getByLabel("Port").first()).toHaveValue("80");
  await dialog.getByLabel("Address").nth(1).fill("missing");
  await dialog.getByLabel("Port").nth(1).fill("80");
  await dialog.getByLabel("Load balancing").selectOption("Least connections");
  await shot(page, "add-host");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("link", { name: "app.test", exact: true })).toBeVisible();
  await expect(page.getByText("least connections")).toBeVisible();
  await expect(page.getByText("Up", { exact: true })).toBeVisible();
  await expect(page.getByText("Name not found")).toBeVisible();
  expect(await visit("app.test")).toEqual({ status: 200, server: "one" });

  // A refused change keeps the form open and says why.
  await page.getByRole("button", { name: "Add host" }).click();
  await dialog.getByLabel("Domains").fill("app.test");
  await dialog.getByLabel("Send traffic to").selectOption("app.test");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText('"app.test" is used twice');

  // A second host linked to the same backend.
  await dialog.getByLabel("Domains").fill("second.test");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  expect((await visit("second.test")).server).toBe("one");

  // Editing the shared backend changes both.
  await page.getByRole("link", { name: "Backends" }).click();
  await expect(page.getByText("Used by app.test, *.app.test, second.test")).toBeVisible();
  await expect(page.getByRole("button", { name: "Delete app.test" })).toBeDisabled();
  await page.getByRole("button", { name: "Edit app.test" }).click();
  await dialog.getByRole("button", { name: "Remove server 1" }).click();
  await dialog.getByLabel("Address").fill("two");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("two:80")).toBeVisible();
  expect((await visit("app.test")).server).toBe("two");
  expect((await visit("second.test")).server).toBe("two");
  await shot(page, "backends");

  await page.getByRole("link", { name: "Hosts" }).click();
  await page.getByRole("switch", { name: "second.test is on" }).click();
  await expect(page.getByRole("switch", { name: "second.test is on" })).not.toBeChecked();
  expect((await visit("second.test")).status).toBe(404);
  await page.getByRole("button", { name: "Delete app.test" }).click();
  await dialog.getByRole("button", { name: "Delete" }).click();
  await expect(dialog).toBeHidden();
  expect((await visit("app.test")).status).toBe(404);

  await page.getByRole("link", { name: "History" }).click();
  await expect(page.getByText("Delete host app.test, *.app.test")).toBeVisible();
  await shot(page, "history");
  await page.getByRole("button", { name: "Go back to change 2" }).click();
  await dialog.getByRole("button", { name: "Go back" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Roll back to change 2")).toBeVisible();
  expect((await visit("app.test")).server).toBe("one");
  expect((await visit("second.test")).server).toBe("one");

  await page.getByRole("link", { name: "Hosts" }).click();
  await expect(page.getByRole("switch", { name: "second.test is on" })).toBeChecked();
  await expect(page.getByText("Up", { exact: true })).toHaveCount(2);
  await shot(page, "hosts");
  await page.setViewportSize({ width: 390, height: 800 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await shot(page, "hosts-phone");
  await page.emulateMedia({ colorScheme: "dark" });
  await page.setViewportSize({ width: 1280, height: 720 });
  await shot(page, "hosts-dark");

  // A TCP service, and taking a server out.
  await page.emulateMedia({ colorScheme: "light" });
  await page.getByRole("link", { name: "TCP services" }).click();
  await page.getByRole("button", { name: "Add service" }).click();
  await dialog.getByLabel("Name", { exact: true }).fill("Raw");
  await dialog.getByLabel("Port").first().fill("80");
  await dialog.getByLabel("Address", { exact: true }).fill("one:80");
  await dialog.getByLabel("Address", { exact: true }).blur();
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("port 80 is for hosts");
  await dialog.getByLabel("Port").first().fill("9000");
  await shot(page, "add-service");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Port 9000")).toBeVisible();
  expect((await visit("any", process.env.HAPM_TCP)).server).toBe("one");
  await page.getByRole("link", { name: "Backends" }).click();
  await page.getByRole("button", { name: "Edit app.test" }).click();
  await dialog.getByLabel("Address").nth(1).fill("two");
  await dialog.getByLabel("Health check path").fill("/health");
  await dialog.getByLabel("Keep each visitor on one server").check();
  await shot(page, "edit-backend");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  const [first, second] = [page.getByLabel("State of one").first(), page.getByLabel("State of two")];
  await first.selectOption("Maintenance");
  await expect(page.locator(".maintenance")).toBeVisible();
  await expect(first).toBeEnabled();
  expect((await visit("app.test")).server).toBe("two");
  await second.selectOption("Drain");
  await expect(page.locator(".servers .drain")).toBeVisible();
  await shot(page, "server-states");
  await expect(first).toBeEnabled();
  await first.selectOption("Active");
  await expect(first).toBeEnabled();
  await second.selectOption("Active");
  await expect(second).toBeEnabled();
  expect((await visit("app.test")).status).toBe(200);
  await page.getByRole("link", { name: "Traffic" }).click();
  await expect(page.getByRole("img", { name: /^Requests: / })).toBeVisible();
  await expect(page.getByRole("rowheader", { name: "app.test, *.app.test" })).toBeVisible();
  await page.getByRole("link", { name: "Hosts" }).click();

  // A redirect, limited to other addresses at first.
  await page.getByRole("link", { name: "Access" }).click();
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
  await page.getByRole("link", { name: "Hosts" }).click();
  await page.getByRole("button", { name: "Add host" }).click();
  await dialog.getByLabel("Domains").fill("old.test");
  await dialog.getByLabel("Visitors get").selectOption("A redirect to another address");
  await dialog.getByLabel("Address", { exact: true }).fill("https://new.test");
  await dialog.getByLabel("Who can use it").selectOption("Office");
  await shot(page, "add-redirect");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Redirects to https://new.test")).toBeVisible();
  expect((await visit("old.test")).status).toBe(401);
  await page.getByRole("button", { name: "Edit old.test" }).click();
  await dialog.getByLabel("Who can use it").selectOption("Everyone");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  expect((await visit("old.test")).status).toBe(302);
  await shot(page, "hosts-redirect");
  await page.getByRole("link", { name: "Backends" }).click();
  await page.getByRole("button", { name: "Edit app.test" }).click();
  await dialog.getByText("More HAProxy lines").click();
  await dialog.getByLabel("Lines for this backend").fill("bind :99");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog.getByRole("alert")).toContainText('line 1 of the advanced field: "bind" is not allowed');
  await dialog.getByLabel("Lines for this backend").fill("http-response set-status 201");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  expect((await visit("app.test")).status).toBe(201);
  await page.getByRole("link", { name: "Hosts" }).click();

  // HTTPS with an uploaded certificate.
  await page.emulateMedia({ colorScheme: "light" });
  await page.getByRole("link", { name: "Certificates" }).click();
  await page.getByRole("button", { name: "Upload certificate" }).click();
  const pem = selfSigned("app.test", "*.app.test");
  await dialog.getByLabel("Certificate file").setInputFiles(pem.certificate);
  await dialog.getByLabel("Private key", { exact: true }).fill(readFileSync(pem.key, "utf8"));
  await dialog.getByRole("button", { name: "Upload" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Valid until")).toBeVisible();
  await page.getByRole("link", { name: "Hosts" }).click();
  await page.getByRole("button", { name: "Edit second.test" }).click();
  await expect(dialog.getByRole("option", { name: "app.test, *.app.test" })).toBeDisabled();
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await page.getByRole("button", { name: "Edit app.test" }).click();
  await dialog.getByLabel("HTTPS", { exact: true }).selectOption("app.test, *.app.test");
  await shot(page, "host-https");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("link", { name: "app.test", exact: true })).toHaveAttribute("href", "https://app.test");
  expect(await servedFor("x.app.test")).toContain("DNS:app.test");
  expect((await visit("app.test")).status).toBe(308);
  // Turning a host off and on keeps its settings.
  await page.getByRole("switch", { name: "app.test is on" }).click();
  await expect(page.getByRole("switch", { name: "app.test is on" })).not.toBeChecked();
  await page.getByRole("switch", { name: "app.test is on" }).click();
  await expect(page.getByRole("switch", { name: "app.test is on" })).toBeChecked();
  expect((await visit("app.test")).status).toBe(308);

  // A DNS account, and an automatic certificate from an authority that is down.
  await page.getByRole("link", { name: "Certificates" }).click();
  await page.getByRole("button", { name: "Add DNS account" }).click();
  await dialog.getByLabel("Provider").selectOption("Cloudflare");
  await dialog.getByLabel(/DNS:Edit/).fill("s3cr3t");
  await shot(page, "dns-account");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("CF_DNS_API_TOKEN")).toBeVisible();
  await page.getByRole("link", { name: "Hosts" }).click();
  await page.getByRole("button", { name: "Add host" }).click();
  await dialog.getByLabel("Domains").fill("*.auto.test");
  await dialog.getByLabel("Send traffic to").selectOption("app.test");
  await dialog.getByLabel("HTTPS", { exact: true }).selectOption("New certificate from Let's Encrypt");
  await expect(dialog.getByLabel("How to prove")).toHaveValue("1");
  await dialog.getByLabel("Domains").fill("auto.test");
  await dialog.getByLabel("How to prove").selectOption("HTTP check");
  await shot(page, "host-automatic");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("No certificate yet")).toBeVisible();
  expect((await visit("auto.test")).status).toBe(201);
  await shot(page, "hosts-https");
  await page.getByRole("link", { name: "Certificates" }).click();
  await expect(page.getByText("The last attempt failed")).toBeVisible();
  await page.getByRole("button", { name: "Try again now" }).click();
  await expect(page.getByText("The last attempt failed")).toBeVisible();
  await shot(page, "certificates");
  await page.setViewportSize({ width: 390, height: 800 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await shot(page, "certificates-phone");
  await page.setViewportSize({ width: 1280, height: 720 });

  await page.getByRole("link", { name: "Settings" }).click();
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
