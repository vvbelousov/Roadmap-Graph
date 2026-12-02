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
  const upstream = await create("milestones", { title: "Inline upstream", project_id: project.id, planned_date: "2027-03-04", milestone_type: "release", status: "planned" });
  const outgoing = await create("dependencies", { prerequisite_milestone_id: a.id, dependent_milestone_id: b.id, dependency_type: "requires" });
  const incoming = await create("dependencies", { prerequisite_milestone_id: upstream.id, dependent_milestone_id: a.id, dependency_type: "requires" });
  await page.reload();
  await page.getByRole("button", { name: a.title, exact: true }).press("Enter");
  const details = page.getByRole("complementary", { name: "Milestone details" });
  const proposed = details.getByLabel("Proposed date", { exact: true });
  const preview = details.getByRole("button", { name: "Preview impact", exact: true });
  const apply = details.getByRole("button", { name: "Apply date", exact: true });
  const readDate = async () => (await (await page.request.get(`/api/milestones/${a.id}`)).json()).planned_date;

  const ghost = page.getByTestId("date-preview-marker");
  const marker = page.locator(`[data-id="${a.id}"] circle`).first();
  const savedLink = page.getByTestId("dependency-edge").and(page.locator(`[data-dependency-id="${outgoing.id}"]`));
  const links = page.getByTestId("preview-dependency");
  const originalX = await marker.getAttribute("cx");
  const originalPath = await savedLink.getAttribute("d");
  await expect(ghost).toHaveCount(0);
  await expect(proposed).toHaveValue(a.planned_date);
  await proposed.fill("2027-03-01");
  await preview.click();
  await expect(details.getByRole("heading", { name: "Cleared conflicts (1)" })).toBeVisible();
  expect(await readDate()).toBe(a.planned_date);
  await expect(ghost).toHaveAttribute("data-date", "2027-03-01");
  expect(Number(await ghost.getAttribute("cx"))).toBeLessThan(Number(originalX));
  await expect(marker).toHaveAttribute("cx", originalX!);
  await expect(savedLink).toHaveAttribute("d", originalPath!);
  await expect(links).toHaveCount(2);
  const movedLink = links.and(page.locator(`[data-dependency-id="${outgoing.id}"]`));
  await expect(movedLink).toHaveAttribute("data-effect", "better");
  expect(await movedLink.getAttribute("d")).not.toBe(originalPath);
  await expect(links.and(page.locator(`[data-dependency-id="${incoming.id}"]`))).toHaveAttribute("data-effect", "worse");

  await proposed.fill("2023-01-15");
  await expect(ghost).toHaveCount(0);
  await preview.click();
  await expect(ghost).toHaveAttribute("data-date", "2023-01-15");
  const previewX = Number(await ghost.getAttribute("cx"));
  expect(previewX).toBeGreaterThan(0);
  expect(previewX).toBeLessThan(Number(await page.locator("svg.timeline").getAttribute("width")));
  await details.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(ghost).toHaveCount(0);
  await expect(marker).toHaveAttribute("cx", originalX!);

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
  await expect(ghost).toHaveCount(0);
  await expect(apply).toHaveCount(0);
  expect(await readDate()).toBe(a.planned_date);

  await preview.click();
  await apply.click();
  await expect(details.getByRole("status")).toContainText("Dates saved.");
  await expect(ghost).toHaveCount(0);
  await expect(links).toHaveCount(0);
  await expect(marker).not.toHaveAttribute("cx", originalX!);
  await expect(details).toBeVisible();
  await expect(page.locator("svg.timeline")).toBeVisible();
  expect(await readDate()).toBe("2027-03-02");
});
