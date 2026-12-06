"""Tag groups: tags the user told Curator to treat as one.

Mirrors core/taggroups.go. Scenes carrying any member count once for the
group's first member (the canonical tag). The state is JSON in
application_meta under ``tag_groups``:
``{"groups": [["canonical", "member", ...]], "not_same": [["a", "b"]]}``.
"""

from __future__ import annotations

import json
import sqlite3
from dataclasses import dataclass, field

TAG_GROUPS_META_KEY = "tag_groups"


@dataclass(frozen=True)
class TagGroups:
    groups: tuple[tuple[str, ...], ...] = ()
    canon: dict[str, str] = field(default_factory=dict)

    def of(self, tag_id: str) -> str:
        return self.canon.get(tag_id, tag_id)

    def fingerprint(self) -> str:
        return ";".join(
            sorted(f"{group[0]}={','.join(sorted(group[1:]))}" for group in self.groups)
        )


def read_tag_groups(connection: sqlite3.Connection) -> TagGroups:
    row = connection.execute(
        "SELECT value FROM application_meta WHERE key=?", (TAG_GROUPS_META_KEY,)
    ).fetchone()
    if row is None:
        return TagGroups()
    try:
        state = json.loads(row[0])
        raw_groups = state.get("groups") or []
    except (ValueError, AttributeError):
        return TagGroups()
    seen: set[str] = set()
    groups = []
    for group in raw_groups:
        members = []
        for tag_id in group or ():
            if isinstance(tag_id, str) and tag_id and tag_id not in seen:
                seen.add(tag_id)
                members.append(tag_id)
        if len(members) >= 2:
            groups.append(tuple(members))
    canon = {member: group[0] for group in groups for member in group[1:]}
    return TagGroups(tuple(groups), canon)


def tag_group_alias_keys(connection: sqlite3.Connection, endpoint: str) -> list[tuple[str, str]]:
    """Pair each grouped member's lookup keys with its canonical tag's key.

    Mirrors core tagGroupAliasKeys: ("name:<canonical>", "name:<member>")
    and, when the member has an id on the endpoint, ("name:<canonical>",
    "id:<stash id>").
    """
    groups = read_tag_groups(connection)
    if not groups.canon:
        return []
    names: dict[str, str] = {}
    stash_ids: dict[str, str] = {}
    for row in connection.execute(
        """
        SELECT t.tag_id, COALESCE(t.name, ''), COALESCE(ids.stash_id, '')
        FROM source_tag t LEFT JOIN source_tag_stash_id ids ON ids.tag_id=t.tag_id
          AND lower(rtrim(ids.endpoint, '/'))=lower(rtrim(?, '/'))
        """,
        (endpoint,),
    ):
        names[str(row[0])] = str(row[1])
        if row[2]:
            stash_ids[str(row[0])] = str(row[2])
    pairs: list[tuple[str, str]] = []
    for member in sorted(groups.canon):
        canonical = names.get(groups.canon[member], "")
        if not canonical:
            continue
        key = f"name:{canonical.casefold()}"
        if names.get(member):
            pairs.append((key, f"name:{names[member].casefold()}"))
        if stash_ids.get(member):
            pairs.append((key, f"id:{stash_ids[member]}"))
    return pairs
