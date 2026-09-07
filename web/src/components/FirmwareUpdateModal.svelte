<script>
  // Firmware update dialog for one playback node.
  //
  // One node at a time, deliberately: an update reboots a speaker, which is a
  // per-room decision rather than something to do to a house at once. That is also
  // why the password is asked for here and never stored — the master keeps no
  // credential store, so one compromise cannot hand over every speaker.
  import { getFirmware, uploadFirmware, updateNodeFirmware } from "../lib/api.js";
  import { portal } from "../lib/portal.js";

  let { node, stat = null, onclose } = $props();

  let available = $state([]);
  let catalogError = $state("");
  let loading = $state(true);
  let version = $state("");
  let credential = $state("");
  let showPass = $state(false);
  let busy = $state(false);
  let file = $state(null);
  let result = $state(null); // { kind: "ok"|"warn"|"err", text }

  // Phase names for the node's own telemetry, which is how progress is watched:
  // the update request answers immediately and the transfer runs behind it.
  const PHASES = ["idle", "downloading", "verifying", "ready to reboot", "failed"];
  const REASONS = {
    1: "the image was for a different board",
    2: "the image did not match its checksum",
    3: "the download failed",
    4: "the image did not fit",
    5: "the speaker was playing",
    6: "another update was already running",
    7: "writing to flash failed",
  };

  let phase = $derived(stat?.otaPhase ?? 0);
  let progress = $derived(stat?.otaProgress ?? 0);
  let updating = $derived(phase === 1 || phase === 2 || phase === 3);

  let current = $derived(node.appVersion || "");
  let isCurrent = $derived(!!version && version === current);
  let canSubmit = $derived(!!version && credential.length >= 8 && !busy && !isCurrent);

  async function load() {
    loading = true;
    try {
      const r = await getFirmware(node.board);
      available = r?.available ?? [];
      catalogError = r?.catalogError ?? "";
      // Default to the newest thing that is not already running, so the common
      // case is one click — but never silently pick the running version.
      version = available.find((a) => a.version !== current)?.version ?? "";
    } catch {
      available = [];
    } finally {
      loading = false;
    }
  }
  load();

  async function upload() {
    if (!file || busy) return;
    busy = true;
    result = null;
    try {
      const im = await uploadFirmware(node.board, file);
      await load();
      version = im.version;
      result = { kind: "ok", text: `Uploaded ${im.version}. Select Update to install it.` };
    } catch {
      // the api layer has already toasted
    } finally {
      busy = false;
    }
  }

  async function submit() {
    if (!canSubmit) return;
    busy = true;
    result = null;
    try {
      const r = await updateNodeFirmware({ nodeId: node.id, version, credential });
      if (r?.state === "accepted") {
        result = {
          kind: "ok",
          text: "Accepted. The speaker is downloading it now and will restart on its own.",
        };
      } else if (r?.state === "already-running") {
        result = { kind: "warn", text: "That is already what this speaker is running." };
      } else if (r?.state === "in-progress") {
        result = { kind: "warn", text: "This speaker is already installing that image." };
      } else {
        result = { kind: "warn", text: r?.note || r?.state || "Not accepted." };
      }
      credential = "";
    } catch (e) {
      // A refusal arrives as an error with the node's own words, which are worth
      // showing verbatim: "node is playing" tells you to try again in a minute.
      result = { kind: "err", text: e?.message || "The update was not accepted." };
    } finally {
      busy = false;
    }
  }

  function onKey(e) {
    if (e.key === "Escape") onclose?.();
  }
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
    aria-label="Update firmware"
    onclick={(e) => e.stopPropagation()}
    onkeydown={(e) => e.stopPropagation()}
  >
    <h3>Update firmware</h3>
    <div class="sub">
      {node.name}
      <span class="dim">· {node.board}</span>
      {#if current}<span class="dim">· running {current}</span>{/if}
    </div>

    {#if updating}
      <!-- An update is already running: show it rather than offering another. -->
      <div class="progress-box">
        <div class="row between">
          <span>{PHASES[phase]}</span>
          {#if phase === 1}<span class="dim">{progress}%</span>{/if}
        </div>
        {#if phase === 1}
          <div class="bar"><i style="width:{progress}%"></i></div>
        {/if}
        <div class="hint">
          {#if phase === 3}
            Installed and verified. The speaker restarts as soon as it stops playing.
          {:else}
            You can close this — the speaker carries on by itself.
          {/if}
        </div>
      </div>
    {:else}
      {#if phase === 4}
        <div class="note err">
          The last attempt failed: {REASONS[stat?.otaReason] ?? "unknown reason"}. The
          speaker is still running its previous firmware.
        </div>
      {/if}

      <label>
        <span>Version</span>
        {#if loading}
          <select disabled><option>loading…</option></select>
        {:else if available.length === 0}
          <select disabled><option>nothing available for this board</option></select>
        {:else}
          <select bind:value={version}>
            {#each available as a (a.version)}
              <option value={a.version}>
                {a.version}
                {a.provenance === "uploaded" ? " · uploaded" : ""}
                {a.cached ? " · ready" : ""}
                {a.version === current ? " · running now" : ""}
              </option>
            {/each}
          </select>
        {/if}
      </label>

      {#if catalogError}
        <div class="note warn">
          The firmware catalog could not be read, so only images already downloaded are
          listed. ({catalogError})
        </div>
      {/if}

      <details>
        <summary>Install a custom image</summary>
        <div class="custom">
          <input
            type="file"
            accept=".bin"
            onchange={(e) => (file = e.currentTarget.files?.[0] ?? null)}
          />
          <button class="btn" onclick={upload} disabled={!file || busy}>Upload</button>
          <div class="hint">
            The app-only image (<code>ondaire-app-{node.board}.bin</code>), not the
            merged flash image. Its version is read from the file itself.
          </div>
        </div>
      </details>

      <label>
        <span>Management password</span>
        <div class="pw">
          <input
            type={showPass ? "text" : "password"}
            autocomplete="off"
            placeholder="set on this speaker when it was provisioned"
            bind:value={credential}
          />
          <button
            type="button"
            class="reveal"
            onclick={() => (showPass = !showPass)}
            aria-label={showPass ? "hide password" : "show password"}>{showPass ? "hide" : "show"}</button
          >
        </div>
      </label>
      <div class="hint">
        Only firmware needs this. It is used for this one request and never stored.
      </div>
    {/if}

    {#if result}
      <div class="note {result.kind}">{result.text}</div>
    {/if}

    <div class="actions row wrap">
      <span class="spacer"></span>
      <button class="btn" onclick={() => onclose?.()} disabled={busy}>Close</button>
      {#if !updating}
        <button class="btn btn-accent" onclick={submit} disabled={!canSubmit}>
          {busy ? "Sending…" : "Update"}
        </button>
      {/if}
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
    width: min(460px, 92vw);
    display: flex;
    flex-direction: column;
    gap: 10px;
    box-shadow: 0 8px 32px rgba(0, 0, 0, 0.4);
  }
  h3 {
    margin: 0;
  }
  .sub {
    font-size: 13px;
    color: var(--muted);
    margin-bottom: 4px;
  }
  .dim {
    opacity: 0.65;
  }
  label {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-size: 13px;
    color: var(--muted);
  }
  label input,
  label select {
    font: inherit;
  }
  .pw {
    display: flex;
    gap: 6px;
  }
  .pw input {
    flex: 1;
    min-width: 0;
  }
  .reveal {
    background: none;
    border: 1px solid var(--border);
    border-radius: 6px;
    color: var(--muted);
    font: inherit;
    font-size: 12px;
    padding: 0 8px;
    cursor: pointer;
  }
  details {
    font-size: 13px;
    color: var(--muted);
  }
  summary {
    cursor: pointer;
  }
  .custom {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    align-items: center;
    padding: 8px 0 2px;
  }
  .hint {
    font-size: 12px;
    line-height: 1.45;
    opacity: 0.7;
  }
  .note {
    font-size: 12.5px;
    line-height: 1.45;
    padding: 8px 10px;
    border-radius: 6px;
    border: 1px solid var(--border);
  }
  .note.ok {
    border-color: color-mix(in srgb, var(--accent) 45%, var(--border));
    background: color-mix(in srgb, var(--accent) 8%, transparent);
  }
  .note.warn,
  .note.err {
    border-color: color-mix(in srgb, var(--danger, #c0392b) 45%, var(--border));
    background: color-mix(in srgb, var(--danger, #c0392b) 8%, transparent);
  }
  .progress-box {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px 12px;
    border: 1px solid var(--border);
    border-radius: 8px;
    font-size: 13px;
  }
  .bar {
    height: 6px;
    border-radius: 3px;
    background: var(--border);
    overflow: hidden;
  }
  .bar i {
    display: block;
    height: 100%;
    background: var(--accent);
    transition: width 0.4s ease;
  }
  .actions {
    margin-top: 4px;
    align-items: center;
  }
  .spacer {
    flex: 1;
  }
</style>
