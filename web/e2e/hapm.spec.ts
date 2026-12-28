import { get, type IncomingMessage } from "node:http";
import { expect, type Page, test } from "@playwright/test";

const proxy = process.env.HAPM_PROXY!;

/** Asks HAProxy for a domain, and returns the status and which server answered. */
async function visit(domain: string) {
  const response = await new Promise<IncomingMessage>((resolve, reject) =>
    get(proxy, { headers: { host: domain }, agent: false }, resolve).on("error", reject),
  );
  const body = (await response.toArray()).join("");
  return { status: response.statusCode, server: /^Name: (.*)$/m.exec(body)?.[1] };
}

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
  await page.getByLabel("Password").fill("correct horse");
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

  await page.getByRole("link", { name: "Account" }).click();
  await page.getByLabel("Current password").fill("correct horse");
  await page.getByLabel("New password").fill("battery staple");
  await page.getByRole("button", { name: "Change password" }).click();
  await expect(page.getByRole("status")).toHaveText("Password changed.");
  await shot(page, "account");
  await page.getByRole("button", { name: "Log out" }).click();
  await page.getByLabel("User name").fill("me");
  await page.getByLabel("Password").fill("correct horse");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByRole("alert")).toContainText("wrong user name or password");
  await page.getByLabel("Password").fill("battery staple");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByRole("heading", { name: "me", exact: true })).toBeVisible();

  expect(problems).toEqual([]);
});
