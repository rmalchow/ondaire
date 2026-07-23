<script>
  // Add/edit modal for a per-room alarm (scheduled playback). Used for both "Add"
  // (alarm null) and "Edit" (alarm = the AlarmView). The room is the group master
  // id this alarm targets. Media is either a saved stream preset or a folder of
  // local files ("playlist", optionally shuffled) picked from the room's library.
  import { setAlarm, deleteAlarm, getMedia } from "../lib/api.js";
  import { entriesFor, crumbs, parentDir, joinDir, filesUnder } from "../lib/tree.js";
  import { portal } from "../lib/portal.js";

  let { alarm = null, room, snapshot, onclose } = $props();

  const editing = !!alarm;

  // Days are stored 0=Sun..6=Sat (matching Go's time.Weekday); rendered Mon-first.
  const DAY_ORDER = [1, 2, 3, 4, 5, 6, 0];
  const DAY_LABEL = { 0: "Su", 1: "Mo", 2: "Tu", 3: "We", 4: "Th", 5: "Fr", 6: "Sa" };

  let days = $state(alarm?.days ? [...alarm.days] : [false, false, false, false, false, false, false]);
  let hour = $state(alarm?.hour ?? 7);
  let min = $state(alarm?.min ?? 0);
  let enabled = $state(alarm ? alarm.enabled : true);

  // Hour 0-23, minute in 5-minute steps. If an existing alarm's minute isn't a
  // multiple of 5 (e.g. set via the API), keep it selectable so an edit round-trip
  // doesn't silently move it.
  const hours = Array.from({ length: 24 }, (_, i) => i);
  const minuteSteps = Array.from({ length: 12 }, (_, i) => i * 5);
  const minuteOpts = $derived(
    minuteSteps.includes(Number(min)) ? minuteSteps : [...minuteSteps, Number(min)].sort((a, b) => a - b),
  );

  // Schedule mode: "weekly" (recurring on Days) or "once" (a single date+time,
  // which the server deletes after it fires). One-off uses a datetime-local input.
  let scheduleMode = $state(alarm?.date ? "once" : "weekly");
  let onceDT = $state(initOnce());
  function pad2(n) {
    return String(n).padStart(2, "0");
  }
  function initOnce() {
    if (alarm?.date) return `${alarm.date}T${pad2(alarm.hour ?? 0)}:${pad2(alarm.min ?? 0)}`;
    // Default a new one-off to the top of the next hour.
    const d = new Date(Date.now() + 60 * 60 * 1000);
    d.setMinutes(0, 0, 0);
    return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}T${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  }

  let mediaKind = $state(alarm?.media?.kind ?? "stream"); // "stream" | "playlist"
  let streamId = $state(alarm?.media?.streamId ?? "");
  let folder = $state(alarm?.media?.folder ?? "");
  let shuffle = $state(alarm?.media?.shuffle ?? false);

  let speakersMode = $state(alarm?.speakers?.mode ?? "asis"); // "asis" | "set"
  let speakerNodes = $state(new Set(alarm?.speakers?.nodes ?? []));

  let volumeMode = $state(alarm?.volume?.mode ?? "asis"); // "asis" | "set"
  let volPct = $state(alarm?.volume?.level != null ? Math.round(alarm.volume.level * 100) : 40);

  let busy = $state(false);

  const presets = $derived(snapshot?.streamPresets ?? []);
  // Speakers to offer: every node except the room master (which always masters its
  // own group). ESP32/playback nodes can be auto-joined; full nodes are shown but
  // the server can only group playback nodes remotely.
  const nodes = $derived((snapshot?.nodes ?? []).filter((n) => n.id !== room));

  // --- folder picker (playlist media) ---
  let files = $state([]);
  let mediaLoaded = $state(false);
  let dir = $state(alarm?.media?.folder ?? "");
  const view = $derived(entriesFor(files, dir));
  const trail = $derived(crumbs(dir));

  // Load the room's library once, the first time the Playlist tab is shown.
  $effect(() => {
    if (mediaKind !== "playlist" || !room || mediaLoaded) return;
    mediaLoaded = true;
    getMedia(room)
      .then((list) => (files = Array.isArray(list) ? list : Array.isArray(list?.files) ? list.files : []))
      .catch(() => (files = []));
  });

  function toggleDay(i) {
    days[i] = !days[i];
  }
  function toggleSpeaker(id) {
    const next = new Set(speakerNodes);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    speakerNodes = next;
  }

  const streamValid = $derived(mediaKind !== "stream" || streamId !== "");
  const onceValid = $derived(scheduleMode !== "once" || /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/.test(onceDT));
  const canSave = $derived(streamValid && onceValid && !busy);

  function buildMedia() {
    if (mediaKind === "stream") return { kind: "stream", streamId };
    return { kind: "playlist", folder, shuffle };
  }

  async function save() {
    if (!canSave) return;
    busy = true;
    // Resolve the schedule: a one-off contributes a date + time and no weekday
    // rule; weekly contributes the day flags + the hour/minute selects.
    let date = "";
    let h = Number(hour);
    let m = Number(min);
    let dayFlags = days;
    if (scheduleMode === "once") {
      const [dpart, tpart] = onceDT.split("T");
      const [hh, mm] = (tpart || "0:0").split(":");
      date = dpart;
      h = Number(hh);
      m = Number(mm);
      dayFlags = [false, false, false, false, false, false, false];
    }
    try {
      await setAlarm(room, {
        id: alarm?.id,
        room,
        enabled,
        date,
        // Capture the browser's zone so the schedule means local wall-clock time
        // regardless of the server's timezone.
        tz: Intl.DateTimeFormat().resolvedOptions().timeZone || "",
        days: dayFlags,
        hour: h,
        min: m,
        media: buildMedia(),
        speakers: speakersMode === "set" ? { mode: "set", nodes: [...speakerNodes] } : { mode: "asis" },
        volume: volumeMode === "set" ? { mode: "set", level: volPct / 100 } : { mode: "asis" },
      });
      onclose?.();
    } catch {
      busy = false; // toast already shown by api layer; keep modal open
    }
  }

  async function remove() {
    if (!editing || busy) return;
    busy = true;
    try {
      await deleteAlarm(room, alarm.id);
      onclose?.();
    } catch {
      busy = false;
    }
  }

  function onKey(e) {
    if (e.key === "Escape") onclose?.();
  }
  const pad = (n) => String(n).padStart(2, "0");
</script>

<svelte:window onkeydown={onKey} />

<div
  class="backdrop"
  use:portal
  role="button"
  tabindex="-1"
  aria-label="close"
  onclick={() => onclose?.()}
  onkeydown={(e) => (e.key === "Enter" || e.key === " ") && onclose?.()}
>
  <div
    class="dialog"
    role="dialog"
    aria-modal="true"
    aria-label={editing ? "Edit alarm" : "Add alarm"}
    onclick={(e) => e.stopPropagation()}
    onkeydown={(e) => e.stopPropagation()}
  >
    <div class="head row">
      <h3>{editing ? "Edit alarm" : "Add alarm"}</h3>
      <span class="spacer"></span>
      <label class="enable" title="enable this alarm">
        <input type="checkbox" bind:checked={enabled} />
        <span>{enabled ? "Enabled" : "Disabled"}</span>
      </label>
    </div>

    <!-- schedule: weekly (day toggles + time) or one-off (date+time picker) -->
    <div class="field">
      <span class="lbl">Schedule</span>
      <div class="seg row">
        <button type="button" class="seg-btn" class:on={scheduleMode === "weekly"} onclick={() => (scheduleMode = "weekly")}>Repeat weekly</button>
        <button type="button" class="seg-btn" class:on={scheduleMode === "once"} onclick={() => (scheduleMode = "once")}>One-off</button>
      </div>
    </div>

    {#if scheduleMode === "weekly"}
      <div class="field">
        <span class="lbl">Repeat</span>
        <div class="days">
          {#each DAY_ORDER as i (i)}
            <button
              type="button"
              class="day"
              class:on={days[i]}
              onclick={() => toggleDay(i)}
              aria-pressed={days[i]}
            >{DAY_LABEL[i]}</button>
          {/each}
        </div>
      </div>

      <div class="field">
        <span class="lbl">Time</span>
        <div class="row time">
          <select class="tsel" bind:value={hour} aria-label="hour">
            {#each hours as h (h)}<option value={h}>{pad(h)}</option>{/each}
          </select>
          <span class="colon">:</span>
          <select class="tsel" bind:value={min} aria-label="minute">
            {#each minuteOpts as m (m)}<option value={m}>{pad(m)}</option>{/each}
          </select>
        </div>
      </div>
    {:else}
      <div class="field">
        <span class="lbl">When</span>
        <input class="dtsel" type="datetime-local" bind:value={onceDT} aria-label="date and time" />
        <span class="muted small">Plays once, then removes itself.</span>
      </div>
    {/if}

    <!-- media -->
    <div class="field">
      <span class="lbl">Media</span>
      <div class="seg row">
        <button type="button" class="seg-btn" class:on={mediaKind === "stream"} onclick={() => (mediaKind = "stream")}>Stream</button>
        <button type="button" class="seg-btn" class:on={mediaKind === "playlist"} onclick={() => (mediaKind = "playlist")}>Playlist</button>
      </div>

      {#if mediaKind === "stream"}
        {#if presets.length === 0}
          <div class="empty">No saved streams — add one in the Streams tab first.</div>
        {:else}
          <select bind:value={streamId} aria-label="stream preset">
            <option value="" disabled>Choose a stream…</option>
            {#each presets as p (p.id)}
              <option value={p.id}>{p.name}</option>
            {/each}
          </select>
        {/if}
      {:else}
        <div class="picker">
          <div class="crumbs row wrap">
            {#each trail as c, i (c.dir)}
              {#if i > 0}<span class="crumb-sep">/</span>{/if}
              {#if i === trail.length - 1}
                <span class="crumb here">{c.name}</span>
              {:else}
                <button type="button" class="crumb link" onclick={() => (dir = c.dir)}>{c.name}</button>
              {/if}
            {/each}
          </div>
          <div class="folder-list">
            {#if dir !== ""}
              <button type="button" class="folder-row up" onclick={() => (dir = parentDir(dir))}>
                <span class="glyph">▸</span><span>..</span>
              </button>
            {/if}
            {#if view.folders.length === 0}
              <div class="empty">No sub-folders here.</div>
            {:else}
              {#each view.folders as f (f.name)}
                <button type="button" class="folder-row" onclick={() => (dir = joinDir(dir, f.name))}>
                  <span class="glyph">📁</span>
                  <span class="fname">{f.name}</span>
                  <span class="muted small">{f.count} file{f.count === 1 ? "" : "s"}</span>
                </button>
              {/each}
            {/if}
          </div>
          <div class="row wrap pick-actions">
            <button type="button" class="btn" onclick={() => (folder = dir)}>Use this folder</button>
            <span class="chosen">
              Selected: <strong>{folder === "" ? "entire library" : folder}</strong>
              <span class="muted small">({filesUnder(files, folder).length} tracks)</span>
            </span>
          </div>
          <label class="chk">
            <input type="checkbox" bind:checked={shuffle} />
            <span>Shuffle</span>
          </label>
        </div>
      {/if}
    </div>

    <!-- speakers -->
    <div class="field">
      <span class="lbl">Speakers</span>
      <div class="seg row">
        <button type="button" class="seg-btn" class:on={speakersMode === "asis"} onclick={() => (speakersMode = "asis")}>Leave as is</button>
        <button type="button" class="seg-btn" class:on={speakersMode === "set"} onclick={() => (speakersMode = "set")}>Join a set</button>
      </div>
      {#if speakersMode === "set"}
        {#if nodes.length === 0}
          <div class="empty">No other speakers on the network.</div>
        {:else}
          <div class="node-list">
            {#each nodes as n (n.id)}
              <label class="chk">
                <input type="checkbox" checked={speakerNodes.has(n.id)} onchange={() => toggleSpeaker(n.id)} />
                <span class="fname">{n.name || n.id.slice(0, 8)}</span>
                {#if !n.playbackNode}<span class="muted small" title="full node — cannot be auto-grouped">⚠</span>{/if}
              </label>
            {/each}
          </div>
        {/if}
      {/if}
    </div>

    <!-- volume -->
    <div class="field">
      <span class="lbl">Volume</span>
      <div class="seg row">
        <button type="button" class="seg-btn" class:on={volumeMode === "asis"} onclick={() => (volumeMode = "asis")}>Leave as is</button>
        <button type="button" class="seg-btn" class:on={volumeMode === "set"} onclick={() => (volumeMode = "set")}>Set to</button>
      </div>
      {#if volumeMode === "set"}
        <div class="row vol">
          <input type="range" min="0" max="100" step="1" bind:value={volPct} aria-label="volume" />
          <span class="volpct">{volPct}%</span>
        </div>
      {/if}
    </div>

    <div class="actions row wrap">
      {#if editing}
        <button class="btn btn-danger" onclick={remove} disabled={busy}>Delete</button>
      {/if}
      <span class="spacer"></span>
      <button class="btn" onclick={() => onclose?.()} disabled={busy}>Cancel</button>
      <button class="btn btn-accent" onclick={save} disabled={!canSave}>Save</button>
    </div>
  </div>
</div>

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    background: rgba(0, 0, 0, 0.55);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 100;
    border: none;
  }
  .dialog {
    background: var(--bg);
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 18px;
    width: min(560px, 94vw);
    max-height: 90vh;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 12px;
    box-shadow: 0 8px 32px rgba(0, 0, 0, 0.4);
  }
  h3 {
    margin: 0;
  }
  .head {
    align-items: center;
  }
  .spacer {
    flex: 1;
  }
  .enable {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 13px;
    color: var(--muted);
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .lbl {
    font-size: 12px;
    color: var(--muted);
  }
  .row {
    display: flex;
    gap: 8px;
    align-items: center;
  }
  .wrap {
    flex-wrap: wrap;
  }
  .muted {
    color: var(--muted);
  }
  .small {
    font-size: 12px;
  }
  .empty {
    color: var(--muted);
    font-size: 13px;
    padding: 4px 0;
  }

  /* day toggles */
  .days {
    display: flex;
    gap: 6px;
    flex-wrap: wrap;
  }
  .day {
    width: 38px;
    height: 34px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--panel-2);
    color: var(--muted);
    font: inherit;
    cursor: pointer;
    transition: all 0.15s ease;
  }
  .day:hover {
    color: var(--fg);
  }
  .day.on {
    background: var(--accent);
    border-color: var(--accent);
    color: var(--bg);
  }

  /* time */
  .time {
    gap: 6px;
  }
  .tsel {
    font: inherit;
    font-variant-numeric: tabular-nums;
    padding: 6px 10px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--panel-2);
    color: var(--fg);
    cursor: pointer;
  }
  .tsel:hover {
    border-color: var(--accent);
  }
  .colon {
    font-weight: 600;
    font-size: 1.1em;
  }
  .dtsel {
    font: inherit;
    font-variant-numeric: tabular-nums;
    padding: 6px 10px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--panel-2);
    color: var(--fg);
    cursor: pointer;
    width: fit-content;
    color-scheme: light dark;
  }
  .dtsel:hover {
    border-color: var(--accent);
  }

  /* segmented toggle */
  .seg {
    gap: 0;
    border: 1px solid var(--border);
    border-radius: 8px;
    overflow: hidden;
    width: fit-content;
  }
  .seg-btn {
    background: var(--panel-2);
    border: none;
    padding: 6px 14px;
    font: inherit;
    color: var(--muted);
    cursor: pointer;
  }
  .seg-btn + .seg-btn {
    border-left: 1px solid var(--border);
  }
  .seg-btn.on {
    background: var(--accent);
    color: var(--bg);
  }

  select {
    font: inherit;
  }

  /* folder picker */
  .picker {
    display: flex;
    flex-direction: column;
    gap: 8px;
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 10px;
  }
  .folder-list {
    display: flex;
    flex-direction: column;
    gap: 4px;
    max-height: 180px;
    overflow-y: auto;
  }
  .folder-row {
    display: flex;
    align-items: center;
    gap: 8px;
    background: none;
    border: none;
    padding: 4px 2px;
    font: inherit;
    color: var(--fg);
    text-align: left;
    cursor: pointer;
    border-radius: 6px;
  }
  .folder-row:hover {
    color: var(--accent);
    background: color-mix(in srgb, var(--fg) 6%, transparent);
  }
  .fname {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pick-actions {
    align-items: center;
  }
  .chosen {
    font-size: 13px;
  }
  .chk {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    font-size: 13px;
    cursor: pointer;
  }

  /* custom checkbox: a rounded box that fills with the accent + a drawn tick
     when checked. Applies to every checkbox in the modal (enable, shuffle,
     speaker rows) so they read as one control family with the day toggles. */
  .dialog input[type="checkbox"] {
    appearance: none;
    -webkit-appearance: none;
    flex: 0 0 auto;
    width: 18px;
    height: 18px;
    margin: 0;
    border: 1px solid var(--border);
    border-radius: 5px;
    background: var(--panel-2);
    cursor: pointer;
    position: relative;
    transition: background 0.15s ease, border-color 0.15s ease;
  }
  .dialog input[type="checkbox"]:hover {
    border-color: var(--accent);
  }
  .dialog input[type="checkbox"]:checked {
    background: var(--accent);
    border-color: var(--accent);
  }
  .dialog input[type="checkbox"]:checked::after {
    content: "";
    position: absolute;
    left: 5px;
    top: 2px;
    width: 4px;
    height: 8px;
    border: solid var(--bg);
    border-width: 0 2px 2px 0;
    transform: rotate(45deg);
  }
  .dialog input[type="checkbox"]:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }

  .node-list {
    display: flex;
    flex-direction: column;
    gap: 4px;
    max-height: 160px;
    overflow-y: auto;
  }

  .vol {
    align-items: center;
  }
  .vol input[type="range"] {
    flex: 1;
  }
  .volpct {
    width: 44px;
    text-align: right;
    font-variant-numeric: tabular-nums;
  }

  .actions {
    margin-top: 4px;
    align-items: center;
  }
  .btn-danger {
    border-color: var(--danger, #c0392b);
    color: var(--danger, #c0392b);
  }
  .crumb-sep {
    color: var(--muted);
  }
  .crumb.here {
    color: var(--fg);
  }
  .crumb.link {
    background: none;
    border: none;
    color: var(--accent);
    cursor: pointer;
    font: inherit;
    padding: 0;
  }
</style>
