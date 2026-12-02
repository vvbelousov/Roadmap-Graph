import { expect, test } from "@playwright/test";

const projectCount = 30;
const projects = Array.from({ length: projectCount }, (_, index) => ({
  id: `dense-p${index}`, name: `Project ${index}`, slug: `dense-p${index}`,
  description: "", color: "#5791dc", icon: "", sort_order: index,
}));
const milestones = projects.flatMap((p, index) =>
  Array.from({ length: 10 }, (_, slot) => ({
    id: `dense-${index}-${slot}`, project_id: p.id,
    title: `Release ${index} ${slot}`, description: "", version: `v${slot}`,
    planned_date: `2027-${String(Math.floor(slot / 2) * 2 + 1).padStart(2, "0")}-15`,
    completed_date: "", milestone_type: "release", status: "planned",
    owner: "", external_url: "", revision: 1,
  })),
);
const dependencies = Array.from({ length: 500 }, (_, index) => {
  const offset = index < 280 ? 1 : 17;
  const from = index < 280 ? index : index - 280;
  return {
    id: `edge-${index}`, prerequisite_milestone_id: milestones[from].id,
    dependent_milestone_id: milestones[from + offset].id,
    dependency_type: index % 4 === 0 ? "related_to" : "requires",
  };
});

test("dense timeline keeps links visible and measures input to paint", async ({ page }) => {
  test.setTimeout(60_000);
  const password = process.env.ROADMAP_TEST_PASSWORD;
  test.skip(!password, "Run against a disposable Roadmap Graph instance.");
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.route("**/api/graph", route => route.fulfill({
    json: { projects, milestones, dependencies },
  }));
  await page.goto("/");
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: /^Sign in/ }).click();
  await expect(page.getByTestId("milestone")).toHaveCount(300);
  await expect(page.getByTestId("dependency-edge")).toHaveCount(500);

  const readings = await page.evaluate(async () => {
    const marker = document.querySelector<SVGGElement>('[data-id="dense-0-0"]')!;
    const search = document.querySelector<HTMLInputElement>(".top-search input")!;
    const zoom = document.querySelector<HTMLSelectElement>('select[aria-label="View"]')!;
    const svg = document.querySelector("svg.timeline")!;
    const paint = () => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
    const measure = async (label: string, dispatch: () => void, check: () => boolean) => {
      const start = performance.now();
      dispatch();
      await paint();
      if (!check()) throw new Error(`${label} did not update the rendered timeline`);
      return performance.now() - start;
    };
    const values: Record<string, number[]> = { hover: [], filter: [], fit: [], zoom: [] };
    const changeZoom = (value: string) => {
      zoom.value = value;
      zoom.dispatchEvent(new Event("change", { bubbles: true }));
    };
    changeZoom("year");
    await paint();
    for (let i = 0; i < 16; i++) {
      values.hover.push(await measure("hover",
        () => marker.dispatchEvent(new MouseEvent("mouseenter")),
        () => !!svg.querySelector('[data-highlighted="true"]')));
      marker.dispatchEvent(new MouseEvent("mouseleave"));
      await paint();
      values.filter.push(await measure("filter", () => {
        search.value = "Release 0 ";
        search.dispatchEvent(new Event("input", { bubbles: true }));
      }, () => svg.querySelectorAll('[data-testid="milestone"]').length === 10));
      search.value = "";
      search.dispatchEvent(new Event("input", { bubbles: true }));
      await paint();
      const lastWidth = svg.getAttribute("width");
      values.fit.push(await measure("fit", () => changeZoom("fit"), () => svg.getAttribute("width") !== lastWidth));
      const fitWidth = svg.getAttribute("width");
      values.zoom.push(await measure("zoom", () => changeZoom("year"), () => svg.getAttribute("width") !== fitWidth));
    }
    const percentile = (samples: number[]) =>
      Math.round([...samples].sort((a, b) => a - b)[Math.ceil(samples.length * 0.95) - 1] * 10) / 10;
    return Object.fromEntries(Object.entries(values).map(([name, values]) => [name, percentile(values)]));
  });
  console.log("Dense timeline p95 (ms, two animation frames):", JSON.stringify(readings));
  await test.info().attach("dense-timeline-p95", { contentType: "application/json", body: JSON.stringify(readings) });
  if (process.env.ROADMAP_DENSE_BASELINE === "1") return;

  // Timing budgets belong to a documented reference machine, not shared CI.
  if (process.env.ROADMAP_ENFORCE_DENSE_BUDGET === "1") {
    expect(readings.hover).toBeLessThanOrEqual(100);
    expect(readings.filter).toBeLessThanOrEqual(100);
  }
  const first = page.locator('[data-id="dense-0-0"]');
  const sameDate = page.locator('[data-id="dense-0-1"]');
  const markerY = (id: string) => page.locator(`[data-id="${id}"] circle`).first().getAttribute("cy");
  expect(await markerY("dense-0-0")).not.toBe(await markerY("dense-0-1"));
  await first.focus();
  await first.press("ArrowRight");
  await expect(sameDate).toBeFocused();
  await sameDate.press("Enter");
  await expect(page.getByRole("complementary", { name: "Milestone details" })).toContainText("Release 0 1");
  await expect(page.getByTestId("dependency-edge")).toHaveCount(500);
});
