<script>
  // Inline media browser for a room card (J arch §4): plays a source into THIS room
  // (its master sources it directly). Three clearly-separated source types — Local
  // files (tree), Stream URL, Line-in — each gated on the master's reported sources.
  // Rendered only inside the SELECTED card, so there is no node picker and no
  // "playing into" label: the card it lives in IS the target.
  import { bytes, relTime } from "../lib/fmt.js";
  import { nodeById } from "../lib/derive.js";
  import { getMedia, playOnNode, enqueue, playStream, setAlarm } from "../lib/api.js";
  import { entriesFor, crumbs, parentDir, joinDir, filesUnder } from "../lib/tree.js";
  import StreamEditModal from "./StreamEditModal.svelte";
  import AlarmEditModal from "./AlarmEditModal.svelte";

  let { snapshot, nodeId } = $props();

  let files = $state([]);
  let url = $state("");
  let loading = $state(false);
  let dir = $state(""); // current directory within the media tree ("" == root)

  // Library search (§6): when the box has text we ask the daemon (which matches
  // tag metadata too, via the media index) instead of browsing the folder tree.
  let query = $state("");
  let results = $state([]);
  let searching = $state(false);

  let tab = $state("files"); // "files" | "streams" | "alarms"
  // cluster-wide saved stream presets (from the snapshot; secrets never included)
  let presets = $derived(snapshot?.streamPresets ?? []);
  let modalOpen = $state(false);
  let modalPreset = $state(null); // null == add; a preset == edit
  function openAdd() {
    modalPreset = null;
    modalOpen = true;
  }
  function openEdit(p) {
    modalPreset = p;
    modalOpen = true;
  }

  // alarms for THIS room (this card's master), from the cluster snapshot.
  let alarms = $derived((snapshot?.alarms ?? []).filter((a) => a.room === nodeId));
  let alarmModalOpen = $state(false);
  let alarmEdit = $state(null); // null == add; an alarm == edit
  function openAddAlarm() {
    alarmEdit = null;
    alarmModalOpen = true;
  }
  function openEditAlarm(a) {
    alarmEdit = a;
    alarmModalOpen = true;
  }
  // Flip enabled straight from the list row; the alarm re-rides the snapshot so
  // the row updates when the cluster write replicates back over the WS.
  function toggleAlarm(a) {
    // Re-stamp the browser zone so a legacy alarm without one gets fixed on toggle.
    const tz = a.tz || Intl.DateTimeFormat().resolvedOptions().timeZone || "";
    setAlarm(nodeId, { ...a, tz, enabled: !a.enabled }).catch(() => {});
  }
  // "next: Fri 16:00" from a unix-seconds timestamp (0 == none).
  const WD = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
  function nextLabel(unix) {
    if (!unix) return "—";
    const d = new Date(unix * 1000);
    const hh = String(d.getHours()).padStart(2, "0");
    const mm = String(d.getMinutes()).padStart(2, "0");
    return `${WD[d.getDay()]} ${hh}:${mm}`;
  }

  // Line-in block is hidden for now (kept for when it returns). Flip to re-enable.
  const streamSourcesEnabled = false;

  let picked = $derived(nodeById(snapshot, nodeId));
  let sources = $derived(picked?.capabilities?.sources ?? []);
  let canHttp = $derived(sources.includes("http"));
  let canInput = $derived(sources.includes("input"));
  let canSpotify = $derived(sources.includes("spotify"));
  let urlValid = $derived(/^https?:\/\/\S+/.test(url.trim()));

  // capture devices on this node: pick which input to play. "" = system default.
  let inputDevices = $derived(picked?.inputDevices ?? []);
  let inputDeviceId = $state("");
  $effect(() => {
    const ids = inputDevices.map((d) => d.id);
    if (!ids.includes(inputDeviceId)) inputDeviceId = inputDevices.length ? inputDevices[0].id : "";
  });

  // directory view derived from the flat file list + current dir (pure, tree.js).
  let view = $derived(entriesFor(files, dir));
  let trail = $derived(crumbs(dir));

  // (re)fetch files + reset to root ONLY when the target node actually changes.
  // lastNode is intentionally non-reactive: it guards against spurious effect
  // re-runs (e.g. an unrelated signal settling a second after mount) that would
  // otherwise throw the user back to the root mid-navigation.
  let lastNode = null;
  $effect(() => {
    const id = nodeId;
    if (id === lastNode) return; // same node → keep the current folder + list
    lastNode = id;
    dir = "";
    files = [];
    query = "";
    results = [];
    if (!id) return;
    loading = true;
    getMedia(id)
      .then((list) => {
        // Spec §6: bare array; tolerate an older node's {files:[...]} envelope.
        if (nodeId === id) files = Array.isArray(list) ? list : Array.isArray(list?.files) ? list.files : [];
      })
      .catch(() => {
        if (nodeId === id) files = [];
      })
      .finally(() => {
        if (nodeId === id) loading = false;
      });
  });

  // Debounced server-side search. Empty box → tree browsing (results cleared).
  $effect(() => {
    const id = nodeId;
    const q = query.trim();
    if (!id || !q) {
      results = [];
      searching = false;
      return;
    }
    searching = true;
    const t = setTimeout(() => {
      getMedia(id, { q, limit: 100 })
        .then((list) => {
          if (nodeId === id && query.trim() === q) results = Array.isArray(list) ? list : [];
        })
        .catch(() => {
          if (nodeId === id && query.trim() === q) results = [];
        })
        .finally(() => {
          if (nodeId === id && query.trim() === q) searching = false;
        });
    }, 200);
    return () => clearTimeout(t);
  });

  function playHere(uri) {
    if (nodeId) playOnNode(nodeId, uri).catch(() => {});
  }
  function playFile(f) {
    playHere("file:" + f.path);
  }
  // [+] on a file row: append it to the END of the queue.
  function queueFile(f) {
    if (nodeId) enqueue(nodeId, ["file:" + f.path]).catch(() => {});
  }
  // [+] on a folder row: append every file under it (recursive, sorted). A big
  // folder gets enqueued in two steps so playback can start at once: the first
  // batch lands immediately, the rest follows in the background (chained after
  // the head so the queue order is preserved).
  const QUEUE_HEAD = 10;
  function queueFolder(folder) {
    const uris = filesUnder(files, joinDir(dir, folder.name)).map(
      (f) => "file:" + f.path,
    );
    if (!nodeId || !uris.length) return;
    const head = uris.slice(0, QUEUE_HEAD);
    const rest = uris.slice(QUEUE_HEAD);
    enqueue(nodeId, head)
      .then(() => (rest.length ? enqueue(nodeId, rest) : null))
      .catch(() => {});
  }
  function playUrl() {
    if (urlValid) playHere(url.trim());
  }
  function playPreset(p) {
    if (nodeId) playStream(nodeId, p.id).catch(() => {});
  }
  function playInput() {
    playHere("input:" + inputDeviceId);
  }

  function enter(folder) {
    dir = joinDir(dir, folder.name);
  }
  function goUp() {
    dir = parentDir(dir);
  }
  function goTo(d) {
    dir = d;
  }
</script>

<div class="media">
  <div class="tabs row" role="tablist">
    <button class="tab" class:active={tab === "files"} role="tab" aria-selected={tab === "files"} onclick={() => (tab = "files")}>Local files</button>
    <button class="tab" class:active={tab === "streams"} role="tab" aria-selected={tab === "streams"} onclick={() => (tab = "streams")}>Streams</button>
    <button class="tab" class:active={tab === "alarms"} role="tab" aria-selected={tab === "alarms"} onclick={() => (tab = "alarms")}>Alarms</button>
  </div>

  {#if tab === "files"}
  <div class="media-block">
    <div class="media-search">
      <svg class="search-ico" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
        <circle cx="7" cy="7" r="4.5" /><line x1="10.6" y1="10.6" x2="14.5" y2="14.5" />
      </svg>
      <input
        class="search-input"
        type="text"
        placeholder="Search this library…"
        bind:value={query}
        aria-label="search the media library"
      />
      <button
        class="search-clear"
        class:active={query.trim() !== ""}
        disabled={query.trim() === ""}
        onclick={() => (query = "")}
        title="clear search"
        aria-label="clear search"
      >
        <svg width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
          <line x1="2.5" y1="2.5" x2="9.5" y2="9.5" /><line x1="9.5" y1="2.5" x2="2.5" y2="9.5" />
        </svg>
      </button>
    </div>

    {#if query.trim()}
      {#if results.length === 0}
        <div class="empty">{searching ? "" : "No matches."}</div>
      {:else}
        <div class="file-list">
          {#each results as f (f.path)}
            <div class="media-file">
              <span class="fname" title={f.path}>{f.title || f.name}</span>
              {#if f.artist}<span class="muted small">{f.artist}</span>{/if}
              {#if f.album}<span class="muted small">· {f.album}</span>{/if}
              <span class="spacer"></span>
              <button class="btn btn-add" onclick={() => queueFile(f)} title="add to queue" aria-label="add to queue">
                <svg width="10" height="10" viewBox="0 0 10 10" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" fill="none" aria-hidden="true"><line x1="5" y1="1" x2="5" y2="9" /><line x1="1" y1="5" x2="9" y2="5" /></svg>
              </button>
              <button class="btn btn-play" onclick={() => playFile(f)} title="play here" aria-label="play here">
                <svg width="10" height="11" viewBox="0 0 10 11" fill="currentColor" aria-hidden="true"><polygon points="1,0.5 9.5,5.5 1,10.5" /></svg>
              </button>
            </div>
          {/each}
        </div>
      {/if}
    {:else}
    <div class="crumbs row wrap">
      {#each trail as c, i (c.dir)}
        {#if i > 0}<span class="crumb-sep">/</span>{/if}
        {#if i === trail.length - 1}
          <span class="crumb here">{c.name}</span>
        {:else}
          <button class="crumb link" onclick={() => goTo(c.dir)}>{c.name}</button>
        {/if}
      {/each}
    </div>

    {#if view.folders.length === 0 && view.files.length === 0 && dir === ""}
      <div class="empty">{loading ? "" : "No media files."}</div>
    {:else}
      <div class="file-list">
        {#if dir !== ""}
          <button class="media-file folder-row up" onclick={goUp}>
            <span class="glyph">▸</span>
            <span>..</span>
          </button>
        {/if}
        {#each view.folders as folder (folder.name)}
          <div class="media-file folder-row">
            <button class="folder-enter" onclick={() => enter(folder)} title="open {folder.name}">
              <span class="glyph">📁</span>
              <span class="fname">{folder.name}</span>
              <span class="muted small">{folder.count} file{folder.count === 1 ? "" : "s"}</span>
            </button>
            <span class="spacer"></span>
            <button
              class="btn btn-add"
              onclick={() => queueFolder(folder)}
              title="add folder to queue"
              aria-label="add folder to queue"
            >
              <svg width="10" height="10" viewBox="0 0 10 10" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" fill="none" aria-hidden="true"><line x1="5" y1="1" x2="5" y2="9" /><line x1="1" y1="5" x2="9" y2="5" /></svg>
            </button>
          </div>
        {/each}
        {#each view.files as f (f.path)}
          <div class="media-file">
            <span class="fname" title={f.path}>{f.name}</span>
            <span class="muted small">{bytes(f.sizeBytes)}</span>
            <span class="muted small">{relTime(f.modTime)}</span>
            <span class="spacer"></span>
            <button
              class="btn btn-add"
              onclick={() => queueFile(f)}
              title="add to queue"
              aria-label="add to queue"
            >
              <svg width="10" height="10" viewBox="0 0 10 10" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" fill="none" aria-hidden="true"><line x1="5" y1="1" x2="5" y2="9" /><line x1="1" y1="5" x2="9" y2="5" /></svg>
            </button>
            <button
              class="btn btn-play"
              onclick={() => playFile(f)}
              title="play here"
              aria-label="play here"
            >
              <svg width="10" height="11" viewBox="0 0 10 11" fill="currentColor" aria-hidden="true"><polygon points="1,0.5 9.5,5.5 1,10.5" /></svg>
            </button>
          </div>
        {/each}
      </div>
    {/if}
    {/if}
  </div>
  {:else if tab === "streams"}
  <div class="media-block">
    <div class="row wrap streams-head">
      <span class="media-label">Saved streams</span>
      <span class="spacer"></span>
      <button class="btn btn-accent" onclick={openAdd}>Add</button>
    </div>
    {#if presets.length === 0}
      <div class="empty">No saved streams.</div>
    {:else}
      <div class="file-list">
        {#each presets as p (p.id)}
          <div class="media-file">
            <span class="fname" title={p.url}>{p.name}</span>
            {#if p.hasAuth}<span class="muted small" title="authenticated">🔒</span>{/if}
            <span class="spacer"></span>
            <button class="btn" onclick={() => openEdit(p)} title="edit stream" aria-label="edit stream">Edit</button>
            <button
              class="btn btn-play"
              onclick={() => playPreset(p)}
              title="play here"
              aria-label="play here"
            >
              <svg width="10" height="11" viewBox="0 0 10 11" fill="currentColor" aria-hidden="true"><polygon points="1,0.5 9.5,5.5 1,10.5" /></svg>
            </button>
          </div>
        {/each}
      </div>
    {/if}

    {#if canHttp}
      <div class="adhoc">
        <span class="media-label">Play a URL without saving</span>
        <div class="row wrap">
          <input
            type="text"
            placeholder="http(s)://stream-url"
            bind:value={url}
            style="flex: 1; min-width: 200px;"
          />
          <button class="btn btn-accent" disabled={!urlValid} onclick={playUrl}>Play</button>
        </div>
      </div>
    {/if}
  </div>
  {:else}
  <div class="media-block">
    <div class="row wrap streams-head">
      <span class="media-label">Alarms</span>
      <span class="spacer"></span>
      <button class="btn btn-accent" onclick={openAddAlarm}>Add</button>
    </div>
    {#if alarms.length === 0}
      <div class="empty">No alarms set for this room.</div>
    {:else}
      <div class="file-list">
        {#each alarms as a (a.id)}
          <div class="media-file alarm-row" class:off={!a.enabled}>
            <button
              class="al-switch"
              class:on={a.enabled}
              role="switch"
              aria-checked={a.enabled}
              onclick={() => toggleAlarm(a)}
              title={a.enabled ? "Disable alarm" : "Enable alarm"}
              aria-label="toggle alarm"
            ></button>
            <span class="fname" title={a.label}>{a.label}</span>
            <span class="muted small next">{a.enabled ? `next: ${nextLabel(a.nextUnix)}` : "off"}</span>
            <span class="spacer"></span>
            <button class="btn" onclick={() => openEditAlarm(a)} title="edit alarm" aria-label="edit alarm">
              <svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M11.5 2.5l2 2L6 12l-2.5.5L4 10z" /><line x1="10" y1="4" x2="12" y2="6" />
              </svg>
            </button>
          </div>
        {/each}
      </div>
    {/if}
  </div>
  {/if}

  {#if streamSourcesEnabled && canInput}
    <div class="media-block">
      <span class="media-label">Line-in</span>
      <div class="row wrap">
        {#if inputDevices.length > 0}
          <select bind:value={inputDeviceId} aria-label="input device" title="capture device">
            {#each inputDevices as d (d.id)}
              <option value={d.id}>{d.desc}</option>
            {/each}
          </select>
        {/if}
        <button class="btn" onclick={playInput}>Play line-in</button>
      </div>
    </div>
  {/if}
</div>

{#if modalOpen}
  <StreamEditModal preset={modalPreset} onclose={() => (modalOpen = false)} />
{/if}

{#if alarmModalOpen}
  <AlarmEditModal alarm={alarmEdit} room={nodeId} {snapshot} onclose={() => (alarmModalOpen = false)} />
{/if}

<style>
  /* the media block is set off from the card's other rows by a rule above and
     below, with vertical breathing room. */
  .media {
    display: flex;
    flex-direction: column;
    gap: 10px;
    margin: 8px 0;
    padding: 12px 0;
    border-top: 1px solid var(--border);
    border-bottom: 1px solid var(--border);
  }
  /* tab bar: Local files | Streams */
  .tabs {
    gap: 4px;
  }
  .tab {
    background: none;
    border: none;
    border-bottom: 2px solid transparent;
    padding: 4px 10px;
    font: inherit;
    color: var(--muted);
    cursor: pointer;
  }
  .tab:hover {
    color: var(--fg);
  }
  .tab.active {
    color: var(--fg);
    border-bottom-color: var(--accent);
  }
  .streams-head {
    align-items: center;
  }
  .alarm-row.off .fname {
    color: var(--muted);
  }
  .alarm-row .next {
    flex: 0 0 auto;
  }
  /* per-row enable switch */
  .al-switch {
    flex: 0 0 auto;
    position: relative;
    width: 34px;
    height: 18px;
    border: none;
    border-radius: 999px;
    background: var(--border);
    cursor: pointer;
    padding: 0;
    transition: background 0.15s ease;
  }
  .al-switch.on {
    background: var(--accent);
  }
  .al-switch::after {
    content: "";
    position: absolute;
    top: 2px;
    left: 2px;
    width: 14px;
    height: 14px;
    border-radius: 50%;
    background: var(--bg);
    transition: transform 0.15s ease;
  }
  .al-switch.on::after {
    transform: translateX(16px);
  }
  .adhoc {
    display: flex;
    flex-direction: column;
    gap: 6px;
    border-top: 1px solid var(--border);
    padding-top: 10px;
  }
  .spacer {
    flex: 1;
  }

  /* each source type is a labeled block, separated by a thin rule */
  .media-block {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .media-block + .media-block {
    border-top: 1px solid var(--border);
    padding-top: 10px;
  }
  .media-label {
    color: var(--muted);
    font-size: 12px;
  }

  /* search field: styled to match the app's inputs (panel-2 fill, border, focus
     glow), with a leading magnifier and a trailing clear button. The wrapper is
     the "field"; the <input> itself is borderless/transparent inside it. */
  .media-search {
    display: flex;
    align-items: center;
    gap: 7px;
    width: 100%;
    box-sizing: border-box;
    background: var(--panel-2);
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 0 8px;
    transition: border-color 0.18s ease, box-shadow 0.18s ease;
  }
  .media-search:focus-within {
    border-color: color-mix(in srgb, var(--accent) 70%, transparent);
    box-shadow: 0 0 0 3px var(--glow-soft);
  }
  .search-ico {
    flex: 0 0 auto;
    color: var(--muted);
  }
  .search-input {
    flex: 1;
    min-width: 0;
    background: none;
    border: none;
    outline: none;
    box-shadow: none;
    color: var(--fg);
    font: inherit;
    padding: 6px 0;
  }
  /* the wrapper owns the focus glow; suppress the global input focus glow so
     there isn't a second, smaller ring inside the field. */
  .search-input:focus {
    box-shadow: none;
  }
  /* the clear button sits inside the field; inactive (no text) it's faded and
     unclickable, and it fades in / becomes interactive once there's a query. */
  .search-clear {
    flex: 0 0 auto;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 20px;
    height: 20px;
    padding: 0;
    border: none;
    border-radius: 50%;
    background: none;
    color: var(--muted);
    cursor: pointer;
    opacity: 0;
    pointer-events: none;
    transition: opacity 0.18s ease, color 0.18s ease, background 0.18s ease;
  }
  .search-clear.active {
    opacity: 1;
    pointer-events: auto;
  }
  .search-clear:hover {
    color: var(--fg);
    background: color-mix(in srgb, var(--fg) 12%, transparent);
  }

  /* The file list scrolls internally so a large library never makes the card
     (and the whole page) grow unbounded. Crumbs stay fixed above it. */
  .file-list {
    display: flex;
    flex-direction: column;
    gap: 6px;
    max-height: 320px;
    overflow-y: auto;
    /* clear the scrollbar so the action buttons never sit under it */
    padding-right: 14px;
  }

  /* file/folder name ellipsises so the action buttons never get pushed off-row */
  .fname {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* the folder name+count is a transparent button (enters the folder); the [+]
     beside it queues the whole subtree. */
  .folder-enter {
    display: flex;
    align-items: center;
    gap: 8px;
    flex: 0 1 auto;
    min-width: 0;
    background: none;
    border: none;
    padding: 0;
    font: inherit;
    text-align: left;
    color: var(--fg);
    cursor: pointer;
  }
  .folder-enter:hover {
    color: var(--accent);
  }

  /* the two row actions share one footprint: [+] add (outlined, green) and
     ▶ play (solid green, dark icon). */
  .btn-add,
  .btn-play {
    flex: 0 0 auto;
    /* fixed square box so both stay identical regardless of icon */
    width: 36px;
    height: 36px;
    padding: 0;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    line-height: 1;
  }
  /* add: outlined box with a green plus */
  .btn-add {
    border-color: var(--accent);
    color: var(--accent);
  }
  /* play: filled green with a dark triangle */
  .btn-play {
    background: var(--accent);
    border-color: var(--accent);
    color: var(--bg);
  }
  .btn-play:hover {
    border-color: var(--accent);
    color: var(--bg);
    filter: brightness(1.1);
  }
</style>
