// REST helpers (J arch §3.2). One function per §9.1 action. Proxy-aware: a call
// targeting another node is issued against /api/<nodeId>/<rest> and the local
// node proxies it (§9.3).

import { pushToast } from "./toast.svelte.js";
import { ZERO_ID } from "./derive.js";

// ApiError carries the server's message for the Toast.
export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

// self id, set once by App after getStatus(); used so base() never self-proxies.
let _selfId = "";
export function setSelfId(id) {
  _selfId = id || "";
}

// base(nodeId?) → "/api" for local (empty / self id), "/api/<nodeId>" otherwise.
export function base(nodeId) {
  if (!nodeId || nodeId === ZERO_ID || nodeId === _selfId) return "/api";
  return "/api/" + nodeId;
}

// req issues a fetch and returns parsed JSON, or throws ApiError. On non-2xx it
// reads {error} or {message} from the body for the toast.
async function req(method, path, body) {
  const opts = { method, headers: {} };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  let resp;
  try {
    resp = await fetch(path, opts);
  } catch (e) {
    throw new ApiError(0, e && e.message ? e.message : "network error");
  }
  let data = null;
  const text = await resp.text();
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }
  if (!resp.ok) {
    const msg =
      (data && (data.error || data.message)) ||
      resp.statusText ||
      "request failed";
    throw new ApiError(resp.status, msg);
  }
  return data;
}

// toasted wraps an action so a failing call surfaces as a toast and rethrows
// (callers may also catch to revert local UI state).
async function toasted(p) {
  try {
    return await p;
  } catch (e) {
    pushToast(e && e.message ? e.message : "action failed", "error");
    throw e;
  }
}

// --- self / cluster (local only) ---
export async function getStatus() {
  return req("GET", "/api/status");
}
export async function getCluster() {
  return req("GET", "/api/cluster");
}
// Per-member STATUS telemetry collected by the master (works for members with no
// reachable HTTP API). Returns [] when this node isn't a master collecting any.
export async function getPlaybackStatuses() {
  return req("GET", "/api/playback/statuses");
}

// --- node actions ---
export function renameNode(nodeId, name) {
  return toasted(req("PATCH", base(nodeId) + "/node", { name }));
}
export function setVolume(nodeId, volume) {
  return toasted(req("PATCH", base(nodeId) + "/node", { volume }));
}
export function setOutputDelay(nodeId, outputDelayMs) {
  return toasted(req("PATCH", base(nodeId) + "/node", { outputDelayMs }));
}
export function setOutputDevice(nodeId, outputDevice) {
  return toasted(req("PATCH", base(nodeId) + "/node", { outputDevice }));
}
export function setChannel(nodeId, channel) {
  return toasted(req("PATCH", base(nodeId) + "/node", { channel }));
}
export function testTone(nodeId) {
  return toasted(req("POST", base(nodeId) + "/tone"));
}
export function setDisabled(nodeId, disabled) {
  return toasted(req("PATCH", base(nodeId) + "/node", { disabled }));
}
// D57: replace the node's Spotify Connect presets (each {id,name,players[]}).
export function setSpotifyEndpoints(nodeId, spotifyEndpoints) {
  return toasted(req("PATCH", base(nodeId) + "/node", { spotifyEndpoints }));
}

// Delete an OFFLINE node from the cluster (tombstone + purge references). Issued
// on the LOCAL master — NOT base(nodeId): the target is offline, so proxying to it
// would fail. The receiving master applies it locally and gossips the deletion.
export function forgetNode(nodeId) {
  return toasted(req("POST", "/api/node/forget", { target: nodeId }));
}

// --- group membership (issued ON the acting node) ---
export function follow(nodeId, targetId) {
  return toasted(req("POST", base(nodeId) + "/follow", { target: targetId }));
}
export function unfollow(nodeId) {
  return toasted(req("POST", base(nodeId) + "/unfollow"));
}

// --- playback-node mutations (MASTER-LOCAL) ---
// A non-gossiping playback node has no HTTP API (D56), so its name/volume/delay/
// group are set on the LOCAL master (which owns the proxied record and drives the
// node over the control plane) — NEVER proxied to the node via base(nodeId).
export function patchPlaybackNode(fields) {
  return toasted(req("POST", "/api/playback/patch", fields));
}

// node-aware routers: a playback node goes through the master-local patch; a normal
// gossiping node uses the per-node / follow endpoints (proxy-aware).
export function nodeRename(node, name) {
  return node.playbackNode
    ? patchPlaybackNode({ node: node.id, name })
    : renameNode(node.id, name);
}
export function nodeSetVolume(node, volume) {
  return node.playbackNode
    ? patchPlaybackNode({ node: node.id, volume })
    : setVolume(node.id, volume);
}
export function nodeSetOutputDelay(node, outputDelayMs) {
  return node.playbackNode
    ? patchPlaybackNode({ node: node.id, outputDelayMs })
    : setOutputDelay(node.id, outputDelayMs);
}
export function nodeSetChannel(node, channel) {
  return node.playbackNode
    ? patchPlaybackNode({ node: node.id, channel })
    : setChannel(node.id, channel);
}
export function assignToGroup(node, masterId) {
  return node.playbackNode
    ? patchPlaybackNode({ node: node.id, following: masterId })
    : follow(node.id, masterId);
}
export function leaveGroup(node) {
  return node.playbackNode
    ? patchPlaybackNode({ node: node.id, following: "" })
    : unfollow(node.id);
}

// --- group naming (LWW from any node; issued locally) ---
export function renameGroup(groupId, name) {
  return toasted(req("POST", "/api/group/name", { group: groupId, name }));
}

// --- stream presets (cluster-wide; LWW from any node; issued locally) ---
// preset = {id?, name, url, auth?: {scheme, user, pass, token}}. Empty id creates.
// Returns {id}. On edit, a scheme with blank secret keeps the stored secret.
export function setStreamPreset(preset) {
  return toasted(req("POST", "/api/stream/presets", preset));
}
export function deleteStreamPreset(id) {
  return toasted(req("POST", "/api/stream/presets/delete", { id }));
}
// playStream plays a saved preset on a group's master (resolves stream:<id> →
// the preset's URL + auth at the master, at play time).
export function playStream(nodeId, presetId) {
  return playOnNode(nodeId, "stream:" + presetId);
}

// --- alarms (per-room scheduled playback; cluster-wide LWW; replicated) ---
// alarm = {id?, room, enabled, days:[7]bool (0=Sun..6=Sat), hour, min,
//   media:{kind:"stream"|"playlist", streamId?, folder?, shuffle?},
//   speakers:{mode:"asis"|"set", nodes?:[]}, volume:{mode:"asis"|"set", level?}}.
// Empty id creates; returns {id}. Alarms ride the cluster snapshot (snapshot.alarms).
export function setAlarm(nodeId, alarm) {
  return toasted(req("POST", base(nodeId) + "/alarms", alarm));
}
export function deleteAlarm(nodeId, id) {
  return toasted(req("POST", base(nodeId) + "/alarms/delete", { id }));
}

// --- media + playback ---
// getMedia lists a node's library, or — with opts.q — searches it (§6): the
// daemon matches name/path and, when a media index is active, tag metadata.
// Returns the same bare MediaFile[] either way.
export function getMedia(nodeId, { q = "", limit = 0 } = {}) {
  let path = base(nodeId) + "/media";
  const params = new URLSearchParams();
  if (q) params.set("q", q);
  if (limit) params.set("limit", String(limit));
  const qs = params.toString();
  if (qs) path += "?" + qs;
  return toasted(req("GET", path));
}
export function play(nodeId, uri) {
  return toasted(req("POST", base(nodeId) + "/play", { uri }));
}

// playOnNode plays `uri` on the master of the group to play. Under the crosswise
// model every node ALWAYS masters its own group, so this is a direct play — no
// takeover dance. Extra args (a snapshot getter, opts) are accepted for call-site
// compatibility and ignored.
export async function playOnNode(nodeId, uri) {
  return play(nodeId, uri);
}
// enqueue appends one or more file URIs to the master's play queue. A fresh idle
// queue auto-plays; an active queue gets them appended to the end.
export function enqueue(masterId, uris) {
  return toasted(req("POST", base(masterId) + "/queue", { uris }));
}
// queueRemove drops the upcoming item at index (0 == next); uri guards the index.
export function queueRemove(masterId, index, uri) {
  return toasted(req("POST", base(masterId) + "/queue/remove", { index, uri }));
}
// queuePlay promotes the upcoming item at index (0 == next) to play now, dropping
// the current track; uri guards the index.
export function queuePlay(masterId, index, uri) {
  return toasted(req("POST", base(masterId) + "/queue/play", { index, uri }));
}
// getQueue pulls the UPCOMING queue items live from the master. The queue is not
// gossiped (only its length + a change marker ride the playback record), so the UI
// fetches the contents here — proxied to the master — when the marker moves. Not
// toasted: it is a background refresh, not a user action.
export function getQueue(masterId) {
  return req("GET", base(masterId) + "/queue");
}
// seek jumps the current track to positionSec (seconds) on the master.
export function seek(masterId, positionSec) {
  return toasted(req("POST", base(masterId) + "/seek", { positionSec }));
}
// next skips to the next queued track (gaplessly).
export function next(masterId) {
  return toasted(req("POST", base(masterId) + "/next"));
}
export function stop(masterId) {
  return toasted(req("POST", base(masterId) + "/stop"));
}
export function pause(masterId) {
  return toasted(req("POST", base(masterId) + "/pause"));
}
export function resume(masterId) {
  return toasted(req("POST", base(masterId) + "/resume"));
}

// --- by-ear calibration: a synchronized alignment signal to a room ---
// Plays an internal "calib:" signal to the master's group so the user can null
// the inter-speaker flam via each node's output delay. Replaces current playback;
// calibrateStop is just /stop. mode: "click" (default) | "noise".
export function calibrateStart(
  masterId,
  { mode = "click", clickHz = 2, level = 0.5 } = {},
) {
  return toasted(
    req("POST", base(masterId) + "/calibrate/start", { mode, clickHz, level }),
  );
}
export function calibrateStop(masterId) {
  return toasted(req("POST", base(masterId) + "/calibrate/stop"));
}

// --- group settings (master only for POST) ---
export function setGroupSettings(masterId, settings) {
  return toasted(req("POST", base(masterId) + "/group/settings", settings));
}

// --- firmware / over-the-air updates (D-OTA) ---

// What can be installed on a board: cached images and catalog entries, merged,
// newest first, each carrying its provenance so a locally-built image is never
// mistaken for a published release.
export async function getFirmware(board) {
  const q = board ? "?board=" + encodeURIComponent(board) : "";
  return req("GET", "/api/firmware" + q);
}

// Upload a custom image. Sent raw rather than as multipart: the body IS the image,
// and the version is read from the image's own embedded descriptor by the master —
// an upload cannot claim to be a version it is not.
export async function uploadFirmware(board, file) {
  let resp;
  try {
    resp = await fetch(
      "/api/firmware/upload?board=" + encodeURIComponent(board),
      {
        method: "POST",
        headers: { "Content-Type": "application/octet-stream" },
        body: file,
      },
    );
  } catch (e) {
    const err = new ApiError(0, e && e.message ? e.message : "network error");
    pushToast(err.message, "error");
    throw err;
  }
  const text = await resp.text();
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  if (!resp.ok) {
    const msg = (data && data.error) || resp.statusText || "upload failed";
    pushToast(msg, "error");
    throw new ApiError(resp.status, msg);
  }
  return data;
}

// Install firmware on ONE node. The credential is passed straight through for this
// request and never stored — not by the master, and not by this module.
export async function updateNodeFirmware({ nodeId, version, credential }) {
  return req("POST", "/api/playback/update", { nodeId, version, credential });
}
