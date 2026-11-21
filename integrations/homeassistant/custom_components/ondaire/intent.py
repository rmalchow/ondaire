"""Assist intents for grouping ondaire speakers.

HA core ships no join/unjoin intent, so an Assist agent can see ondaire
speakers but has no tool for `media_player.join` / `media_player.unjoin`.
These two handlers fill that gap. Targets are resolved with HA's own matcher
(names, aliases, areas, exposure to the assistant) and restricted to ondaire
entities; the work is delegated to the regular media_player actions, so the
entity's join/unjoin logic (follow the group master) stays the one path.
"""

from __future__ import annotations

from homeassistant.const import ATTR_ENTITY_ID
from homeassistant.core import HomeAssistant, State
from homeassistant.helpers import config_validation as cv
from homeassistant.helpers import entity_registry as er
from homeassistant.helpers import intent

try:  # HA swapped voluptuous for probatio; accept either.
    import probatio as vol
except ImportError:  # pragma: no cover - older cores
    import voluptuous as vol

from .const import DOMAIN

INTENT_JOIN = "OndaireJoinSpeakers"
INTENT_UNJOIN = "OndaireUnjoinSpeakers"
INTENT_QUEUE_LIST = "OndaireGetQueue"
INTENT_QUEUE_REMOVE = "OndaireRemoveFromQueue"
INTENT_QUEUE_CLEAR = "OndaireClearQueue"

_MP = "media_player"
_PREF_AREA = "preferred_area_id"
_PREF_FLOOR = "preferred_floor_id"


async def async_setup_intents(hass: HomeAssistant) -> None:
    """Intent-platform hook: core's `intent` integration calls this once."""
    registered = {h.intent_type for h in intent.async_get(hass)}
    for handler in (
        JoinSpeakersIntent(),
        UnjoinSpeakersIntent(),
        GetQueueIntent(),
        RemoveFromQueueIntent(),
        ClearQueueIntent(),
    ):
        if handler.intent_type not in registered:
            intent.async_register(hass, handler)


def ondaire_states(hass: HomeAssistant) -> list[State]:
    """Current states of all ondaire media_player entities."""
    reg = er.async_get(hass)
    return [
        s
        for s in hass.states.async_all(_MP)
        if (e := reg.async_get(s.entity_id)) is not None and e.platform == DOMAIN
    ]


def _slot(slots: dict, key: str) -> str | None:
    val = slots.get(key, {}).get("value")
    return val.strip() if isinstance(val, str) and val.strip() else None


def _match(
    intent_obj: intent.Intent,
    states: list[State],
    name: str | None,
    area: str | None,
    slots: dict,
) -> list[State]:
    """Resolve name/area against ondaire states, raising on no match."""
    if not name and not area:
        raise intent.IntentHandleError("Name a speaker or a room")
    constraints = intent.MatchTargetsConstraints(
        name=name,
        area_name=area,
        domains={_MP},
        assistant=intent_obj.assistant,
    )
    preferences = intent.MatchTargetsPreferences(
        area_id=_slot(slots, _PREF_AREA), floor_id=_slot(slots, _PREF_FLOOR)
    )
    result = intent.async_match_targets(
        intent_obj.hass, constraints, preferences, states=states
    )
    if not result.is_match:
        raise intent.MatchFailedError(
            result=result, constraints=constraints, preferences=preferences
        )
    return result.states


def _leader_of(state: State) -> str:
    """Entity id of the group master a speaker belongs to (itself if alone)."""
    members = state.attributes.get("group_members") or []
    return members[0] if members else state.entity_id


def _names(states: list[State]) -> str:
    return ", ".join(s.name for s in states)


_PREF_SCHEMA = {
    vol.Optional(_PREF_AREA): cv.string,
    vol.Optional(_PREF_FLOOR): cv.string,
}


class JoinSpeakersIntent(intent.IntentHandler):
    """Add speakers/rooms to another speaker's or room's playback group."""

    intent_type = INTENT_JOIN
    platforms = {_MP}
    description = (
        "Groups ondaire speakers so they play the same audio in sync. "
        "`name`/`area` pick the speaker(s) to add; `leader_name`/`leader_area` "
        "pick the speaker or room whose group they join (they then play what "
        "it plays). Example: 'play the living room in the kitchen too' -> "
        "area=Kitchen, leader_area=Living Room."
    )

    @property
    def slot_schema(self) -> dict:
        return {
            vol.Optional("name"): cv.string,
            vol.Optional("area"): cv.string,
            vol.Optional("leader_name"): cv.string,
            vol.Optional("leader_area"): cv.string,
            **_PREF_SCHEMA,
        }

    async def async_handle(self, intent_obj: intent.Intent) -> intent.IntentResponse:
        hass = intent_obj.hass
        slots = self.async_validate_slots(intent_obj.slots)
        states = ondaire_states(hass)

        leaders = _match(
            intent_obj, states,
            _slot(slots, "leader_name"), _slot(slots, "leader_area"), slots,
        )
        masters = {_leader_of(s) for s in leaders}
        if len(masters) > 1:
            raise intent.IntentHandleError(
                f"'{_names(leaders)}' are in different groups; name one speaker to join"
            )
        leader = masters.pop()

        candidates = _match(
            intent_obj, states, _slot(slots, "name"), _slot(slots, "area"), slots
        )
        members = [s for s in candidates if s.entity_id != leader]
        if not members:
            raise intent.IntentHandleError("Those speakers are already the group leader")

        await hass.services.async_call(
            _MP,
            "join",
            {ATTR_ENTITY_ID: leader, "group_members": [s.entity_id for s in members]},
            blocking=True,
            context=intent_obj.context,
        )
        leader_state = hass.states.get(leader)
        leader_name = leader_state.name if leader_state else leader
        response = intent_obj.create_response()
        response.async_set_states(members)
        response.async_set_speech(f"Joined {_names(members)} to {leader_name}")
        return response


class UnjoinSpeakersIntent(intent.IntentHandler):
    """Take speakers/rooms out of their playback group."""

    intent_type = INTENT_UNJOIN
    platforms = {_MP}
    description = (
        "Removes ondaire speakers from their playback group so they play on "
        "their own again. `name`/`area` pick the speaker(s) to remove."
    )

    @property
    def slot_schema(self) -> dict:
        return {
            vol.Optional("name"): cv.string,
            vol.Optional("area"): cv.string,
            **_PREF_SCHEMA,
        }

    async def async_handle(self, intent_obj: intent.Intent) -> intent.IntentResponse:
        hass = intent_obj.hass
        slots = self.async_validate_slots(intent_obj.slots)
        targets = _match(
            intent_obj, ondaire_states(hass),
            _slot(slots, "name"), _slot(slots, "area"), slots,
        )
        await hass.services.async_call(
            _MP,
            "unjoin",
            {ATTR_ENTITY_ID: [s.entity_id for s in targets]},
            blocking=True,
            context=intent_obj.context,
        )
        response = intent_obj.create_response()
        response.async_set_states(targets)
        response.async_set_speech(f"Ungrouped {_names(targets)}")
        return response


# --- queue -------------------------------------------------------------------
# The queue belongs to a group (its master), so a speaker or room resolves to
# the master that owns its queue. Positions are 1-based, as an assistant reads
# them out ("track 3"); the daemon's indexes are 0-based.


def _entity(hass: HomeAssistant, entity_id: str):
    """The live OndaireMediaPlayer object behind entity_id, or None."""
    for entry in hass.config_entries.async_entries(DOMAIN):
        coordinator = getattr(entry, "runtime_data", None)
        for ent in getattr(coordinator, "entities", {}).values():
            if getattr(ent, "entity_id", None) == entity_id:
                return ent
    return None


def _queue_owner(intent_obj: intent.Intent, slots: dict):
    """The entity whose group queue the name/area slots point at."""
    hass = intent_obj.hass
    matched = _match(
        intent_obj, ondaire_states(hass), _slot(slots, "name"), _slot(slots, "area"), slots
    )
    owners: dict[str, object] = {}
    for state in matched:
        ent = _entity(hass, state.entity_id)
        if ent is not None:
            owners.setdefault(ent._target, ent)
    if not owners:
        raise intent.IntentHandleError("That speaker is not available right now")
    if len(owners) > 1:
        raise intent.IntentHandleError(
            f"'{_names(matched)}' play different queues; name one speaker"
        )
    return next(iter(owners.values()))


def _describe(item: dict) -> str:
    title = item.get("title") or item.get("uri", "").rsplit("/", 1)[-1]
    return f"{item['artist']} - {title}" if item.get("artist") else title


_TARGET_SCHEMA = {
    vol.Optional("name"): cv.string,
    vol.Optional("area"): cv.string,
    **_PREF_SCHEMA,
}


class GetQueueIntent(intent.IntentHandler):
    """List the upcoming tracks of a room's queue."""

    intent_type = INTENT_QUEUE_LIST
    platforms = {_MP}
    description = (
        "Lists the upcoming tracks in an ondaire speaker's or room's play queue "
        "(not the track playing now), numbered from 1. `name`/`area` pick the "
        "speaker or room. Use it before removing tracks by position."
    )

    @property
    def slot_schema(self) -> dict:
        return dict(_TARGET_SCHEMA)

    async def async_handle(self, intent_obj: intent.Intent) -> intent.IntentResponse:
        slots = self.async_validate_slots(intent_obj.slots)
        owner = _queue_owner(intent_obj, slots)
        items = await owner.async_queue_list()
        tracks = [
            {"position": i + 1, "title": it.get("title", ""), "artist": it.get("artist", ""),
             "album": it.get("album", ""), "uri": it.get("uri", "")}
            for i, it in enumerate(items)
        ]
        response = intent_obj.create_response()
        response.response_type = intent.IntentResponseType.QUERY_ANSWER
        response.async_set_speech_slots({"queue": tracks, "count": len(tracks)})
        if not tracks:
            response.async_set_speech("The queue is empty")
        else:
            listing = "; ".join(f"{t['position']}. {_describe(t)}" for t in tracks[:50])
            more = f" (and {len(tracks) - 50} more)" if len(tracks) > 50 else ""
            response.async_set_speech(f"{len(tracks)} tracks queued: {listing}{more}")
        return response


class RemoveFromQueueIntent(intent.IntentHandler):
    """Remove upcoming tracks by position or by matching text."""

    intent_type = INTENT_QUEUE_REMOVE
    platforms = {_MP}
    description = (
        "Removes upcoming tracks from an ondaire speaker's or room's queue. "
        "Pass `position` (1 = next track, as listed by OndaireGetQueue) to "
        "remove one track, or `track` to remove every queued track whose "
        "title, artist, album or file name contains that text. "
        "`name`/`area` pick the speaker or room."
    )

    @property
    def slot_schema(self) -> dict:
        return {
            **_TARGET_SCHEMA,
            vol.Optional("position"): vol.All(vol.Coerce(int), vol.Range(min=1)),
            vol.Optional("track"): cv.string,
        }

    async def async_handle(self, intent_obj: intent.Intent) -> intent.IntentResponse:
        slots = self.async_validate_slots(intent_obj.slots)
        position = slots.get("position", {}).get("value")
        text = _slot(slots, "track")
        if position is None and not text:
            raise intent.IntentHandleError("Say which track: a position or a title")
        owner = _queue_owner(intent_obj, slots)
        items = await owner.async_queue_list()
        if position is not None:
            if position > len(items):
                raise intent.IntentHandleError(
                    f"The queue has only {len(items)} tracks"
                )
            picked = [position - 1]
        else:
            needle = text.lower()
            picked = [
                i for i, it in enumerate(items)
                if needle in " ".join(
                    str(it.get(k, "")) for k in ("title", "artist", "album", "uri")
                ).lower()
            ]
            if not picked:
                raise intent.IntentHandleError(f"Nothing queued matches '{text}'")
        # Last first, so earlier indexes stay valid; the uri guards each one
        # against the queue having moved on in the meantime.
        for index in sorted(picked, reverse=True):
            await owner.async_queue_remove(index, items[index].get("uri", ""))
        removed = [_describe(items[i]) for i in picked]
        response = intent_obj.create_response()
        response.async_set_speech_slots({"removed": removed})
        response.async_set_speech(
            f"Removed {removed[0]}" if len(removed) == 1
            else f"Removed {len(removed)} tracks: {'; '.join(removed[:20])}"
        )
        return response


class ClearQueueIntent(intent.IntentHandler):
    """Drop every upcoming track; the current one keeps playing."""

    intent_type = INTENT_QUEUE_CLEAR
    platforms = {_MP}
    description = (
        "Clears an ondaire speaker's or room's play queue: removes every "
        "upcoming track; the track playing now continues. `name`/`area` pick "
        "the speaker or room."
    )

    @property
    def slot_schema(self) -> dict:
        return dict(_TARGET_SCHEMA)

    async def async_handle(self, intent_obj: intent.Intent) -> intent.IntentResponse:
        slots = self.async_validate_slots(intent_obj.slots)
        owner = _queue_owner(intent_obj, slots)
        count = await owner.async_queue_clear()
        response = intent_obj.create_response()
        response.async_set_speech(
            "The queue was already empty" if count == 0
            else f"Cleared {count} tracks from the queue"
        )
        return response
