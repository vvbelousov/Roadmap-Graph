<script lang="ts">
  let { api, lang, onchange }: {
    api: (path: string, method?: string, body?: unknown) => Promise<any>;
    lang: string;
    onchange: () => Promise<unknown>;
  } = $props();
  type AuditEvent = { id: number; actor: string; action: string; resource: string; resource_id: string; recorded_at: string };
  let t = $derived(lang === "ru" ? {
    heading: "Данные и история", export: "Экспорт графа", file: "Файл графа JSON", import: "Импортировать",
    confirm: "Импортировать граф в пустую рабочую область?", done: "Граф импортирован.",
    audit: "Загрузить историю изменений", more: "Более ранние изменения", empty: "Изменений пока нет.", time: "Время", actor: "Кто", change: "Действие", resource: "Объект",
  } : {
    heading: "Data and activity", export: "Export graph", file: "Graph JSON file", import: "Import graph",
    confirm: "Import the graph into an empty workspace?", done: "Graph imported.",
    audit: "Load activity", more: "Older activity", empty: "No changes yet.", time: "Time", actor: "Actor", change: "Change", resource: "Resource",
  });
  let audit = $state<AuditEvent[] | null>(null), hasOlder = $state(false);
  let files = $state<FileList>();
  let error = $state(""), notice = $state(""), busy = $state(false);
  async function act(importing: boolean, older = false) {
    const file = files?.[0];
    if (busy || (importing && (!file || !confirm(t.confirm)))) return;
    busy = true;
    error = "";
    notice = "";
    try {
      if (importing && file) {
        if (file.size > 32 * 1024 * 1024) throw Error(lang === "ru" ? "Файл больше 32 МиБ" : "File exceeds 32 MiB");
        await api("/graph/import", "POST", JSON.parse(await file.text()));
        notice = t.done;
        files = undefined;
        await onchange();
        if (audit === null) return;
      }
      const cursor = older ? audit?.at(-1)?.id : undefined;
      const events: AuditEvent[] = await api(cursor ? `/audit?before=${cursor}` : "/audit");
      audit = older ? [...(audit || []), ...events] : events;
      hasOlder = events.length === 100;
    } catch (e) {
      error = (e as Error).message;
    } finally {
      busy = false;
    }
  }
</script>

<section class="planning-panel" aria-label={t.heading}>
  <h2>{t.heading}</h2>
  <div class="planning-controls">
    <a href="/api/graph/export" download>{t.export}</a>
    <label>{t.file}<input type="file" accept=".json,application/json" bind:files /></label>
    <button onclick={() => act(true)} disabled={busy || !files?.length}>{t.import}</button>
  </div>
  <button onclick={() => act(false)} disabled={busy}>{t.audit}</button>
  {#if notice}<p role="status">{notice}</p>{/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if audit?.length}
    <table>
      <thead><tr><th>{t.time}</th><th>{t.actor}</th><th>{t.change}</th><th>{t.resource}</th></tr></thead>
      <tbody>{#each audit as item (item.id)}
        <tr>
          <td>{new Date(item.recorded_at).toLocaleString(lang)}</td><td>{item.actor}</td>
          <td>{item.action}</td><td title={item.resource_id}>{item.resource} · {item.resource_id.slice(0, 10)}</td>
        </tr>
      {/each}</tbody>
    </table>
    {#if hasOlder}<button onclick={() => act(false, true)} disabled={busy}>{t.more}</button>{/if}
  {:else if audit}<p>{t.empty}</p>{/if}
</section>
