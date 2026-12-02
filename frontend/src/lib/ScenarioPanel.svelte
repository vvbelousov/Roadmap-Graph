<script lang="ts">
  import type { Conflict, Milestone } from "./graph";

  type Change = { milestone_id: string; planned_date: string };
  type Review = {
    preview_token: string;
    dates: { milestone_id: string; original_date: string; proposed_date: string }[];
    new_conflicts: Conflict[];
    cleared_conflicts: Conflict[];
    changed_conflicts: { before: Conflict; after: Conflict }[];
  };
  let {
    api, milestones, lang, draft = $bindable(), onchange,
  }: {
    api: (path: string, method?: string, body?: unknown) => Promise<any>;
    milestones: Milestone[];
    lang: string;
    draft: { name: string; changes: Change[] };
    onchange: () => Promise<unknown>;
  } = $props();

  let t = $derived(lang === "ru" ? {
    heading: "Сценарии", name: "Название сценария", choose: "Добавить веху", add: "Добавить",
    remove: "Убрать", date: "Новая дата", preview: "Проверить сценарий", apply: "Применить даты",
    fresh: "Граф изменился. Проверьте сценарий ещё раз.", applied: "Даты сохранены.",
    added: "Новые конфликты", cleared: "Снятые конфликты", changed: "Изменившиеся конфликты",
    original: "Текущая дата", proposed: "Предложенная дата", milestone: "Веха", days: "дн.",
  } : {
    heading: "Scenarios", name: "Scenario name", choose: "Milestone to add", add: "Add",
    remove: "Remove", date: "New date", preview: "Preview scenario", apply: "Apply dates",
    fresh: "The graph changed. Preview the scenario again.", applied: "Dates saved.",
    added: "New conflicts", cleared: "Cleared conflicts", changed: "Changed conflicts",
    original: "Current date", proposed: "Proposed date", milestone: "Milestone", days: "days",
  });
  let selected = $state("");
  let review = $state<Review | null>(null);
  let busy = $state(false), error = $state(""), notice = $state("");
  let byID = $derived(new Map(milestones.map(m => [m.id, m])));
  let added = $derived(new Set(draft.changes.map(c => c.milestone_id)));
  const title = (id: string) => byID.get(id)?.title || id;
  const edge = (c: Conflict) => `${title(c.prerequisite_milestone_id)} → ${title(c.dependent_milestone_id)}`;
  function invalidate() {
    review = null;
    notice = "";
  }
  function add() {
    const m = byID.get(selected);
    if (!m || added.has(m.id)) return;
    draft.changes = [...draft.changes, { milestone_id: m.id, planned_date: m.planned_date }];
    selected = "";
    invalidate();
  }
  async function submit(apply: boolean) {
    if (busy) return;
    busy = true;
    error = "";
    try {
      const result = await api(apply ? "/scenarios/apply" : "/scenarios/preview", "POST", {
        name: draft.name,
        changes: draft.changes,
        ...(apply ? { preview_token: review?.preview_token } : {}),
      });
      if (apply) {
        draft = { name: "", changes: [] };
        invalidate();
        notice = t.applied;
        await onchange();
      } else {
        review = result;
      }
    } catch (e) {
      if ((e as {status?: number}).status === 409) {
        invalidate();
        error = t.fresh;
      } else {
        error = (e as Error).message;
      }
    } finally {
      busy = false;
    }
  }
</script>

<section class="settings planning-panel" aria-label={t.heading}>
  <h1>{t.heading}</h1>
  <fieldset disabled={busy}>
    <label>{t.name}<input bind:value={draft.name} maxlength="160" oninput={invalidate} /></label>
    <div class="planning-controls">
      <label>{t.choose}
        <select bind:value={selected}>
          <option value="">—</option>
          {#each milestones.filter(m => !added.has(m.id)) as m (m.id)}
            <option value={m.id}>{m.title} · {m.planned_date}</option>
          {/each}
        </select>
      </label>
      <button onclick={add} disabled={!selected}>{t.add}</button>
    </div>
    {#each draft.changes as change (change.milestone_id)}
      <div class="planning-controls">
        <label>{title(change.milestone_id)} · {t.date}
          <input type="date" bind:value={change.planned_date} onchange={invalidate} />
        </label>
        <button onclick={() => {
          draft.changes = draft.changes.filter(c => c.milestone_id !== change.milestone_id);
          invalidate();
        }}>{t.remove}</button>
      </div>
    {/each}
    <button onclick={() => submit(false)} disabled={!draft.name.trim() || !draft.changes.length || draft.changes.some(c => !c.planned_date)}>{t.preview}</button>
  </fieldset>
  {#if review}
    <table>
      <thead><tr><th>{t.milestone}</th><th>{t.original}</th><th>{t.proposed}</th></tr></thead>
      <tbody>{#each review.dates as change (change.milestone_id)}
        <tr><td>{title(change.milestone_id)}</td><td>{change.original_date}</td><td>{change.proposed_date}</td></tr>
      {/each}</tbody>
    </table>
    <h2>{t.added} ({review.new_conflicts.length})</h2>
    {#each review.new_conflicts as c}<p>{edge(c)} · {c.days} {t.days}</p>{/each}
    <h2>{t.cleared} ({review.cleared_conflicts.length})</h2>
    {#each review.cleared_conflicts as c}<p>{edge(c)} · {c.days} {t.days}</p>{/each}
    {#if review.changed_conflicts.length}
      <h2>{t.changed} ({review.changed_conflicts.length})</h2>
      {#each review.changed_conflicts as c}<p>{edge(c.after)} · {c.before.days} → {c.after.days} {t.days}</p>{/each}
    {/if}
    <button class="primary" onclick={() => submit(true)} disabled={busy}>{t.apply}</button>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if notice}<p role="status">{notice}</p>{/if}
</section>
