import { expect, ids, password, test } from "./console";

test("signs in with a password and a code", async ({ ui, page }) => {
  await ui.open("/hosts");
  await ui.field("User name").fill("admin");
  await ui.field("Password").fill("not-the-password");
  await ui.button("Continue").click();
  await expect(page.getByRole("alert")).toBeVisible();
  await ui.field("Password").fill(password);
  await ui.button("Continue").click();
  await ui.field("6-digit code").fill("000000");
  await ui.button("Sign in").click();
  // Back to the page that was asked for.
  await expect(ui.heading("Hosts")).toBeVisible();
  await ui.menu("Account: admin", "Sign out");
  await expect(ui.heading("Sign in")).toBeVisible();
});

test("a trusted device skips the code until it is forgotten", async ({ ui, page }) => {
  const enterPassword = async () => {
    await ui.field("User name").fill("admin");
    await ui.field("Password").fill(password);
    await ui.button("Continue").click();
  };
  await ui.open("/servers");
  await enterPassword();
  await ui.field("6-digit code").fill("000000");
  await expect(ui.check(/Trust this device for 30 days/)).not.toBeChecked();
  await ui.check(/Trust this device for 30 days/).check();
  await ui.button("Sign in").click();
  await ui.menu("Account: admin", "Sign out");

  await enterPassword();
  await expect(ui.heading("Servers")).toBeVisible();
  await ui.menu("Account: admin", "Your account");
  await ui.button("Forget trusted devices").click();
  await expect(ui.text("All your devices ask for a code")).toBeVisible();
  await ui.menu("Account: admin", "Sign out");

  await enterPassword();
  await expect(ui.heading("Enter your code")).toBeVisible();
  await expect(page.getByRole("alert")).toBeHidden();
});

test("a new user picks a password, sets up codes and saves recovery codes", async ({ ui, page }) => {
  await ui.enter("/users");
  await ui.button("New user").click();
  await ui.field("User name").fill("robin");
  await ui.choice(/^Operator/).check();
  await ui.field("Temporary password").fill(password);
  await ui.button("Create user").click();
  await expect(ui.row(/robin Operator Has not set up codes/)).toBeVisible();
  await ui.menu("Account: admin", "Sign out");

  await ui.field("User name").fill("robin");
  await ui.field("Password").fill(password);
  await ui.button("Continue").click();
  await ui.field("Temporary password").fill(password);
  await ui.field("New password").fill("a-better-password");
  await ui.button("Save password").click();

  await expect(page.getByRole("img", { name: "Scan this with your authenticator app" })).toBeVisible();
  await ui.field("6-digit code from the app").fill("000000");
  await ui.button("Turn on").click();
  await expect(ui.heading("Save your recovery codes")).toBeVisible();
  await ui.button("Go to the console").click();
  await expect(ui.heading("Save your recovery codes")).toBeVisible();
  await ui.check("I saved these codes somewhere safe").check();
  await ui.button("Go to the console").click();
  await expect(ui.button("Account: robin")).toBeVisible();
});

test("creates the first admin on a new control plane", async ({ ui, page }) => {
  // The mock is always set up, so its two setup answers are replaced.
  let needed = true;
  let sent: unknown;
  await page.route("**/api/v1/setup", async (route) => {
    if (route.request().method() === "GET") return route.fulfill({ json: { needed } });
    sent = route.request().postDataJSON();
    needed = false;
    return route.fulfill({ status: 201, json: {} });
  });
  await ui.open("/");
  await ui.field("Setup token").fill("token-from-log");
  await ui.field("User name").fill("first");
  await ui.field("New password").fill("long-enough-pw");
  await ui.button("Create account").click();
  await expect(ui.heading("Sign in")).toBeVisible();
  expect(sent).toEqual({ setup_token: "token-from-log", username: "first", password: "long-enough-pw" });
});

test("asks to sign in again when the session ends", async ({ ui, page }) => {
  await ui.enter("/servers");
  await expect(ui.heading("Servers")).toBeVisible();
  await page.context().clearCookies();
  await ui.open("/templates");
  await expect(ui.heading("Sign in")).toBeVisible();
});

test("shows each role only what it can do", async ({ ui, page }) => {
  await ui.enter(`/servers/${ids.lobby}`, "viewer");
  await expect(ui.heading("lobby")).toBeVisible();
  await expect(ui.button("Restart")).toBeHidden();
  for (const name of ["Logs", "Settings", "Files", "Users"]) await expect(ui.link(name)).toBeHidden();
  await ui.open("/users");
  await expect(ui.text("This page needs the admin role")).toBeVisible();

  await page.context().clearCookies();
  await ui.enter(`/servers/${ids.lobby}`, "operator");
  await expect(ui.button("Restart")).toBeEnabled();
  await expect(ui.link("Logs")).toHaveCount(2); // in the navigation and as a tab
  await expect(ui.link("Settings")).toBeHidden();
  await ui.open("/servers");
  await expect(ui.link("New server")).toBeHidden();
});

test("manages accounts", async ({ ui }) => {
  await ui.enter("/users");
  await ui.menu("Actions for viewer", "Change role");
  await ui.choice(/^Operator/).check();
  await ui.button("Save").click();
  await expect(ui.row(/^viewer Operator/)).toBeVisible();

  await ui.menu("Actions for viewer", "Reset sign-in");
  await ui.field("Temporary password").fill("temporary-pass");
  await ui.check(/lost their authenticator/).check();
  await ui.button("Reset").click();
  await expect(ui.row(/^viewer Operator Has not set up codes/)).toBeVisible();

  await ui.menu("Actions for viewer", "Turn off");
  await ui.button("Turn off").click();
  await expect(ui.row(/^viewer Operator Turned off/)).toBeVisible();
  await ui.menu("Actions for viewer", "Turn on");
  await expect(ui.text("viewer can sign in again")).toBeVisible();

  await ui.menu("Actions for viewer", "Delete");
  await ui.button("Delete user").click();
  await expect(ui.row(/^viewer/)).toBeHidden();
});

test("changes the own password", async ({ ui }) => {
  await ui.enter("/servers");
  await ui.menu("Account: admin", "Your account");
  await ui.field("Current password").fill(password);
  await ui.field("New password").fill("another-password");
  await ui.button("Change password").click();
  await expect(ui.text("Password changed.")).toBeVisible();
});

test("shows who did what", async ({ ui }) => {
  await ui.enter("/audit");
  await expect(ui.row(/Sign in admin/)).toHaveCount(1);
  await ui.field("Action").selectOption("Delete user");
  await expect(ui.text("Nothing matches")).toBeVisible();
});

test("shows what came of an action that took a while", async ({ ui }) => {
  await ui.enter("/hosts");
  await ui.button("Update agent").click();
  await ui.dialog("Update the agent on host-b?").getByRole("button", { name: "Update agent" }).click();
  await expect(ui.text("Updating the agent to 0.2.0-mock")).toBeVisible();
  await ui.link("Audit log").click();
  const update = ui.row(/^Update agent host-b admin/);
  await expect(update).toContainText("Running");
  await expect(update).toContainText("Done", { timeout: 10_000 }); // without loading the page again
  await ui.open("/servers");
  await ui.button("Restart lobby").click();
  await ui.dialog("Restart lobby?").getByRole("button", { name: "Restart" }).click();
  await ui.link("Audit log").click();
  await expect(ui.row(/^Restart server lobby admin/)).toContainText("Done", { timeout: 15_000 });
});
