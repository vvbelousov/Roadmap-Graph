import { expect, test } from "@playwright/test";

test("review and apply two dates, then view audit and export", async ({ page }) => {
  const password = process.env.ROADMAP_TEST_PASSWORD;
  test.skip(!password, "Run against a disposable Roadmap Graph instance.");
  await page.goto("/");
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: /^Sign in/ }).click();
  await expect(page.getByRole("button", { name: "Scenarios" })).toBeVisible();
  const session = await (await page.request.get("/api/auth/session")).json();
  const headers = { "X-CSRF-Token": session.csrf_token };
  const create = async (endpoint: string, data: object) => {
    const response = await page.request.post(`/api/${endpoint}`, { data, headers });
    expect(response.status()).toBe(201);
    return response.json();
  };
  const project = await create("projects", { name: "Scenario fixture", slug: "scenario-fixture", color: "#5791dc" });
  const a = await create("milestones", { title: "Scenario A", project_id: project.id, planned_date: "2027-03-10", milestone_type: "release", status: "planned" });
  const b = await create("milestones", { title: "Scenario B", project_id: project.id, planned_date: "2027-03-05", milestone_type: "release", status: "planned" });
  await create("dependencies", { prerequisite_milestone_id: a.id, dependent_milestone_id: b.id, dependency_type: "requires" });
  await page.reload();
  await page.getByRole("button", { name: "Scenarios" }).click();
  await page.getByLabel("Scenario name").fill("March rollout");
  for (const [m, date] of [[a, "2027-03-01"], [b, "2027-03-12"]] as const) {
    await page.getByLabel("Milestone to add").selectOption(m.id);
    await page.getByRole("button", { name: "Add", exact: true }).click();
    await page.getByLabel(`${m.title} · New date`).fill(date);
  }
  await page.getByRole("button", { name: "Preview scenario" }).click();
  await expect(page.getByRole("heading", { name: "Cleared conflicts (1)" })).toBeVisible();
  expect((await (await page.request.get(`/api/milestones/${a.id}`)).json()).planned_date).toBe("2027-03-10");
  await page.getByRole("button", { name: "Apply dates" }).click();
  await expect(page.getByRole("status")).toContainText("Dates saved.");
  expect((await (await page.request.get(`/api/milestones/${b.id}`)).json()).planned_date).toBe("2027-03-12");
  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("button", { name: "Load activity" }).click();
  await expect(page.getByRole("cell", { name: "shared", exact: true }).first()).toBeVisible();
  const download = page.waitForEvent("download");
  await page.getByRole("link", { name: "Export graph" }).click();
  expect((await download).suggestedFilename()).toBe("roadmap-graph.json");
});

test("milestone details previews and applies a date without leaving the graph", async ({ page }) => {
  const password = process.env.ROADMAP_TEST_PASSWORD;
  test.skip(!password, "Run against a disposable Roadmap Graph instance.");
  await page.goto("/");
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: /^Sign in/ }).click();
  await expect(page.getByRole("button", { name: "Scenarios" })).toBeVisible();

  const session = await (await page.request.get("/api/auth/session")).json();
  const headers = { "X-CSRF-Token": session.csrf_token };
  const create = async (endpoint: string, data: object) => {
    const response = await page.request.post(`/api/${endpoint}`, { data, headers });
    expect(response.status()).toBe(201);
    return response.json();
  };
  const project = await create("projects", { name: "Inline review fixture", slug: "inline-review", color: "#5791dc" });
  const a = await create("milestones", { title: "Inline prerequisite", project_id: project.id, planned_date: "2027-03-10", milestone_type: "release", status: "planned" });
  const b = await create("milestones", { title: "Inline dependent", project_id: project.id, planned_date: "2027-03-05", milestone_type: "release", status: "planned" });
  await create("dependencies", { prerequisite_milestone_id: a.id, dependent_milestone_id: b.id, dependency_type: "requires" });
  await page.reload();
  await page.getByRole("button", { name: a.title, exact: true }).press("Enter");
  const details = page.getByRole("complementary", { name: "Milestone details" });
  const proposed = details.getByLabel("Proposed date", { exact: true });
  const preview = details.getByRole("button", { name: "Preview impact", exact: true });
  const apply = details.getByRole("button", { name: "Apply date", exact: true });
  const readDate = async () => (await (await page.request.get(`/api/milestones/${a.id}`)).json()).planned_date;

  await expect(proposed).toHaveValue(a.planned_date);
  await proposed.fill("2027-03-01");
  await preview.click();
  await expect(details.getByRole("heading", { name: "Cleared conflicts (1)" })).toBeVisible();
  expect(await readDate()).toBe(a.planned_date);

  await proposed.fill("2027-03-02");
  await expect(apply).toHaveCount(0);
  await preview.click();
  const concurrentEdit = await page.request.patch(`/api/milestones/${b.id}`, {
    headers, data: { revision: b.revision, title: "Renamed dependent" },
  });
  expect(concurrentEdit.status()).toBe(200);
  await apply.click();
  await expect(details.getByRole("alert")).toContainText("Preview the scenario again");
  await expect(proposed).toHaveValue("2027-03-02");
  await expect(apply).toHaveCount(0);
  expect(await readDate()).toBe(a.planned_date);

  await preview.click();
  await apply.click();
  await expect(details.getByRole("status")).toContainText("Dates saved.");
  await expect(details).toBeVisible();
  await expect(page.locator("svg.timeline")).toBeVisible();
  expect(await readDate()).toBe("2027-03-02");
});
