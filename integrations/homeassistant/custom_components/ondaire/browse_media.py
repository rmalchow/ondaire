"""Media browsing: flat /api/media → a path trie + stream presets."""

from __future__ import annotations

from homeassistant.components.media_player import (
    BrowseError,
    BrowseMedia,
    MediaClass,
    MediaType,
)

from .coordinator import OndaireCoordinator

# media_content_id scheme:
#   "root"          → the two top-level sections
#   "library"       → media library root
#   "dir:<rel>/"    → a library subdirectory
#   "file:<rel>"    → a playable file (also the play URI, sans normalization)
#   "presets"       → the stream-preset section
#   "stream:<id>"   → a playable stream preset
_LIBRARY = "library"
_PRESETS = "presets"


async def async_browse_media(
    coordinator: OndaireCoordinator,
    master: str,
    media_content_id: str | None,
) -> BrowseMedia:
    """Build a BrowseMedia node for the given content id."""
    if not media_content_id or media_content_id == "root":
        return _root()
    if media_content_id == _LIBRARY or media_content_id.startswith("dir:"):
        prefix = "" if media_content_id == _LIBRARY else media_content_id[len("dir:") :]
        if prefix and not prefix.endswith("/"):
            prefix += "/"
        files = await coordinator.async_get_media(master)
        return _library_dir(media_content_id, prefix, [f.path for f in files])
    if media_content_id == _PRESETS:
        return _presets(coordinator)
    raise BrowseError(f"unknown media id: {media_content_id}")


def search_results(files: list[dict]) -> list[BrowseMedia]:
    """Map search-hit MediaFile dicts to playable BrowseMedia items. Title prefers
    the tag title, falling back to the filename; artist is prepended when known."""
    out: list[BrowseMedia] = []
    for f in files:
        path = f.get("path")
        if not isinstance(path, str) or not path:
            continue
        title = f.get("title") or f.get("name") or path
        artist = f.get("artist")
        if artist:
            title = f"{artist} — {title}"
        out.append(
            BrowseMedia(
                media_class=MediaClass.MUSIC,
                media_content_id=f"file:{path}",
                media_content_type=MediaType.MUSIC,
                title=title,
                can_play=True,
                can_expand=False,
            )
        )
    return out


def folder_prefix(media_content_id: str, paths: list[str]) -> str | None:
    """The library prefix a content id names as a FOLDER, or None for a file.

    "library" -> "" (everything); "dir:<rel>[/]" -> "<rel>/". A bare or file:
    path that is not itself a file but has files under it is a folder too —
    an assistant that guesses "Radiohead" or "file:Radiohead" means the folder.
    """
    cid = media_content_id
    if cid == _LIBRARY:
        return ""
    if cid.startswith("dir:"):
        rel = cid[len("dir:") :]
    elif cid.startswith("file:"):
        rel = cid[len("file:") :]
    elif resolve_play_uri(cid) == "file:" + cid:  # bare relative path
        rel = cid
    else:
        return None  # stream:/http(s)/spotify/input: never a folder
    rel = rel.strip("/")
    if not cid.startswith("dir:") and rel in paths:
        return None  # an actual file
    prefix = rel + "/" if rel else ""
    return prefix if any(p.startswith(prefix) for p in paths) else None


def matching_folders(paths: list[str], query: str, within: str = "") -> list[tuple[str, str]]:
    """(prefix-without-slash, leaf name) of every folder under `within` whose
    leaf name contains query (case-insensitive), sorted. The server search is
    file-only, so folders are derived from the flat path list."""
    q = query.strip().lower()
    dir_leaf: dict[str, str] = {}
    for path in paths:
        if not path.startswith(within):
            continue
        parts = path.split("/")
        for i in range(1, len(parts)):  # every ancestor directory
            dir_leaf["/".join(parts[:i])] = parts[i - 1]
    return sorted(
        ((p, leaf) for p, leaf in dir_leaf.items()
         if q in leaf.lower() and (p + "/").startswith(within) and p + "/" != within),
        key=lambda t: t[0].lower(),
    )


def folder_results(folders: list[tuple[str, str]]) -> list[BrowseMedia]:
    """Folder search hits: playable (plays/enqueues every file under it) and
    searchable (an assistant can search inside it)."""
    out: list[BrowseMedia] = []
    for prefix, leaf in folders:
        item = BrowseMedia(
            media_class=MediaClass.DIRECTORY,
            media_content_id=f"dir:{prefix}/",
            media_content_type="directory",
            title=leaf,
            can_play=True,
            can_expand=True,
        )
        item.can_search = True  # attribute set post-init: older cores lack the kwarg
        out.append(item)
    return out


def resolve_play_uri(media_content_id: str) -> str:
    """Normalize a browsed/served id to an ondaire media-source URI.

    file:/stream:/http(s):///spotify/input: pass through; a bare relative path
    folds to file: (matches resolvePlayURI in internal/api/handlers.go).
    """
    cid = media_content_id
    for scheme in ("file:", "stream:", "http://", "https://", "spotify", "input:"):
        if cid.startswith(scheme):
            return cid
    return "file:" + cid


def _root() -> BrowseMedia:
    return BrowseMedia(
        media_class=MediaClass.DIRECTORY,
        media_content_id="root",
        media_content_type="root",
        title="ondaire",
        can_play=False,
        can_expand=True,
        children_media_class=MediaClass.DIRECTORY,
        children=[
            BrowseMedia(
                media_class=MediaClass.DIRECTORY,
                media_content_id=_LIBRARY,
                media_content_type="library",
                title="Library",
                can_play=False,
                can_expand=True,
            ),
            BrowseMedia(
                media_class=MediaClass.DIRECTORY,
                media_content_id=_PRESETS,
                media_content_type="presets",
                title="Stream presets",
                can_play=False,
                can_expand=True,
            ),
        ],
    )


def _library_dir(content_id: str, prefix: str, paths: list[str]) -> BrowseMedia:
    """List immediate children (subdirs + files) of one library directory."""
    subdirs: dict[str, bool] = {}
    files: list[str] = []
    for path in paths:
        if not path.startswith(prefix):
            continue
        rest = path[len(prefix) :]
        head, sep, _ = rest.partition("/")
        if sep:
            subdirs[head] = True  # dedup subdirectory names
        else:
            files.append(path)

    children = [
        BrowseMedia(
            media_class=MediaClass.DIRECTORY,
            media_content_id=f"dir:{prefix}{name}",
            media_content_type="directory",
            title=name,
            can_play=True,
            can_expand=True,
        )
        for name in sorted(subdirs)
    ]
    children += [
        BrowseMedia(
            media_class=MediaClass.MUSIC,
            media_content_id=f"file:{path}",
            media_content_type=MediaType.MUSIC,
            title=path[len(prefix) :],
            can_play=True,
            can_expand=False,
        )
        for path in sorted(files)
    ]

    title = "Library" if content_id == _LIBRARY else prefix.rstrip("/").split("/")[-1]
    return BrowseMedia(
        media_class=MediaClass.DIRECTORY,
        media_content_id=content_id,
        media_content_type="directory",
        title=title,
        can_play=False,
        can_expand=True,
        children_media_class=MediaClass.MUSIC,
        children=children,
    )


def _presets(coordinator: OndaireCoordinator) -> BrowseMedia:
    presets = coordinator.data.stream_presets if coordinator.data else ()
    children = [
        BrowseMedia(
            media_class=MediaClass.MUSIC,
            media_content_id=f"stream:{preset.id}",
            media_content_type=MediaType.MUSIC,
            title=preset.name or preset.url,
            can_play=True,
            can_expand=False,
        )
        for preset in presets
    ]
    return BrowseMedia(
        media_class=MediaClass.DIRECTORY,
        media_content_id=_PRESETS,
        media_content_type="presets",
        title="Stream presets",
        can_play=False,
        can_expand=True,
        children_media_class=MediaClass.MUSIC,
        children=children,
    )
