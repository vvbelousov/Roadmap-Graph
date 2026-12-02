import type { Milestone, Project } from "./graph";

export function layoutTimeline(
  projects: Project[],
  milestones: Milestone[],
  xFor: (date: string) => number,
  width: number,
) {
  const groups = new Map(projects.map(p => [p.id, [] as Milestone[]]));
  for (const m of milestones) groups.get(m.project_id)?.push(m);
  const positions = new Map<string, { x: number; y: number; labelX: number }>();
  const lanes = new Map<string, { top: number; height: number }>();
  let top = 12;
  for (const project of projects) {
    const group = groups.get(project.id)!;
    group.sort((a, b) => a.planned_date.localeCompare(b.planned_date) || a.id.localeCompare(b.id));
    const occupied: number[] = [];
    for (const m of group) {
      const x = xFor(m.planned_date);
      const labelX = Math.min(x + 15, width - 152);
      const start = Math.min(x - 16, labelX);
      const end = Math.max(x + 20, labelX + 152);
      const available = occupied.findIndex(right => right <= start);
      const track = available < 0 ? occupied.length : available;
      occupied[track] = end;
      positions.set(m.id, { x, y: top + 56 + track * 94, labelX });
    }
    const height = 108 + Math.max(0, occupied.length - 1) * 94;
    lanes.set(project.id, { top, height });
    top += height + 10;
  }
  return { positions, lanes, groups, height: Math.max(440, top + 78) };
}

export function markerNeighbor(
  key: string, marker: Milestone, projects: Project[],
  groups: Map<string, Milestone[]>,
): Milestone | undefined {
  const same = groups.get(marker.project_id) || [];
  const index = same.findIndex(m => m.id === marker.id);
  if (key === "ArrowLeft") return same[index - 1];
  if (key === "ArrowRight") return same[index + 1];
  if (key === "Home") return same[0];
  if (key === "End") return same.at(-1);
  if (key !== "ArrowUp" && key !== "ArrowDown") return;
  const direction = key === "ArrowUp" ? -1 : 1;
  for (let lane = projects.findIndex(p => p.id === marker.project_id) + direction;
    lane >= 0 && lane < projects.length; lane += direction) {
    const group = groups.get(projects[lane].id)!;
    const target = Date.parse(marker.planned_date);
    if (group.length) {
      return group.reduce((nearest, m) =>
        Math.abs(Date.parse(m.planned_date) - target) < Math.abs(Date.parse(nearest.planned_date) - target)
          ? m : nearest,
      );
    }
  }
}
