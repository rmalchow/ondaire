/**
 * ondaire-card — a single ondaire room, styled in ondaire's own idiom instead
 * of the stock media-control card.
 *
 * Every action goes through a standard HA service call or an ondaire websocket
 * command, so the browser only ever talks to Home Assistant — HA (via the
 * ondaire integration) does the actual proxying to the ondaire master. No
 * bundler: this mirrors the project's low-tooling bias (see site/build.mjs).
 *
 * Layout: a persistent now-playing header + four always-present tabs
 * (Players / Media / Streams / Queue). The tabs replaced transient popovers,
 * which a re-render could yank away mid-interaction; tab state lives on the
 * instance and survives re-renders.
 */

const ICON_PLAY = '<svg viewBox="0 0 24 24" width="20" height="20"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>';
const ICON_PAUSE = '<svg viewBox="0 0 24 24" width="20" height="20"><path fill="currentColor" d="M6 5h4v14H6zm8 0h4v14h-4z"/></svg>';
const ICON_STOP = '<svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M6 6h12v12H6z"/></svg>';
const ICON_NEXT = '<svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M6 6l8.5 6L6 18zm10 0h2v12h-2z"/></svg>';
const ICON_PREV = '<svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M18 6l-8.5 6 8.5 6zM8 6H6v12h2z"/></svg>';
const ICON_VOLUME = '<svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M3 10v4h4l5 5V5L7 10zm13.5 2a4.5 4.5 0 0 0-2.5-4v8a4.5 4.5 0 0 0 2.5-4z"/></svg>';
const ICON_MUTE = '<svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M3 10v4h4l5 5V5L7 10zm14.7-2.3l-1.4-1.4L14 8.6 11.7 6.3l-1.4 1.4L12.6 10 10.3 12.3l1.4 1.4L14 11.4l2.3 2.3 1.4-1.4L15.4 10z"/></svg>';
const ICON_NOTE = '<svg viewBox="0 0 24 24" width="32" height="32"><path fill="currentColor" d="M12 3v10.55A4 4 0 1 0 14 17V7h4V3z"/></svg>';
const ICON_CHEVRON_RIGHT = '<svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M9 6l6 6-6 6z"/></svg>';
const ICON_CHEVRON_DOWN = '<svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M6 9l6 6 6-6z"/></svg>';
const ICON_NOTE_SMALL = '<svg viewBox="0 0 24 24" width="16" height="16"><path fill="currentColor" d="M12 3v10.55A4 4 0 1 0 14 17V7h4V3z"/></svg>';
const ICON_FOLDER = '<svg viewBox="0 0 24 24" width="16" height="16"><path fill="currentColor" d="M10 4H2v16h20V6H12z"/></svg>';
const ICON_PLUS = '<svg viewBox="0 0 24 24" width="16" height="16"><path fill="currentColor" d="M11 5h2v6h6v2h-6v6h-2v-6H5v-2h6z"/></svg>';
const ICON_TRASH = '<svg viewBox="0 0 24 24" width="16" height="16"><path fill="currentColor" d="M6 7h12l-1 14H7zM9 4h6l1 2H8z"/></svg>';
const ICON_SEARCH = '<svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M15.5 14h-.79l-.28-.27a6.5 6.5 0 1 0-.7.7l.27.28v.79l5 4.99L20.49 19zm-6 0A4.5 4.5 0 1 1 14 9.5 4.5 4.5 0 0 1 9.5 14"/></svg>';
const ICON_CLOSE = '<svg viewBox="0 0 24 24" width="16" height="16"><path fill="currentColor" d="M19 6.41 17.59 5 12 10.59 6.41 5 5 6.41 10.59 12 5 17.59 6.41 19 12 13.41 17.59 19 19 17.59 13.41 12z"/></svg>';
const ICON_EDIT = '<svg viewBox="0 0 24 24" width="16" height="16"><path fill="currentColor" d="M3 17.25V21h3.75L17.81 9.94l-3.75-3.75zM20.71 7.04a1 1 0 0 0 0-1.41l-2.34-2.34a1 1 0 0 0-1.41 0l-1.83 1.83 3.75 3.75z"/></svg>';

const TABS = [
  ["players", "Players"],
  ["media", "Media"],
  ["streams", "Streams"],
  ["queue", "Queue"],
  ["alarms", "Alarms"],
];

function esc(value) {
  return String(value ?? "").replace(/[&<>"']/g, (c) => (
    { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]
  ));
}

function fmtTime(sec) {
  sec = Math.max(0, Math.floor(sec || 0));
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

// Smooth playback position from coarse, occasionally-stale authoritative updates.
// media_position is integer-truncated and media_position_updated_at bumps on every
// heartbeat (gossip + WS jitter), so re-anchoring to `pos + (now - updated_at)` each
// tick makes the fill jump back and forth. Instead we run a LOCAL clock anchored to
// the server value: free-run at 1x, gently slew toward each fresh sample, and
// hard-snap only on a real discontinuity (track change, resume, or a large delta =
// seek/replay). Ported from the node UI's lib/playclock.js — see the notes there.
const CLOCK_SNAP = 3; // s — a server update beyond this is a seek/replay → snap
const CLOCK_SLEW = 0.15; // fraction of the (behind-only) error corrected per update

function createPlayClock() {
  return {
    anchorPos: 0, // s — authoritative position captured at the anchor
    anchorAt: 0, // ms — nowMs when anchored
    anchorUri: "", // track playing at the anchor
    wasPlaying: false, // playing at the last reconcile (detects resume)
    pos: 0, // s — last sampled display position
  };
}

// reconcile folds one authoritative update into the clock. While paused/idle it
// freezes at the reported value; while playing it snaps on a discontinuity, else
// slews forward toward the reported value (never stepping backward in steady state).
function reconcileClock(c, { positionSec, uri, playing, nowMs }) {
  const sp = positionSec || 0;
  const u = uri || "";
  if (!playing) {
    c.anchorPos = sp;
    c.anchorAt = nowMs;
    c.anchorUri = u;
    c.wasPlaying = false;
    c.pos = sp;
    return c;
  }
  const est = c.anchorPos + (nowMs - c.anchorAt) / 1000;
  const discontinuity =
    u !== c.anchorUri || !c.wasPlaying || Math.abs(sp - est) > CLOCK_SNAP;
  if (discontinuity) {
    c.anchorPos = sp;
    c.pos = sp;
  } else {
    // steady state: only catch up when behind (positive error); ignore being
    // slightly ahead so the displayed number never stalls or steps back.
    const err = sp - est;
    c.anchorPos = err > 0 ? est + err * CLOCK_SLEW : est;
  }
  c.anchorAt = nowMs;
  c.anchorUri = u;
  c.wasPlaying = true;
  return c;
}

// sampleClock reads the display position at nowMs, clamped to durationSec (0 =
// unknown), and monotonic within a track (never steps back between snaps).
function sampleClock(c, nowMs, durationSec = 0) {
  if (!c.wasPlaying) return c.pos; // frozen (paused/idle)
  let p = c.anchorPos + (nowMs - c.anchorAt) / 1000;
  if (durationSec > 0 && p > durationSec) p = durationSec;
  if (p < c.pos) p = c.pos; // monotonic safety
  c.pos = p;
  return p;
}

const STYLE = `
  :host { --ondaire-accent: #f7b733; }
  ha-card { padding: 16px; }
  .error { color: var(--error-color, #db4437); }
  .header { display: flex; align-items: center; justify-content: space-between; margin-bottom: 12px; }
  .name-toggle { display: flex; align-items: center; gap: 6px; min-width: 0; background: none; border: none; padding: 0; margin: 0; cursor: pointer; color: inherit; font: inherit; text-align: left; }
  .name-toggle:hover .name { color: var(--primary-color); }
  .caret { flex: 0 0 auto; display: flex; color: var(--secondary-text-color); }
  .name { font-size: 1.1em; font-weight: 500; color: var(--primary-text-color); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .pill { font-size: 0.7em; text-transform: uppercase; letter-spacing: .04em; padding: 2px 8px; border-radius: 999px; color: var(--secondary-text-color); background: var(--divider-color); }
  .pill.playing { color: #1c1304; background: var(--ondaire-accent); }
  .content.unavailable { opacity: 0.5; pointer-events: none; }
  .body { display: flex; gap: 14px; }
  .art { flex: 0 0 72px; width: 72px; height: 72px; border-radius: 8px; background-color: var(--divider-color); background-size: cover; background-position: center; display: flex; align-items: center; justify-content: center; color: var(--secondary-text-color); }
  .meta { flex: 1; min-width: 0; }
  .title { font-weight: 500; color: var(--primary-text-color); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .sub { font-size: 0.85em; color: var(--secondary-text-color); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; margin-bottom: 8px; }
  .progress-track { height: 4px; border-radius: 2px; background: var(--divider-color); cursor: pointer; }
  .progress-fill { height: 100%; border-radius: 2px; background: var(--ondaire-accent); }
  .times { display: flex; justify-content: space-between; font-size: 0.75em; color: var(--secondary-text-color); margin-top: 3px; }
  .transport { display: flex; align-items: center; justify-content: center; gap: 8px; margin-top: 8px; }
  .icon-btn { border: none; background: none; cursor: pointer; color: var(--primary-text-color); padding: 6px; border-radius: 50%; display: flex; }
  .icon-btn:hover { background: var(--divider-color); }
  .icon-btn:disabled { color: var(--disabled-text-color); cursor: default; }
  .icon-btn:disabled:hover { background: none; }
  .icon-btn.play { color: var(--primary-color); }
  .icon-btn.small { padding: 4px; }
  .transport .icon-btn { padding: 10px; }
  .transport .icon-btn svg { width: 26px; height: 26px; }
  .volume-row { display: flex; align-items: center; gap: 8px; margin-top: 6px; }
  .volume { flex: 1; accent-color: var(--primary-color); }
  /* collapsed shows the joined-only mini list; expanded shows tabs instead */
  .mini { margin-top: 14px; padding-top: 14px; border-top: 1px solid var(--divider-color); }
  .root.expanded .mini { display: none; }
  .root.collapsed .tabbar, .root.collapsed .tabcontent { display: none; }
  /* tabs */
  .tabbar { display: flex; gap: 2px; margin-top: 14px; border-bottom: 1px solid var(--divider-color); }
  .tab { flex: 1; text-align: center; padding: 8px 4px; font-size: 0.85em; cursor: pointer; color: var(--secondary-text-color); border-bottom: 2px solid transparent; margin-bottom: -1px; user-select: none; }
  .tab:hover { color: var(--primary-text-color); }
  .tab.active { color: var(--primary-text-color); border-bottom-color: var(--ondaire-accent); font-weight: 500; }
  .tabcontent { margin-top: 10px; min-height: 60px; }
  .list { max-height: 260px; overflow-y: auto; display: flex; flex-direction: column; }
  .muted { color: var(--secondary-text-color); font-size: 0.85em; padding: 8px 2px; }
  .crumb { display: flex; align-items: center; gap: 6px; margin-bottom: 6px; }
  .search-wrap { flex: 1; display: flex; align-items: center; gap: 8px; padding: 7px 10px 7px 12px; border-radius: 8px; background: transparent; border: 1px solid var(--divider-color); transition: border-color .15s, box-shadow .15s; }
  .search-wrap:focus-within { border-color: var(--ondaire-accent); box-shadow: 0 0 0 2px color-mix(in srgb, var(--ondaire-accent) 30%, transparent); }
  .search-icon { flex: 0 0 auto; display: flex; color: var(--secondary-text-color); }
  .search { flex: 1; min-width: 0; border: none; background: none; outline: none; padding: 0; color: var(--primary-text-color); font: inherit; font-size: 0.9em; }
  .search::placeholder { color: var(--secondary-text-color); }
  .search::-webkit-search-cancel-button, .search::-webkit-search-decoration { -webkit-appearance: none; appearance: none; }
  .search-clear { flex: 0 0 auto; display: flex; align-items: center; justify-content: center; border: none; background: none; padding: 2px; border-radius: 50%; cursor: pointer; color: var(--secondary-text-color); transition: color .15s, background .15s; }
  .search-clear:hover:not(:disabled) { color: var(--primary-text-color); background: var(--divider-color); }
  .search-clear:disabled { opacity: 0.35; cursor: default; }
  .row { display: flex; align-items: center; gap: 8px; padding: 6px 2px; color: var(--primary-text-color); font-size: 0.9em; min-width: 0; }
  .row .label { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  button.row { border: none; background: none; text-align: left; cursor: pointer; width: 100%; font: inherit; }
  button.row:hover { background: var(--divider-color); }
  .row .sub2 { color: var(--secondary-text-color); }
  .text-btn { border: none; background: none; cursor: pointer; color: var(--primary-color); font: inherit; font-size: 0.85em; padding: 4px 0; }
  /* players */
  .spk { display: flex; align-items: center; gap: 12px; padding: 9px 0; }
  .spk-name { flex: 0 0 30%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--primary-text-color); font-size: 0.9em; }
  .spk.off .spk-name { color: var(--secondary-text-color); }
  .spk-vol { flex: 1; accent-color: var(--ondaire-accent); }
  /* non-joined (or in-flight) speakers show a static level track, no handle */
  .spk-track { flex: 1; height: 5px; border-radius: 3px; background: var(--divider-color); }
  .spk-track-fill { height: 100%; border-radius: 3px; background: color-mix(in srgb, var(--secondary-text-color) 45%, transparent); }
  /* toggle sized for touch (HA ha-switch is ~this big) */
  .sw { position: relative; flex: 0 0 auto; width: 46px; height: 26px; border-radius: 999px; background: var(--divider-color); cursor: pointer; transition: background .15s; }
  .sw.on { background: var(--ondaire-accent); }
  .sw::after { content: ""; position: absolute; top: 3px; left: 3px; width: 20px; height: 20px; border-radius: 50%; background: #fff; transition: transform .15s; box-shadow: 0 1px 2px rgba(0,0,0,.35); }
  .sw.on::after { transform: translateX(20px); }
  .sw.busy { opacity: 0.55; pointer-events: none; cursor: default; }
  /* alarms */
  .al-add { display: inline-flex; align-items: center; gap: 6px; margin: 2px 0 10px; }
  .al-row { display: flex; align-items: center; gap: 8px; padding: 7px 2px; }
  .al-row .al-main { flex: 1; min-width: 0; }
  .al-row .al-label { color: var(--primary-text-color); font-size: 0.9em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .al-row.off .al-label { color: var(--secondary-text-color); }
  .al-row .al-next { color: var(--secondary-text-color); font-size: 0.78em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .al-editor { display: flex; flex-direction: column; gap: 14px; }
  .al-editor-head { display: flex; align-items: center; justify-content: space-between; }
  .al-field { display: flex; flex-direction: column; gap: 7px; }
  .al-lbl { font-size: 0.72em; text-transform: uppercase; letter-spacing: .05em; color: var(--secondary-text-color); }
  .al-days { display: flex; gap: 6px; flex-wrap: wrap; }
  .al-day { width: 36px; height: 32px; border: 1px solid var(--divider-color); border-radius: 8px; background: transparent; color: var(--secondary-text-color); font: inherit; font-size: 0.8em; cursor: pointer; transition: all .15s; }
  .al-day:hover { color: var(--primary-text-color); }
  .al-day.on { background: var(--ondaire-accent); border-color: var(--ondaire-accent); color: #1c1304; font-weight: 600; }
  .al-seg { display: inline-flex; width: fit-content; border: 1px solid var(--divider-color); border-radius: 8px; overflow: hidden; }
  .al-seg button { background: transparent; border: none; padding: 6px 14px; font: inherit; font-size: 0.85em; color: var(--secondary-text-color); cursor: pointer; }
  .al-seg button + button { border-left: 1px solid var(--divider-color); }
  .al-seg button.on { background: var(--ondaire-accent); color: #1c1304; font-weight: 500; }
  .al-time { display: flex; align-items: center; gap: 6px; }
  .al-time select, .al-select, .al-dt { font: inherit; padding: 6px 10px; border-radius: 8px; border: 1px solid var(--divider-color); background: var(--card-background-color, var(--secondary-background-color)); color: var(--primary-text-color); cursor: pointer; }
  .al-dt { width: fit-content; color-scheme: light dark; }
  .al-select { width: 100%; }
  /* custom checkbox: matches the day toggles' accent-fill idiom */
  .al-chk { display: inline-flex; align-items: center; gap: 10px; padding: 5px 0; font-size: 0.9em; color: var(--primary-text-color); cursor: pointer; user-select: none; }
  .al-box { flex: 0 0 auto; width: 18px; height: 18px; border: 1px solid var(--divider-color); border-radius: 5px; position: relative; transition: all .15s; }
  .al-chk:hover .al-box { border-color: var(--ondaire-accent); }
  .al-chk.on .al-box { background: var(--ondaire-accent); border-color: var(--ondaire-accent); }
  .al-chk.on .al-box::after { content: ""; position: absolute; left: 5px; top: 2px; width: 4px; height: 8px; border: solid #1c1304; border-width: 0 2px 2px 0; transform: rotate(45deg); }
  .al-picker { border: 1px solid var(--divider-color); border-radius: 8px; padding: 8px; display: flex; flex-direction: column; gap: 6px; }
  .al-picker-head { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
  .al-picker-head .al-chosen { flex: 1; }
  .al-chosen { font-size: 0.82em; color: var(--secondary-text-color); }
  .al-vol { display: flex; align-items: center; gap: 10px; }
  .al-vol input { flex: 1; accent-color: var(--ondaire-accent); }
  .al-volpct { width: 40px; text-align: right; font-size: 0.85em; color: var(--secondary-text-color); }
  .al-actions { display: flex; align-items: center; gap: 8px; margin-top: 4px; }
  .al-actions .spacer { flex: 1; }
  .al-btn { border: 1px solid var(--divider-color); background: transparent; color: var(--primary-text-color); border-radius: 8px; padding: 7px 14px; font: inherit; font-size: 0.85em; cursor: pointer; display: inline-flex; align-items: center; }
  .al-btn:hover { border-color: var(--ondaire-accent); }
  .al-btn.primary { background: var(--ondaire-accent); border-color: var(--ondaire-accent); color: #1c1304; font-weight: 600; }
  .al-btn.danger { color: var(--error-color, #db4437); border-color: var(--error-color, #db4437); }
`;

class OndaireCard extends HTMLElement {
  static getStubConfig(hass) {
    const id = hass
      ? Object.keys(hass.states).find(
          (e) => e.startsWith("media_player.") && hass.entities?.[e]?.platform === "ondaire",
        )
      : undefined;
    return { entity: id || "" };
  }

  setConfig(config) {
    if (!config || !config.entity) {
      throw new Error("ondaire-card: 'entity' is required");
    }
    this._config = config;
    this._expanded = this._loadExpanded();
    this._tab = "players";
    this._media = {
      stack: [], cur: null, loading: false, error: "",
      query: "", results: null, searching: false, searchErr: "",
    };
    this._streams = { items: null, loading: false, error: "" };
    this._queue = { items: null, loading: false, error: "", forUri: null, forRev: null };
    this._alarms = {
      items: null, loading: false, error: "", forRev: null,
      editing: null, // null = list; else a draft object being edited
      presets: null, // cached stream presets for the editor's picker
      picker: null, // folder-picker nav state while editing a playlist alarm
    };
    this._clock = createPlayClock();
    this._dragging = false;
    // entity_id -> desired joined state while a join/unjoin is in flight.
    this._pending = {};
    this._pendingTimers = {};
  }

  set hass(hass) {
    this._hass = hass;
    this._syncClock();
    const sig = this._relevantSig(hass);
    if (sig !== this._lastSig && !this._dragging) {
      this._lastSig = sig;
      this._render();
    }
  }

  getCardSize() {
    return this._expanded ? 6 : 3;
  }

  connectedCallback() {
    this._tickTimer = window.setInterval(() => this._tick(), 1000);
  }

  disconnectedCallback() {
    window.clearInterval(this._tickTimer);
  }

  // --- change detection ----------------------------------------------------
  _relevantSig(hass) {
    // Signature of ONLY the fields that affect what we render — deliberately
    // NOT last_updated, which bumps on every heartbeat because media_position /
    // media_position_updated_at change each frame. Position is handled by
    // _tick() (targeted DOM write, no re-render), so folding it in here would
    // rebuild the DOM every few seconds and drop clicks mid-interaction.
    const ids = [...new Set([this._config.entity, ...this._playbackIds(hass)])];
    return ids.map((id) => this._entSig(hass.states[id])).join("|");
  }

  _entSig(s) {
    if (!s) return "∅";
    const a = s.attributes;
    return [
      s.state,
      a.volume_level,
      a.is_volume_muted,
      a.media_title,
      a.media_artist,
      a.media_album_name,
      a.media_content_id,
      a.media_duration,
      a.entity_picture,
      a.ondaire_playback,
      a.ondaire_queue_rev,
      a.ondaire_alarms_rev,
      (a.group_members || []).join(","),
    ].join("~");
  }

  _playbackIds(hass) {
    const entities = hass.entities || {};
    return Object.keys(entities)
      .filter((id) => {
        if (!id.startsWith("media_player.")) return false;
        if (entities[id].platform !== "ondaire") return false;
        const s = hass.states[id];
        // Every ondaire node with an active playback component — including the
        // card's own entity when it's also a speaker. Nodes that are ONLY rooms
        // (no playback component) report ondaire_playback=false and drop out here.
        return s && s.state !== "unavailable" && s.attributes.ondaire_playback === true;
      })
      .sort();
  }

  get _stateObj() {
    return this._hass && this._config ? this._hass.states[this._config.entity] : undefined;
  }

  _position(stateObj) {
    const a = stateObj.attributes;
    let position = a.media_position || 0;
    const duration = a.media_duration || 0;
    if (stateObj.state === "playing" && a.media_position_updated_at) {
      const elapsed = (Date.now() - new Date(a.media_position_updated_at).getTime()) / 1000;
      position += Math.max(0, elapsed);
    }
    return { position: duration ? Math.min(position, duration) : position, duration };
  }

  // Fold the current authoritative sample into the smoothing clock. Called on
  // every hass update (position moves arrive as heartbeats that don't change the
  // render signature, so this must run before the sig guard in `set hass`).
  _syncClock() {
    const stateObj = this._stateObj;
    if (!stateObj) return;
    const { position } = this._position(stateObj);
    reconcileClock(this._clock, {
      positionSec: position,
      uri: stateObj.attributes.media_content_id || "",
      playing: stateObj.state === "playing",
      nowMs: performance.now(),
    });
  }

  // Smoothed display position, free-running between heartbeats.
  _smooth(stateObj) {
    const duration = stateObj.attributes.media_duration || 0;
    return { position: sampleClock(this._clock, performance.now(), duration), duration };
  }

  _tick() {
    const stateObj = this._stateObj;
    const root = this.shadowRoot?.querySelector(".root");
    if (!stateObj || !root) return;
    const fill = root.querySelector(".progress-fill");
    const elapsedEl = root.querySelector(".elapsed");
    if (!fill) return;
    const { position, duration } = this._smooth(stateObj);
    fill.style.width = `${duration ? Math.min(100, (position / duration) * 100) : 0}%`;
    if (elapsedEl) elapsedEl.textContent = fmtTime(position);
  }

  _call(service, data) {
    return this._hass.callService("media_player", service, {
      entity_id: this._config.entity,
      ...data,
    });
  }

  // --- render --------------------------------------------------------------
  // The skeleton (top / tabbar / tabcontent) is built once. On each state
  // change only `.top` and the tab-active markers refresh; the tab content is
  // left alone (re-rendered only on tab switch, navigation, or fetch) so a
  // hass tick never resets a scroll position or steals focus from the search
  // box. The Players tab is the exception — it mirrors live speaker state.
  _buildSkeleton() {
    this.attachShadow({ mode: "open" });
    this.shadowRoot.innerHTML = `<style>${STYLE}</style><ha-card><div class="root ${this._expanded ? "expanded" : "collapsed"}">
      <div class="top"></div>
      <div class="mini"></div>
      <div class="tabbar">${TABS.map(([id, label]) =>
        `<div class="tab" data-tab="${id}">${label}</div>`,
      ).join("")}</div>
      <div class="tabcontent"></div>
    </div></ha-card>`;
    this.shadowRoot.querySelectorAll(".tab[data-tab]").forEach((el) =>
      el.addEventListener("click", () => this._switchTab(el.dataset.tab)),
    );
  }

  _render() {
    let first = false;
    if (!this.shadowRoot) {
      this._buildSkeleton();
      first = true;
    }
    const top = this.shadowRoot.querySelector(".top");
    const stateObj = this._stateObj;
    if (!stateObj) {
      top.innerHTML = `<div class="error">Entity not found: ${esc(this._config.entity)}</div>`;
      return;
    }

    const a = stateObj.attributes;
    const unavailable = stateObj.state === "unavailable";
    const playing = stateObj.state === "playing";
    const { position, duration } = this._smooth(stateObj);

    const joined = this._joinedSpeakers();
    const groupVol = this._groupVolume(joined);
    const groupMuted = joined.length > 0 && joined.every((s) => s.attributes.is_volume_muted);
    const noGroup = joined.length === 0;

    top.innerHTML = `
      <div class="header">
        <button class="name-toggle" data-action="expand" aria-expanded="${this._expanded}" title="${this._expanded ? "Collapse" : "Expand"}">
          <span class="caret">${this._expanded ? ICON_CHEVRON_DOWN : ICON_CHEVRON_RIGHT}</span>
          <span class="name">${esc(a.friendly_name || this._config.entity)}</span>
        </button>
        <div class="pill ${playing ? "playing" : ""}">${esc(stateObj.state)}</div>
      </div>
      <div class="content ${unavailable ? "unavailable" : ""}">
        <div class="body">
          <div class="art">${ICON_NOTE}</div>
          <div class="meta">
            <div class="title">${esc(a.media_title || "Nothing playing")}</div>
            <div class="sub">${esc([a.media_artist, a.media_album_name].filter(Boolean).join(" — "))}</div>
            <div class="progress">
              <div class="progress-track"><div class="progress-fill" style="width:${duration ? (position / duration) * 100 : 0}%"></div></div>
              <div class="times"><span class="elapsed">${fmtTime(position)}</span><span class="duration">${fmtTime(duration)}</span></div>
            </div>
          </div>
        </div>
        <div class="transport">
          <button class="icon-btn" data-action="prev" disabled title="Not supported by ondaire">${ICON_PREV}</button>
          <button class="icon-btn play" data-action="playpause">${playing ? ICON_PAUSE : ICON_PLAY}</button>
          <button class="icon-btn" data-action="stop">${ICON_STOP}</button>
          <button class="icon-btn" data-action="next">${ICON_NEXT}</button>
        </div>
        <div class="volume-row" title="${noGroup ? "Join a speaker to set group volume" : "Group volume — scales all joined speakers"}">
          <button class="icon-btn small" data-action="groupmute" ${noGroup ? "disabled" : ""}>${groupMuted ? ICON_MUTE : ICON_VOLUME}</button>
          <input type="range" class="volume" min="0" max="1" step="0.01" value="${groupVol}" ${noGroup ? "disabled" : ""}>
        </div>
      </div>`;

    const art = a.entity_picture ? this._hass.hassUrl(a.entity_picture) : "";
    if (art) {
      const artEl = top.querySelector(".art");
      artEl.style.backgroundImage = `url("${art}")`;
      artEl.textContent = "";
    }

    this._wireTop(top, stateObj);
    this.shadowRoot.querySelectorAll(".tab[data-tab]").forEach((el) =>
      el.classList.toggle("active", el.dataset.tab === this._tab),
    );
    // Refresh the currently-visible region on each relevant state change: the
    // compact joined-only list when collapsed, or the live Players tab when
    // expanded (other tabs persist until the user acts — scroll/focus safe).
    // The skeleton already stamps the initial .root region class.
    if (!this._expanded) {
      this._renderMini();
    } else if (first || this._tab === "players") {
      this._renderActiveTab();
    } else if (this._tab === "queue") {
      // Live-refresh the queue when the track advanced or its length changed.
      // Gated on those fields alone so an unrelated state change (e.g. volume)
      // never refetches and resets the scroll position.
      const uri = a.media_content_id || "";
      const rev = a.ondaire_queue_rev ?? null;
      if (this._queue.forUri !== uri || this._queue.forRev !== rev) this._fetchQueue();
    } else if (this._tab === "alarms" && !this._alarms.editing) {
      // Live-refresh alarms when this room's alarm digest changed (add/edit/
      // delete/fire), but never mid-edit — that would clobber the draft.
      const rev = a.ondaire_alarms_rev ?? null;
      if (this._alarms.forRev !== rev) this._fetchAlarms();
    }
  }

  _wireTop(root, stateObj) {
    root.querySelector('[data-action="expand"]')?.addEventListener("click", () => this._toggleExpanded());
    root.querySelector('[data-action="playpause"]')?.addEventListener("click", () =>
      this._call(stateObj.state === "playing" ? "media_pause" : "media_play"),
    );
    root.querySelector('[data-action="stop"]')?.addEventListener("click", () => this._call("media_stop"));
    root.querySelector('[data-action="next"]')?.addEventListener("click", () => this._call("media_next_track"));

    root.querySelector('[data-action="groupmute"]')?.addEventListener("click", () => {
      const joined = this._joinedSpeakers();
      const mute = !(joined.length > 0 && joined.every((s) => s.attributes.is_volume_muted));
      for (const s of joined) {
        this._hass.callService("media_player", "volume_mute", {
          entity_id: s.entity_id,
          is_volume_muted: mute,
        });
      }
    });
    this._wireSlider(root.querySelector(".volume"), (v) => this._setGroupVolume(v));

    root.querySelector(".progress-track")?.addEventListener("click", (e) => {
      if (!stateObj.attributes.media_duration) return;
      const rect = e.currentTarget.getBoundingClientRect();
      const ratio = Math.min(1, Math.max(0, (e.clientX - rect.left) / rect.width));
      this._call("media_seek", { seek_position: ratio * stateObj.attributes.media_duration });
    });
  }

  _wireSlider(el, onCommit) {
    if (!el) return;
    // Suppress re-render while the thumb is held, then commit on release.
    const down = () => (this._dragging = true);
    const up = () => (this._dragging = false);
    el.addEventListener("pointerdown", down);
    el.addEventListener("pointerup", up);
    el.addEventListener("pointercancel", up);
    el.addEventListener("change", (e) => {
      this._dragging = false;
      onCommit(parseFloat(e.target.value));
    });
  }

  // --- tabs ----------------------------------------------------------------
  _tabEl() {
    return this.shadowRoot?.querySelector(".tabcontent");
  }

  _switchTab(tab) {
    this._tab = tab;
    this.shadowRoot.querySelectorAll(".tab[data-tab]").forEach((el) =>
      el.classList.toggle("active", el.dataset.tab === tab),
    );
    this._renderActiveTab();
  }

  _renderActiveTab() {
    const el = this._tabEl();
    if (!el) return;
    if (this._tab === "players") return this._renderPlayers(el);
    if (this._tab === "media") return this._renderMedia(el);
    if (this._tab === "streams") return this._renderStreams(el);
    if (this._tab === "queue") return this._renderQueue(el);
    if (this._tab === "alarms") return this._renderAlarms(el);
  }

  // --- expand / collapse ---------------------------------------------------
  // Persist per-entity so each room card remembers its state across reloads.
  // localStorage can throw (private mode, disabled storage) — fail soft.
  _storageKey() {
    return `ondaire-card:expanded:${this._config.entity}`;
  }

  _loadExpanded() {
    try {
      return window.localStorage.getItem(this._storageKey()) === "1";
    } catch {
      return false;
    }
  }

  _toggleExpanded() {
    this._expanded = !this._expanded;
    try {
      window.localStorage.setItem(this._storageKey(), this._expanded ? "1" : "0");
    } catch {
      /* storage unavailable — state still applies for this session */
    }
    this._applyExpanded();
  }

  // Reflect `_expanded` in the DOM: swap the region classes on `.root`, flip
  // the header caret, and render whichever region just became visible (the
  // compact joined-only list, or the full tab content).
  _applyExpanded() {
    const root = this.shadowRoot?.querySelector(".root");
    if (!root) return;
    root.classList.toggle("expanded", this._expanded);
    root.classList.toggle("collapsed", !this._expanded);
    const toggle = root.querySelector('[data-action="expand"]');
    if (toggle) toggle.setAttribute("aria-expanded", String(this._expanded));
    const caret = toggle?.querySelector(".caret");
    if (caret) caret.innerHTML = this._expanded ? ICON_CHEVRON_DOWN : ICON_CHEVRON_RIGHT;
    if (this._expanded) this._renderActiveTab();
    else this._renderMini();
  }

  // --- Players tab ---------------------------------------------------------
  _isJoined(speakerState) {
    const members = speakerState.attributes.group_members;
    return Array.isArray(members) && members[0] === this._config.entity;
  }

  _joinedSpeakers() {
    return this._playbackIds(this._hass)
      .map((id) => this._hass.states[id])
      .filter((s) => s && this._isJoined(s));
  }

  _groupVolume(joined) {
    if (!joined.length) return 0;
    const sum = joined.reduce((t, s) => t + (s.attributes.volume_level || 0), 0);
    return sum / joined.length;
  }

  _setGroupVolume(target) {
    // Proportional (Sonos-style): preserve each speaker's relative balance.
    const joined = this._joinedSpeakers();
    if (!joined.length) return;
    const cur = this._groupVolume(joined);
    for (const s of joined) {
      const v = s.attributes.volume_level || 0;
      const next = cur > 0 ? Math.min(1, Math.max(0, v * (target / cur))) : target;
      this._hass.callService("media_player", "volume_set", {
        entity_id: s.entity_id,
        volume_level: next,
      });
    }
  }

  // Full roster (expanded Players tab): every playback node, toggle anyone in/out.
  _renderPlayers(el) {
    const speakers = this._playbackIds(this._hass).map((id) => this._hass.states[id]);
    this._renderSpeakerList(el, speakers, `<div class="muted">No speakers found on the network</div>`);
  }

  // Compact list (collapsed state): only the speakers joined to this room.
  _renderMini() {
    const el = this.shadowRoot?.querySelector(".mini");
    if (!el) return;
    this._renderSpeakerList(
      el,
      this._joinedSpeakers(),
      `<div class="muted">No speakers joined — tap the title to add</div>`,
    );
  }

  // Repaint whichever speaker list is currently visible (Players tab when
  // expanded, the mini list when collapsed) after an optimistic toggle.
  _repaintSpeakers() {
    if (this._expanded) {
      if (this._tab === "players") this._renderActiveTab();
    } else {
      this._renderMini();
    }
  }

  _speakerRowHTML(s, joinedIds) {
    const id = s.entity_id;
    const busy = id in this._pending;
    // Optimistic: reflect the desired state instantly while in flight.
    const on = busy ? this._pending[id] : joinedIds.has(id);
    const name = s.attributes.friendly_name || id;
    const vol = s.attributes.volume_level != null ? s.attributes.volume_level : 0;
    // Handle only when this speaker is actually joined and settled; otherwise
    // just show its level as a static track (no draggable thumb).
    const interactive = on && !busy;
    const volCtl = interactive
      ? `<input type="range" class="spk-vol" data-vol="${esc(id)}" min="0" max="1" step="0.01" value="${vol}">`
      : `<div class="spk-track" aria-hidden="true"><div class="spk-track-fill" style="width:${Math.round(vol * 100)}%"></div></div>`;
    return `
      <div class="spk ${on ? "on" : "off"}">
        <div class="sw ${on ? "on" : ""} ${busy ? "busy" : ""}" data-toggle="${esc(id)}" role="switch" aria-checked="${on}"></div>
        <div class="spk-name">${esc(name)}</div>
        ${volCtl}
      </div>`;
  }

  _renderSpeakerList(el, speakers, emptyHtml) {
    const joinedIds = new Set(this._joinedSpeakers().map((s) => s.entity_id));

    // Reconcile optimistic toggles: once real state matches the desired state,
    // the pending flag (and its "busy" lock) is cleared and the toggle re-enables.
    for (const id of Object.keys(this._pending)) {
      if (joinedIds.has(id) === this._pending[id]) this._clearPending(id);
    }

    if (!speakers.length) {
      el.innerHTML = emptyHtml;
      return;
    }
    el.innerHTML = `<div class="list">${speakers
      .map((s) => this._speakerRowHTML(s, joinedIds))
      .join("")}</div>`;

    el.querySelectorAll(".sw[data-toggle]").forEach((sw) => {
      sw.addEventListener("click", () => {
        const id = sw.dataset.toggle;
        if (id in this._pending) return; // already in flight — ignore
        const desired = !sw.classList.contains("on");
        this._pending[id] = desired;
        // Safety net: clear the lock even if no state update arrives.
        this._pendingTimers[id] = window.setTimeout(() => {
          this._clearPending(id);
          this._repaintSpeakers();
        }, 6000);
        this._repaintSpeakers(); // repaint: optimistic state + busy lock

        const done = () => {
          // Let the reconcile-on-render clear it when real state lands; if the
          // call failed, a repaint reverts to the true (unchanged) state.
          this._repaintSpeakers();
        };
        const call = desired
          ? this._hass.callService("media_player", "join", {
              entity_id: this._config.entity,
              group_members: [id],
            })
          : this._hass.callService("media_player", "unjoin", { entity_id: id });
        Promise.resolve(call).then(done, () => {
          this._clearPending(id);
          done();
        });
      });
    });
    el.querySelectorAll(".spk-vol[data-vol]").forEach((sl) => {
      this._wireSlider(sl, (v) =>
        this._hass.callService("media_player", "volume_set", {
          entity_id: sl.dataset.vol,
          volume_level: v,
        }),
      );
    });
  }

  _clearPending(id) {
    delete this._pending[id];
    if (this._pendingTimers[id]) {
      window.clearTimeout(this._pendingTimers[id]);
      delete this._pendingTimers[id];
    }
  }

  // --- Media tab (library tree via browse_media, + search) -----------------
  _renderMedia(el) {
    // Persistent search box + a body we can refresh without disturbing the
    // input (keeps focus while typing / results while scrolling).
    el.innerHTML = `
      <div class="crumb">
        <div class="search-wrap">
          <span class="search-icon">${ICON_SEARCH}</span>
          <input class="search" type="search" placeholder="Search library…" value="${esc(this._media.query)}">
          <button class="search-clear" data-media-clear title="Clear" aria-label="Clear search" ${this._media.query ? "" : "disabled"}>${ICON_CLOSE}</button>
        </div>
      </div>
      <div class="media-body"></div>`;

    const input = el.querySelector(".search");
    input?.addEventListener("input", (e) => this._onSearchInput(e.target.value));
    el.querySelector("[data-media-clear]")?.addEventListener("click", () => {
      this._media.query = "";
      this._media.results = null;
      this._renderActiveTab();
    });
    this._renderMediaBody();
    // Keep the caret at the end after a value-preserving re-render.
    if (input && this._media.query) {
      input.focus();
      const n = input.value.length;
      input.setSelectionRange(n, n);
    }
  }

  _mediaBodyEl() {
    return this.shadowRoot?.querySelector(".media-body");
  }

  _onSearchInput(value) {
    this._media.query = value;
    // Live-toggle the embedded clear button — the input itself isn't rebuilt
    // per keystroke (keeps focus/caret), so flip its enabled state here.
    const clear = this.shadowRoot?.querySelector("[data-media-clear]");
    if (clear) clear.disabled = value.length === 0;
    window.clearTimeout(this._searchTimer);
    if (!value.trim()) {
      this._media.results = null;
      this._renderMediaBody();
      return;
    }
    // Debounce so we don't fire a query per keystroke.
    this._searchTimer = window.setTimeout(() => this._runSearch(value.trim()), 350);
  }

  async _runSearch(query) {
    const m = this._media;
    m.searching = true;
    m.searchErr = "";
    this._renderMediaBody();
    try {
      const res = await this._hass.connection.sendMessagePromise({
        type: "ondaire/search",
        entity_id: this._config.entity,
        query,
      });
      // Ignore a stale response if the query moved on.
      if (m.query.trim() !== query) return;
      m.results = res.items || [];
    } catch (err) {
      m.searchErr = err.message || String(err);
    }
    m.searching = false;
    this._renderMediaBody();
  }

  _renderMediaBody() {
    const body = this._mediaBodyEl();
    if (!body) return;
    const m = this._media;

    // Search mode.
    if (m.query.trim()) {
      if (m.searching) return void (body.innerHTML = `<div class="muted">Searching…</div>`);
      if (m.searchErr) return void (body.innerHTML = `<div class="error">${esc(m.searchErr)}</div>`);
      const items = m.results || [];
      body.innerHTML = `<div class="list">${
        items
          .map((c) => {
            const cid = esc(c.media_content_id);
            const ct = esc(c.media_content_type);
            if (c.can_expand) {
              // Album/folder hit: open it, or add the whole thing to the queue.
              return `<div class="row">
                <button class="row" style="flex:1;padding:0" data-expand-search="${cid}" data-type="${ct}">
                  <span>${ICON_FOLDER}</span><span class="label">${esc(c.title)}</span>
                </button>
                <button class="icon-btn small" data-enqdir="${cid}" title="Add folder to queue">${ICON_PLUS}</button>
              </div>`;
            }
            return `<div class="row">
              <span>${ICON_NOTE_SMALL}</span><span class="label">${esc(c.title)}</span>
              <button class="icon-btn small" data-play="${cid}" data-type="${ct}" title="Play now">${ICON_PLAY}</button>
              <button class="icon-btn small" data-enq="${cid}" data-type="${ct}" title="Add to queue">${ICON_PLUS}</button>
            </div>`;
          })
          .join("") || `<div class="muted">No matches</div>`
      }</div>`;
      this._wireMediaItemButtons(body);
      return;
    }

    // Browse mode.
    if (m.loading) return void (body.innerHTML = `<div class="muted">Loading…</div>`);
    if (m.error) return void (body.innerHTML = `<div class="error">${esc(m.error)}</div>`);
    if (!m.cur) {
      this._browseMedia("library", "library", []);
      body.innerHTML = `<div class="muted">Loading…</div>`;
      return;
    }
    const children = m.cur.children || [];
    body.innerHTML = `
      ${m.stack.length ? `<div class="crumb"><button class="text-btn" data-media-up>← Back</button></div>` : ""}
      <div class="list">
        ${
          children
            .map((c) => {
              const cid = esc(c.media_content_id);
              const ct = esc(c.media_content_type);
              if (c.can_expand) {
                // Folder: click name to open; [+] enqueues the whole folder.
                return `<div class="row">
                  <button class="row" style="flex:1;padding:0" data-expand="${cid}" data-type="${ct}">
                    <span>${ICON_FOLDER}</span><span class="label">${esc(c.title)}</span>
                  </button>
                  <button class="icon-btn small" data-enqdir="${cid}" title="Add folder to queue">${ICON_PLUS}</button>
                </div>`;
              }
              const play = c.can_play ? `<button class="icon-btn small" data-play="${cid}" data-type="${ct}" title="Play now">${ICON_PLAY}</button>` : "";
              const add = c.can_play ? `<button class="icon-btn small" data-enq="${cid}" data-type="${ct}" title="Add to queue">${ICON_PLUS}</button>` : "";
              return `<div class="row">
                <span>${ICON_NOTE_SMALL}</span><span class="label">${esc(c.title)}</span>${play}${add}
              </div>`;
            })
            .join("") || `<div class="muted">Empty</div>`
        }
      </div>`;

    body.querySelector("[data-media-up]")?.addEventListener("click", () => {
      const prev = m.stack.pop() || { id: "library", type: "library" };
      this._browseMedia(prev.id, prev.type, m.stack.slice());
    });
    body.querySelectorAll("[data-expand]").forEach((b) =>
      b.addEventListener("click", () => {
        m.stack.push({ id: m.cur.media_content_id, type: m.cur.media_content_type });
        this._browseMedia(b.dataset.expand, b.dataset.type, m.stack.slice());
      }),
    );
    this._wireMediaItemButtons(body);
  }

  _wireMediaItemButtons(scope) {
    scope.querySelectorAll("[data-play]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        this._call("play_media", { media_content_id: b.dataset.play, media_content_type: b.dataset.type });
      }),
    );
    scope.querySelectorAll("[data-enq]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        this._call("play_media", {
          media_content_id: b.dataset.enq,
          media_content_type: b.dataset.type,
          enqueue: "add",
        });
      }),
    );
    scope.querySelectorAll("[data-enqdir]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        this._hass.connection.sendMessagePromise({
          type: "ondaire/enqueue_dir",
          entity_id: this._config.entity,
          content_id: b.dataset.enqdir,
        });
      }),
    );
    // Search-result folder → jump into it in browse mode (clears the search).
    scope.querySelectorAll("[data-expand-search]").forEach((b) =>
      b.addEventListener("click", () =>
        this._openSearchFolder(b.dataset.expandSearch, b.dataset.type),
      ),
    );
  }

  _openSearchFolder(contentId, contentType) {
    const m = this._media;
    m.query = "";
    m.results = null;
    m.stack = [{ id: "library", type: "library" }]; // Back → library root
    m.cur = null;
    m.loading = true; // suppresses the auto-"library" browse in render
    this._renderActiveTab(); // reset the (now empty) search box
    this._browseMedia(contentId, contentType, m.stack.slice());
  }

  async _browseMedia(contentId, contentType, stack) {
    const m = this._media;
    m.loading = true;
    m.error = "";
    this._renderMediaBody();
    try {
      const res = await this._browseWS(contentId, contentType);
      m.cur = res;
      m.stack = stack;
    } catch (err) {
      m.error = err.message || String(err);
    }
    m.loading = false;
    this._renderMediaBody();
  }

  _browseWS(contentId, contentType) {
    return this._hass.connection.sendMessagePromise({
      type: "media_player/browse_media",
      entity_id: this._config.entity,
      ...(contentId && contentId !== "root"
        ? { media_content_id: contentId, media_content_type: contentType }
        : {}),
    });
  }

  // --- Streams tab (saved stream presets) ----------------------------------
  _renderStreams(el) {
    const st = this._streams;
    if (st.loading) return void (el.innerHTML = `<div class="muted">Loading…</div>`);
    if (st.error) return void (el.innerHTML = `<div class="error">${esc(st.error)}</div>`);
    if (st.items === null) {
      this._fetchStreams();
      el.innerHTML = `<div class="muted">Loading…</div>`;
      return;
    }
    if (!st.items.length) {
      el.innerHTML = `<div class="muted">No stream presets configured</div>`;
      return;
    }
    el.innerHTML = `<div class="list">${st.items
      .map(
        (c) => `<button class="row" data-play="${esc(c.media_content_id)}" data-type="${esc(c.media_content_type)}">
          <span>${ICON_NOTE_SMALL}</span><span class="label">${esc(c.title)}</span>${ICON_PLAY}
        </button>`,
      )
      .join("")}</div>`;
    el.querySelectorAll("[data-play]").forEach((b) =>
      b.addEventListener("click", () =>
        this._call("play_media", { media_content_id: b.dataset.play, media_content_type: b.dataset.type }),
      ),
    );
  }

  async _fetchStreams() {
    const st = this._streams;
    st.loading = true;
    st.error = "";
    try {
      const res = await this._browseWS("presets", "presets");
      st.items = res.children || [];
    } catch (err) {
      st.error = err.message || String(err);
    }
    st.loading = false;
    if (this._tab === "streams") this._renderActiveTab();
  }

  // --- Queue tab (ondaire websocket) ---------------------------------------
  _renderQueue(el) {
    const q = this._queue;
    const curUri = this._stateObj?.attributes.media_content_id || "";
    const curRev = this._stateObj?.attributes.ondaire_queue_rev ?? null;
    // Refetch when the now-playing track changed or the queue was mutated since
    // the last load (covers a switch INTO this tab with a stale cache).
    if (q.items !== null && (q.forUri !== curUri || q.forRev !== curRev) && !q.loading) {
      q.items = null;
    }
    if (q.loading) return void (el.innerHTML = `<div class="muted">Loading…</div>`);
    if (q.error) {
      el.innerHTML = `<div class="error">${esc(q.error)}</div>
        <button class="text-btn" data-q-refresh>Retry</button>`;
      el.querySelector("[data-q-refresh]")?.addEventListener("click", () => this._fetchQueue());
      return;
    }
    if (q.items === null) {
      this._fetchQueue();
      el.innerHTML = `<div class="muted">Loading…</div>`;
      return;
    }
    if (!q.items.length) {
      el.innerHTML = `<div class="muted">Queue is empty</div>
        <button class="text-btn" data-q-refresh>Refresh</button>`;
      el.querySelector("[data-q-refresh]")?.addEventListener("click", () => this._fetchQueue());
      return;
    }
    el.innerHTML = `
      <div class="list">
        ${q.items
          .map((it, i) => {
            const label = it.title || it.uri;
            const sub = it.artist ? ` <span class="sub2">· ${esc(it.artist)}</span>` : "";
            return `<div class="row">
              <span class="label">${i + 1}. ${esc(label)}${sub}</span>
              <button class="icon-btn small" data-qplay="${i}" data-uri="${esc(it.uri)}" title="Play now">${ICON_PLAY}</button>
              <button class="icon-btn small" data-qdel="${i}" data-uri="${esc(it.uri)}" title="Remove">${ICON_TRASH}</button>
            </div>`;
          })
          .join("")}
      </div>
      <button class="text-btn" data-q-refresh>Refresh</button>`;

    el.querySelector("[data-q-refresh]")?.addEventListener("click", () => this._fetchQueue());
    el.querySelectorAll("[data-qplay]").forEach((b) =>
      b.addEventListener("click", () => this._queueAction("play", +b.dataset.qplay, b.dataset.uri)),
    );
    el.querySelectorAll("[data-qdel]").forEach((b) =>
      b.addEventListener("click", () => this._queueAction("remove", +b.dataset.qdel, b.dataset.uri)),
    );
  }

  async _fetchQueue() {
    const q = this._queue;
    q.loading = true;
    q.error = "";
    q.forUri = this._stateObj?.attributes.media_content_id || "";
    q.forRev = this._stateObj?.attributes.ondaire_queue_rev ?? null;
    if (this._tab === "queue") this._renderActiveTab();
    try {
      const res = await this._hass.connection.sendMessagePromise({
        type: "ondaire/queue/list",
        entity_id: this._config.entity,
      });
      q.items = res.items || [];
    } catch (err) {
      q.error = err.message || String(err);
    }
    q.loading = false;
    if (this._tab === "queue") this._renderActiveTab();
  }

  async _queueAction(action, index, uri) {
    try {
      await this._hass.connection.sendMessagePromise({
        type: `ondaire/queue/${action}`,
        entity_id: this._config.entity,
        index,
        uri,
      });
    } catch (err) {
      this._queue.error = err.message || String(err);
    }
    this._fetchQueue();
  }

  // --- Alarms tab (per-room scheduled playback via ondaire websocket) ------
  _renderAlarms(el) {
    const A = this._alarms;
    if (A.editing) return this._renderAlarmEditor(el);
    const curRev = this._stateObj?.attributes.ondaire_alarms_rev ?? null;
    // Refetch on a switch INTO this tab when the digest moved since last load.
    if (A.items !== null && A.forRev !== curRev && !A.loading) {
      A.items = null;
    }
    if (A.loading) return void (el.innerHTML = `<div class="muted">Loading…</div>`);
    if (A.error) {
      el.innerHTML = `<div class="error">${esc(A.error)}</div><button class="text-btn" data-al-retry>Retry</button>`;
      el.querySelector("[data-al-retry]")?.addEventListener("click", () => this._fetchAlarms());
      return;
    }
    if (A.items === null) {
      this._fetchAlarms();
      return void (el.innerHTML = `<div class="muted">Loading…</div>`);
    }
    const rows = A.items
      .map((a) => {
        const next = a.enabled && a.nextUnix ? this._nextLabel(a.nextUnix) : "—";
        return `<div class="al-row ${a.enabled ? "" : "off"}">
          <div class="sw ${a.enabled ? "on" : ""}" data-al-toggle="${esc(a.id)}" role="switch" aria-checked="${a.enabled}" title="${a.enabled ? "Disable" : "Enable"}"></div>
          <div class="al-main">
            <div class="al-label">${esc(a.label || "(no days)")}</div>
            <div class="al-next">${a.enabled ? `next: ${esc(next)}` : "off"} · ${esc(this._alarmMediaLabel(a))}</div>
          </div>
          <button class="icon-btn small" data-al-edit="${esc(a.id)}" title="Edit">${ICON_EDIT}</button>
          <button class="icon-btn small" data-al-del="${esc(a.id)}" title="Delete">${ICON_TRASH}</button>
        </div>`;
      })
      .join("");
    el.innerHTML = `<button class="al-btn al-add" data-al-add>${ICON_PLUS}<span>Add alarm</span></button>
      ${A.items.length ? `<div class="list">${rows}</div>` : `<div class="muted">No alarms for this room</div>`}`;
    el.querySelector("[data-al-add]")?.addEventListener("click", () => this._startAlarmEdit(null));
    el.querySelectorAll("[data-al-edit]").forEach((b) =>
      b.addEventListener("click", () => {
        const a = A.items.find((x) => x.id === b.dataset.alEdit);
        if (a) this._startAlarmEdit(a);
      }),
    );
    el.querySelectorAll("[data-al-del]").forEach((b) =>
      b.addEventListener("click", () => this._deleteAlarm(b.dataset.alDel)),
    );
    el.querySelectorAll("[data-al-toggle]").forEach((b) =>
      b.addEventListener("click", () => {
        const a = A.items.find((x) => x.id === b.dataset.alToggle);
        if (a) this._toggleAlarm(a);
      }),
    );
  }

  // Flip enabled straight from the list row (optimistic; revert on failure).
  async _toggleAlarm(a) {
    const prev = a.enabled;
    a.enabled = !a.enabled;
    this._renderActiveTab();
    const alarm = {
      id: a.id,
      enabled: a.enabled,
      date: a.date || "",
      // Preserve the alarm's own zone; a blank one is filled with HA's
      // configured timezone by the integration (media_player.async_alarm_set).
      tz: a.tz || "",
      days: a.days,
      hour: a.hour,
      min: a.min,
      media: a.media,
      speakers:
        a.speakers?.mode === "set"
          ? { mode: "set", entities: a.speakerEntities || [] }
          : { mode: "asis" },
      volume: a.volume || { mode: "asis" },
    };
    try {
      await this._hass.connection.sendMessagePromise({
        type: "ondaire/alarm/set",
        entity_id: this._config.entity,
        alarm,
      });
    } catch (err) {
      a.enabled = prev; // revert
      this._alarms.error = err.message || String(err);
      this._renderActiveTab();
    }
  }

  _alarmMediaLabel(a) {
    const m = a.media || {};
    if (m.kind === "stream") return "stream";
    const folder = m.folder ? m.folder : "whole library";
    return `playlist: ${folder}${m.shuffle ? " (shuffle)" : ""}`;
  }

  _nextLabel(unix) {
    const WD = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
    const d = new Date(unix * 1000);
    const hh = String(d.getHours()).padStart(2, "0");
    const mm = String(d.getMinutes()).padStart(2, "0");
    return `${WD[d.getDay()]} ${hh}:${mm}`;
  }

  async _fetchAlarms() {
    const A = this._alarms;
    A.loading = true;
    A.error = "";
    A.forRev = this._stateObj?.attributes.ondaire_alarms_rev ?? null;
    if (this._tab === "alarms" && !A.editing) this._renderActiveTab();
    try {
      const res = await this._hass.connection.sendMessagePromise({
        type: "ondaire/alarm/list",
        entity_id: this._config.entity,
      });
      A.items = res.items || [];
    } catch (err) {
      A.error = err.message || String(err);
    }
    A.loading = false;
    if (this._tab === "alarms" && !A.editing) this._renderActiveTab();
  }

  _oneOffDefault() {
    const p2 = (n) => String(n).padStart(2, "0");
    const d = new Date(Date.now() + 60 * 60 * 1000);
    d.setMinutes(0, 0, 0);
    return `${d.getFullYear()}-${p2(d.getMonth() + 1)}-${p2(d.getDate())}T${p2(d.getHours())}:${p2(d.getMinutes())}`;
  }

  _startAlarmEdit(a) {
    const days = [false, false, false, false, false, false, false];
    if (a && Array.isArray(a.days)) a.days.forEach((v, i) => (days[i] = !!v));
    const p2 = (n) => String(n).padStart(2, "0");
    const onceDT = a?.date
      ? `${a.date}T${p2(a.hour || 0)}:${p2(a.min || 0)}`
      : this._oneOffDefault();
    this._alarms.editing = a
      ? {
          id: a.id,
          enabled: !!a.enabled,
          tz: a.tz || "",
          scheduleMode: a.date ? "once" : "weekly",
          onceDT,
          days,
          hour: a.hour || 0,
          min: a.min || 0,
          mediaKind: a.media?.kind || "stream",
          streamId: a.media?.streamId || "",
          folder: a.media?.folder || "",
          shuffle: !!a.media?.shuffle,
          speakersMode: a.speakers?.mode || "asis",
          speakerEntities: [...(a.speakerEntities || [])],
          volumeMode: a.volume?.mode || "asis",
          volPct: Math.round((a.volume?.level ?? 0.4) * 100),
        }
      : {
          id: "",
          enabled: true,
          scheduleMode: "weekly",
          onceDT,
          days,
          hour: 7,
          min: 0,
          mediaKind: "stream",
          streamId: "",
          folder: "",
          shuffle: false,
          speakersMode: "asis",
          speakerEntities: [],
          volumeMode: "asis",
          volPct: 40,
        };
    this._alarms.picker = null;
    this._renderActiveTab();
  }

  _cancelAlarmEdit() {
    this._alarms.editing = null;
    this._alarms.picker = null;
    this._renderActiveTab();
  }

  async _ensureAlarmPresets() {
    if (this._alarms.presets !== null) return;
    try {
      const res = await this._browseWS("presets", "presets");
      this._alarms.presets = res.children || [];
    } catch {
      this._alarms.presets = [];
    }
    if (this._tab === "alarms" && this._alarms.editing) this._renderActiveTab();
  }

  _renderAlarmEditor(el) {
    const d = this._alarms.editing;
    const DAY_DEFS = [[1, "Mo"], [2, "Tu"], [3, "We"], [4, "Th"], [5, "Fr"], [6, "Sa"], [0, "Su"]];
    const hours = Array.from({ length: 24 }, (_, i) => i);
    const mins = [0, 5, 10, 15, 20, 25, 30, 35, 40, 45, 50, 55];
    if (!mins.includes(d.min)) {
      mins.push(d.min);
      mins.sort((a, b) => a - b);
    }
    const p2 = (n) => String(n).padStart(2, "0");

    // media section
    let mediaHtml;
    if (d.mediaKind === "stream") {
      const presets = this._alarms.presets;
      if (presets === null) {
        this._ensureAlarmPresets();
        mediaHtml = `<div class="muted">Loading streams…</div>`;
      } else if (!presets.length) {
        mediaHtml = `<div class="muted">No stream presets — add one in the Streams tab.</div>`;
      } else {
        mediaHtml = `<select class="al-select" data-al-stream>
          <option value="" ${d.streamId ? "" : "selected"} disabled>Choose a stream…</option>
          ${presets
            .map((c) => {
              const id = String(c.media_content_id || "").replace(/^stream:/, "");
              return `<option value="${esc(id)}" ${id === d.streamId ? "selected" : ""}>${esc(c.title)}</option>`;
            })
            .join("")}
        </select>`;
      }
    } else {
      mediaHtml = `<div class="al-picker" data-al-picker></div>
        <label class="al-chk ${d.shuffle ? "on" : ""}" data-al-shuffle>
          <span class="al-box"></span><span>Shuffle</span>
        </label>`;
    }

    // speakers section
    let speakersHtml = "";
    if (d.speakersMode === "set") {
      const speakers = this._playbackIds(this._hass).map((id) => this._hass.states[id]);
      speakersHtml = speakers.length
        ? `<div class="list">${speakers
            .map((s) => {
              const on = d.speakerEntities.includes(s.entity_id);
              return `<label class="al-chk ${on ? "on" : ""}" data-al-spk="${esc(s.entity_id)}">
                <span class="al-box"></span><span>${esc(s.attributes.friendly_name || s.entity_id)}</span>
              </label>`;
            })
            .join("")}</div>`
        : `<div class="muted">No speakers found</div>`;
    }

    // volume section
    const volHtml =
      d.volumeMode === "set"
        ? `<div class="al-vol"><input type="range" min="0" max="100" step="1" value="${d.volPct}" data-al-vol><span class="al-volpct">${d.volPct}%</span></div>`
        : "";

    el.innerHTML = `
      <div class="al-editor">
        <div class="al-editor-head">
          <button class="text-btn" data-al-back>← ${d.id ? "Alarms" : "Cancel"}</button>
          <label class="al-chk ${d.enabled ? "on" : ""}" data-al-enabled>
            <span class="al-box"></span><span>${d.enabled ? "Enabled" : "Disabled"}</span>
          </label>
        </div>

        <div class="al-field">
          <span class="al-lbl">Schedule</span>
          <div class="al-seg" data-al-schedseg>
            <button class="${d.scheduleMode === "weekly" ? "on" : ""}" data-al-schedmode="weekly">Repeat weekly</button>
            <button class="${d.scheduleMode === "once" ? "on" : ""}" data-al-schedmode="once">One-off</button>
          </div>
        </div>

        ${
          d.scheduleMode === "once"
            ? `<div class="al-field">
                 <span class="al-lbl">When</span>
                 <input class="al-dt" type="datetime-local" value="${esc(d.onceDT)}" data-al-once>
                 <span class="al-chosen">Plays once, then removes itself.</span>
               </div>`
            : `<div class="al-field">
                 <span class="al-lbl">Repeat</span>
                 <div class="al-days">${DAY_DEFS.map(
                   ([i, lbl]) => `<button class="al-day ${d.days[i] ? "on" : ""}" data-al-day="${i}">${lbl}</button>`,
                 ).join("")}</div>
               </div>
               <div class="al-field">
                 <span class="al-lbl">Time</span>
                 <div class="al-time">
                   <select data-al-hour>${hours.map((h) => `<option value="${h}" ${h === d.hour ? "selected" : ""}>${p2(h)}</option>`).join("")}</select>
                   <span>:</span>
                   <select data-al-min>${mins.map((m) => `<option value="${m}" ${m === d.min ? "selected" : ""}>${p2(m)}</option>`).join("")}</select>
                 </div>
               </div>`
        }

        <div class="al-field">
          <span class="al-lbl">Media</span>
          <div class="al-seg" data-al-mediaseg>
            <button class="${d.mediaKind === "stream" ? "on" : ""}" data-al-media="stream">Stream</button>
            <button class="${d.mediaKind === "playlist" ? "on" : ""}" data-al-media="playlist">Playlist</button>
          </div>
          ${mediaHtml}
        </div>

        <div class="al-field">
          <span class="al-lbl">Speakers</span>
          <div class="al-seg" data-al-spkseg>
            <button class="${d.speakersMode === "asis" ? "on" : ""}" data-al-spkmode="asis">Leave as is</button>
            <button class="${d.speakersMode === "set" ? "on" : ""}" data-al-spkmode="set">Join a set</button>
          </div>
          ${speakersHtml}
        </div>

        <div class="al-field">
          <span class="al-lbl">Volume</span>
          <div class="al-seg" data-al-volseg>
            <button class="${d.volumeMode === "asis" ? "on" : ""}" data-al-volmode="asis">Leave as is</button>
            <button class="${d.volumeMode === "set" ? "on" : ""}" data-al-volmode="set">Set to</button>
          </div>
          ${volHtml}
        </div>

        <div class="al-actions">
          ${d.id ? `<button class="al-btn danger" data-al-editdel>Delete</button>` : ""}
          <span class="spacer"></span>
          <button class="al-btn" data-al-back2>Cancel</button>
          <button class="al-btn primary" data-al-save>Save</button>
        </div>
      </div>`;

    this._wireAlarmEditor(el, d);
    if (d.mediaKind === "playlist") this._renderAlarmPicker(el.querySelector("[data-al-picker]"), d);
  }

  _wireAlarmEditor(el, d) {
    const rerender = () => this._renderActiveTab();
    el.querySelector("[data-al-back]")?.addEventListener("click", () => this._cancelAlarmEdit());
    el.querySelector("[data-al-back2]")?.addEventListener("click", () => this._cancelAlarmEdit());
    el.querySelector("[data-al-save]")?.addEventListener("click", () => this._saveAlarm());
    el.querySelector("[data-al-editdel]")?.addEventListener("click", () => {
      if (d.id) this._deleteAlarm(d.id);
    });

    el.querySelector("[data-al-enabled]")?.addEventListener("click", () => {
      d.enabled = !d.enabled;
      rerender();
    });
    el.querySelectorAll("[data-al-schedmode]").forEach((b) =>
      b.addEventListener("click", () => {
        d.scheduleMode = b.dataset.alSchedmode;
        rerender();
      }),
    );
    el.querySelector("[data-al-once]")?.addEventListener("change", (e) => (d.onceDT = e.target.value));
    el.querySelectorAll("[data-al-day]").forEach((b) =>
      b.addEventListener("click", () => {
        const i = +b.dataset.alDay;
        d.days[i] = !d.days[i];
        b.classList.toggle("on", d.days[i]);
      }),
    );
    el.querySelector("[data-al-hour]")?.addEventListener("change", (e) => (d.hour = +e.target.value));
    el.querySelector("[data-al-min]")?.addEventListener("change", (e) => (d.min = +e.target.value));

    el.querySelectorAll("[data-al-media]").forEach((b) =>
      b.addEventListener("click", () => {
        d.mediaKind = b.dataset.alMedia;
        rerender();
      }),
    );
    el.querySelector("[data-al-stream]")?.addEventListener("change", (e) => (d.streamId = e.target.value));
    el.querySelector("[data-al-shuffle]")?.addEventListener("click", () => {
      d.shuffle = !d.shuffle;
      rerender();
    });

    el.querySelectorAll("[data-al-spkmode]").forEach((b) =>
      b.addEventListener("click", () => {
        d.speakersMode = b.dataset.alSpkmode;
        rerender();
      }),
    );
    el.querySelectorAll("[data-al-spk]").forEach((b) =>
      b.addEventListener("click", () => {
        const id = b.dataset.alSpk;
        const i = d.speakerEntities.indexOf(id);
        if (i >= 0) d.speakerEntities.splice(i, 1);
        else d.speakerEntities.push(id);
        b.classList.toggle("on", d.speakerEntities.includes(id));
      }),
    );

    el.querySelectorAll("[data-al-volmode]").forEach((b) =>
      b.addEventListener("click", () => {
        d.volumeMode = b.dataset.alVolmode;
        rerender();
      }),
    );
    const vol = el.querySelector("[data-al-vol]");
    if (vol) {
      const pct = el.querySelector(".al-volpct");
      vol.addEventListener("input", (e) => {
        d.volPct = +e.target.value;
        if (pct) pct.textContent = `${d.volPct}%`;
      });
    }
  }

  // Folder picker: navigate the library (folders only) and select the current
  // directory as the playlist source. content_id "library" → "", "dir:<rel>/" → "<rel>".
  _folderFromContentId(cid) {
    if (!cid || cid === "library" || cid === "root") return "";
    return cid.startsWith("dir:") ? cid.slice(4).replace(/\/$/, "") : "";
  }

  _renderAlarmPicker(container, d) {
    if (!container) return;
    const A = this._alarms;
    if (!A.picker) A.picker = { id: "library", stack: [], cur: null, loading: false, error: "" };
    const pk = A.picker;
    const chosen = d.folder === "" ? "whole library" : d.folder;

    if (pk.loading) {
      container.innerHTML = `<div class="muted">Loading…</div>`;
      return;
    }
    if (pk.error) {
      container.innerHTML = `<div class="error">${esc(pk.error)}</div>`;
      return;
    }
    if (!pk.cur) {
      this._browseAlarmFolder("library", "library", []);
      container.innerHTML = `<div class="muted">Loading…</div>`;
      return;
    }
    const folders = (pk.cur.children || []).filter((c) => c.can_expand);
    container.innerHTML = `
      <div class="al-picker-head">
        ${pk.stack.length ? `<button class="text-btn" data-al-pkup>← Back</button>` : ""}
        <span class="al-chosen">Selected: <b>${esc(chosen)}</b></span>
        <button class="al-btn" data-al-pkuse>Use this folder</button>
      </div>
      <div class="list">
        ${
          folders
            .map(
              (c) =>
                `<button class="row" data-al-pkinto="${esc(c.media_content_id)}" data-type="${esc(c.media_content_type)}">
              ${ICON_FOLDER}<span class="label">${esc(c.title)}</span>
            </button>`,
            )
            .join("") || `<div class="muted">No sub-folders</div>`
        }
      </div>`;

    container.querySelector("[data-al-pkup]")?.addEventListener("click", () => {
      const prev = pk.stack.pop() || { id: "library", type: "library" };
      this._browseAlarmFolder(prev.id, prev.type, pk.stack.slice());
    });
    container.querySelector("[data-al-pkuse]")?.addEventListener("click", () => {
      d.folder = this._folderFromContentId(pk.cur.media_content_id);
      this._renderActiveTab();
    });
    container.querySelectorAll("[data-al-pkinto]").forEach((b) =>
      b.addEventListener("click", () => {
        pk.stack.push({ id: pk.cur.media_content_id, type: pk.cur.media_content_type });
        this._browseAlarmFolder(b.dataset.alPkinto, b.dataset.type, pk.stack.slice());
      }),
    );
  }

  async _browseAlarmFolder(contentId, contentType, stack) {
    const pk = this._alarms.picker;
    pk.loading = true;
    pk.error = "";
    const box = this.shadowRoot?.querySelector("[data-al-picker]");
    if (box) box.innerHTML = `<div class="muted">Loading…</div>`;
    try {
      const res = await this._browseWS(contentId, contentType);
      pk.cur = res;
      pk.stack = stack;
    } catch (err) {
      pk.error = err.message || String(err);
    }
    pk.loading = false;
    // Re-render only the picker sub-area (the editor form is untouched).
    if (this._tab === "alarms" && this._alarms.editing?.mediaKind === "playlist") {
      this._renderAlarmPicker(this.shadowRoot?.querySelector("[data-al-picker]"), this._alarms.editing);
    }
  }

  async _saveAlarm() {
    const d = this._alarms.editing;
    if (!d) return;
    if (d.mediaKind === "stream" && !d.streamId) {
      this._alarms.error = "Choose a stream";
      return void this._renderActiveTab();
    }
    // Resolve the schedule: one-off contributes a date + parsed time and no day
    // rule; weekly contributes the day flags + the hour/minute selects.
    let date = "";
    let hour = d.hour;
    let min = d.min;
    let days = d.days;
    if (d.scheduleMode === "once") {
      const [dpart, tpart] = (d.onceDT || "").split("T");
      const [hh, mm] = (tpart || "0:0").split(":");
      date = dpart || "";
      hour = +hh;
      min = +mm;
      days = [false, false, false, false, false, false, false];
    }
    const alarm = {
      id: d.id || undefined,
      enabled: d.enabled,
      date,
      // Blank for new alarms → the integration stamps HA's configured
      // timezone; an existing alarm keeps the zone it was created with.
      tz: d.tz || "",
      days,
      hour,
      min,
      media:
        d.mediaKind === "stream"
          ? { kind: "stream", streamId: d.streamId }
          : { kind: "playlist", folder: d.folder, shuffle: d.shuffle },
      speakers: d.speakersMode === "set" ? { mode: "set", entities: d.speakerEntities } : { mode: "asis" },
      volume: d.volumeMode === "set" ? { mode: "set", level: d.volPct / 100 } : { mode: "asis" },
    };
    try {
      await this._hass.connection.sendMessagePromise({
        type: "ondaire/alarm/set",
        entity_id: this._config.entity,
        alarm,
      });
    } catch (err) {
      this._alarms.error = err.message || String(err);
      return void this._renderActiveTab();
    }
    this._alarms.editing = null;
    this._alarms.picker = null;
    this._alarms.items = null; // force refresh
    this._renderActiveTab();
  }

  async _deleteAlarm(id) {
    try {
      await this._hass.connection.sendMessagePromise({
        type: "ondaire/alarm/delete",
        entity_id: this._config.entity,
        id,
      });
    } catch (err) {
      this._alarms.error = err.message || String(err);
    }
    this._alarms.editing = null;
    this._alarms.items = null;
    this._renderActiveTab();
  }
}

// HA's frontend replaces window.customElements with a scoped-registry polyfill
// AFTER extra modules like this one may already have run; a define made against
// the native registry before the swap is invisible to the polyfill's get(), and
// Lovelace then reports "custom element not found". Register now, and register
// again if/when the registry object is swapped out from under us.
function register() {
  try {
    if (!customElements.get("ondaire-card")) {
      customElements.define("ondaire-card", OndaireCard);
    }
  } catch (e) {
    /* someone else won the race — fine */
  }
}
register();
const initialRegistry = window.customElements;
const registryWatch = setInterval(() => {
  if (window.customElements !== initialRegistry || customElements.get("home-assistant")) {
    register();
    clearInterval(registryWatch);
  }
}, 50);
setTimeout(() => clearInterval(registryWatch), 20000);

window.customCards = window.customCards || [];
window.customCards.push({
  type: "ondaire-card",
  name: "Ondaire",
  description: "Control a single ondaire room — players, media, streams, and queue, all proxied through Home Assistant.",
});
