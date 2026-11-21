"""LLM tools platform: hand the grouping intents to Assist-API agents.

Newer HA cores build an agent's tool list from each integration's `llm`
platform instead of from every registered intent, so the intents in
`intent.py` are only reachable by an LLM agent through this file. Older
cores never load this platform; there the intents are picked up directly.
"""

from __future__ import annotations

from homeassistant.components.homeassistant.exposed_entities import (
    async_should_expose,
)
from homeassistant.components.llm import LLMTools
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers import intent
from homeassistant.helpers.llm import (
    LLM_API_ASSIST,
    IntentTool,
    LLMContext,
    ToolAnnotations,
)

from .const import DOMAIN
from .intent import (
    INTENT_JOIN,
    INTENT_QUEUE_CLEAR,
    INTENT_QUEUE_LIST,
    INTENT_QUEUE_REMOVE,
    INTENT_UNJOIN,
    ondaire_states,
)

_TITLES = {
    INTENT_JOIN: "Join speakers",
    INTENT_UNJOIN: "Unjoin speakers",
    INTENT_QUEUE_LIST: "Get queue",
    INTENT_QUEUE_REMOVE: "Remove from queue",
    INTENT_QUEUE_CLEAR: "Clear queue",
}
# All local only. Grouping is reversible; queue edits are not (a removed
# track has to be found and queued again).
_ANNOTATIONS = {
    INTENT_JOIN: ToolAnnotations(destructive=False, idempotent=True, open_world=False),
    INTENT_UNJOIN: ToolAnnotations(destructive=False, idempotent=True, open_world=False),
    INTENT_QUEUE_LIST: ToolAnnotations(
        read_only=True, destructive=False, idempotent=True, open_world=False
    ),
    INTENT_QUEUE_REMOVE: ToolAnnotations(destructive=True, idempotent=False, open_world=False),
    INTENT_QUEUE_CLEAR: ToolAnnotations(destructive=True, idempotent=True, open_world=False),
}


@callback
def async_get_tools(
    hass: HomeAssistant, llm_context: LLMContext, api_id: str
) -> LLMTools | None:
    """Offer the ondaire tools when at least one ondaire speaker is exposed."""
    if api_id != LLM_API_ASSIST or not llm_context.assistant:
        return None
    if not any(
        async_should_expose(hass, llm_context.assistant, s.entity_id)
        for s in ondaire_states(hass)
    ):
        return None
    tools = [
        IntentTool(
            f"{DOMAIN}__{h.intent_type}",
            h,
            title=_TITLES[h.intent_type],
            integration=DOMAIN,
            annotations=_ANNOTATIONS[h.intent_type],
        )
        for h in intent.async_get(hass)
        if h.intent_type in _TITLES
    ]
    return LLMTools(tools=tools) if tools else None
