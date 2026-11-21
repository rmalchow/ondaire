# ondaire — Home Assistant integration

A Home Assistant custom integration that controls [ondaire](../../), the
multi-room synchronized-audio daemon. It talks to a **room (master) node's**
HTTP API and mirrors live cluster state from that node's WebSocket feed, so
adding one node reaches the whole cluster.

Every ondaire node — a room (`master`) or a player (`playback`, e.g. an ESP32
speaker) — becomes **one `media_player` entity**. Grouping uses HA's
join/unjoin, mapped to ondaire follow/unfollow (the Sonos/HEOS convention).

## What it does

- **Playback**: play / pause / resume / stop / next / seek (seek is gated to
  seekable sources; live streams surface *not seekable* gracefully).
- **Volume**: per-node volume slider; mute is emulated (ondaire has no mute
  field — the pre-mute level is restored on unmute). ESP32 player volume is set
  master-side via `playback/patch`.
- **Grouping**: join a room into another room's group (follow) / unjoin
  (unfollow). `group_members` lists the group master first.
- **Assist / voice**: HA core has no grouping or queue intents, so the
  integration adds them. All target speakers by name, alias or area and only
  match speakers exposed to the assistant:
  - `OndaireJoinSpeakers` / `OndaireUnjoinSpeakers`: group speakers; joining
    always follows the target's group master ("play the living room in the
    kitchen too", "ungroup the kitchen").
  - `OndaireGetQueue`: list the upcoming tracks, numbered from 1.
  - `OndaireRemoveFromQueue`: remove one track by `position`, or every
    queued track whose title, artist, album or file name contains `track`.
  - `OndaireClearQueue`: drop every upcoming track; the current one keeps
    playing.

  LLM agents get these as tools automatically when the agent's "Control Home
  Assistant" setting is **Assist**.
  The built-in sentence agent needs custom sentences, for example
  `<config>/custom_sentences/en/ondaire.yaml`:

  ```yaml
  language: en
  intents:
    OndaireJoinSpeakers:
      data:
        - sentences:
            - "(join|add) [the] {area} to [the] {leader_area}"
    OndaireUnjoinSpeakers:
      data:
        - sentences:
            - "(ungroup|unjoin|separate) [the] {area}"
  lists:
    leader_area:
      wildcard: true
  ```
- **Browse & play**: browse the media library (a path tree built from the flat
  `/api/media` list) and saved stream presets, then play or enqueue.
- **Now playing**: title / artist / album / duration / position, plus cover art
  (remote `artUrl` when present, else the master's `/cover` endpoint).
- **Live push**: state tracks the cluster over the WebSocket; if the connected
  master goes away the integration fails over to another master automatically.

## Installation

### One-liner (install and update)

On the machine that holds Home Assistant's config folder (Home Assistant OS:
the *Terminal & SSH* add-on; Docker: the host; venv: the host, with `sudo`):

```bash
curl -fsSL https://ondaire.net/ondaire-hacs.sh | bash
```

It finds the config folder, downloads the latest `ondaire-hacs.zip`, checks it
against the published checksum, backs up an existing copy to
`<config>/.ondaire-backup/`, installs to `<config>/custom_components/ondaire`,
and offers to restart Home Assistant (via `ha core restart`, `docker restart`
or `systemctl`). Options go after `bash -s --`: `--config DIR`, `--restart`,
`--no-restart`. With `HA_URL` and `HA_TOKEN` (a long-lived access token) set,
it can also restart through the REST API.

### Manual

Copy the component into your Home Assistant config directory:

```
<config>/custom_components/ondaire/
```

i.e. copy `custom_components/ondaire` from this folder to
`<config>/custom_components/ondaire`, then restart Home Assistant. On a tagged
release the CI publishes a ready-made `ondaire-hacs.zip` that contains only the
`ondaire/` folder — unzip it into `<config>/custom_components/` and restart.

### HACS (optional — for automatic updates)

HACS pulls from a GitHub repository, so use the GitHub mirror
(`github.com/rmalchow/ondaire`) as a **custom repository**:

1. HACS → ⋮ → *Custom repositories* → add the repo URL, category *Integration*.
2. Install **ondaire**, then restart Home Assistant.

`hacs.json` declares `content_in_root: false`, so HACS looks under
`custom_components/`.

> Future: this may be submitted to Home Assistant core, at which point it would
> ship built in and this custom install would no longer be needed.

## Lovelace card

Installing the integration also registers an **`ondaire-card`** Lovelace card —
no manual "Add resource" step needed. It renders one room in ondaire's own
idiom (art, progress bar, transport, volume, grouping, library/preset browsing)
instead of the stock media-control card, and every action is a normal HA
service call or the `media_player/browse_media` websocket command: the browser
only ever talks to Home Assistant, which proxies to the ondaire master.

After first install (or an update to this component), **hard-refresh** your
browser once so it picks up the new frontend module. Then add one card per
room:

```yaml
type: custom:ondaire-card
entity: media_player.xh
```

## Configuration

The integration is set up from the UI (`config_flow`), no YAML.

- **Auto-discovery**: master nodes advertise over mDNS (`_ondaire._tcp`), so HA
  discovers them and offers a one-click *Add*. (Player-only nodes have no API
  and are intentionally ignored as entry points; they still appear as entities
  once a master is added.)
- **Manual**: *Settings → Devices & services → Add integration → ondaire*, then
  enter the host and port of any room node (default port **8080**).

A cluster is de-duplicated by its lowest master id, so discovering a second
master of the same cluster won't create a duplicate entry.

## Requirements

- Ondaire ≥ the release matching this component's `version`, reachable on the
  local network (no auth — trusted LAN).
- Nothing to install: the component uses only Home Assistant-provided libraries.

## Debugging

```yaml
logger:
  logs:
    custom_components.ondaire: debug
```
