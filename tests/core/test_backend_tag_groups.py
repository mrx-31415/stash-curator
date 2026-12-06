"""Same tags: suggested pairs, grouping, keeping apart, and undo."""

from __future__ import annotations

import json
import sqlite3
import threading
from http.server import HTTPServer
from pathlib import Path

import pytest

from curator.core import core_binary
from curator.model import PreferenceModelBuilder
from tests.core.test_backend import PLUGIN_DIR, _StubStash, payload, run_backend
from tests.model.test_builder import REFERENCE_MS, _database

# Two names for one thing on nearly the same scenes, and an act that only
# sometimes goes with them.
BOTH = tuple(f"b{i:02d}" for i in range(25))
NURU_ONLY = ("n00", "n01")
SOMETIMES = tuple(f"s{i:02d}" for i in range(25))


def _make_sidecar(path: Path) -> None:
    connection = _database(path)
    try:
        connection.executemany(
            "INSERT INTO source_tag(tag_id, name, source_hash) VALUES (?, ?, ?)",
            (
                ("nuru", "Nuru", "nuru"),
                ("massage", "Nuru Massage", "massage"),
                ("oil", "Oil", "oil"),
            ),
        )
        scenes = {scene: ("nuru", "massage") for scene in BOTH}
        scenes.update({scene: ("nuru",) for scene in NURU_ONLY})
        scenes.update({scene: ("oil",) for scene in SOMETIMES})
        for scene in BOTH[:5]:
            scenes[scene] = (*scenes[scene], "oil")
        connection.executemany(
            "INSERT INTO source_scene(scene_id, title, studio_id, source_hash)"
            " VALUES (?, ?, 'studio-2', ?)",
            ((scene, scene.upper(), scene) for scene in scenes),
        )
        connection.executemany(
            "INSERT INTO scene_tag(scene_id, tag_id, provenance) VALUES (?, ?, 'scene')",
            ((scene, tag) for scene, tags in scenes.items() for tag in tags),
        )
        PreferenceModelBuilder(connection, clock_ms=lambda: REFERENCE_MS).build()
        connection.commit()
    finally:
        connection.close()


@pytest.fixture(scope="module")
def binary() -> Path:
    path = core_binary()
    if path is None:
        pytest.skip("curator-core binary not built; run scripts/verify core")
    return path


@pytest.fixture(scope="module")
def stub_stash() -> str:
    server = HTTPServer(("127.0.0.1", 0), _StubStash)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    yield f"http://127.0.0.1:{server.server_port}"
    server.shutdown()


def _run(binary: Path, sidecar: Path, stash: str, op: str, **args: object) -> dict:
    out = json.loads(run_backend(binary, PLUGIN_DIR, payload(op, sidecar, stash, **args)).stdout)
    assert "error" not in out, out
    return out["output"]


def _pairs(result: dict) -> list[tuple[str, str]]:
    return [(item["left"]["tag_id"], item["right"]["tag_id"]) for item in result["suggestions"]]


def _requested(sidecar: Path) -> int:
    connection = sqlite3.connect(sidecar)
    try:
        return connection.execute(
            "SELECT requested_generation FROM model_update_state WHERE singleton=1"
        ).fetchone()[0]
    finally:
        connection.close()


def test_suggests_groups_and_keeps_answers_apart(
    binary: Path, stub_stash: str, tmp_path: Path
) -> None:
    sidecar = tmp_path / "curator.sqlite3"
    _make_sidecar(sidecar)

    # Only the pair that nearly always coincides; the bigger tag leads.
    first = _run(binary, sidecar, stub_stash, "get_tag_groups")
    assert _pairs(first) == [("nuru", "massage")]
    assert first["groups"] == []
    # Every tag on a scene can be grouped by hand, by name.
    names = [tag["name"] for tag in first["tags"]]
    assert {"Nuru", "Nuru Massage", "Oil"} <= set(names)
    assert names == sorted(names, key=str.lower)

    before = _requested(sidecar)
    grouped = _run(binary, sidecar, stub_stash, "set_tag_group", tag_ids=["massage", "nuru"])
    assert [[m["tag_id"] for m in g["members"]] for g in grouped["groups"]] == [["nuru", "massage"]]
    assert grouped["groups"][0]["scenes"] == len(BOTH) + len(NURU_ONLY)
    assert _pairs(grouped) == []
    assert _requested(sidecar) == before + 1  # the model rebuilds with the group

    # Undo right after grouping: the pair may be suggested again.
    undone = _run(binary, sidecar, stub_stash, "split_tag_group", tag_id="massage", remember=False)
    assert undone["groups"] == [] and _pairs(undone) == [("nuru", "massage")]

    # "Not the same" hides the pair until taken back.
    apart = _run(
        binary, sidecar, stub_stash, "not_same_tags", left_tag_id="nuru", right_tag_id="massage"
    )
    assert _pairs(apart) == [] and apart["not_same_count"] == 1
    back = _run(
        binary,
        sidecar,
        stub_stash,
        "not_same_tags",
        left_tag_id="massage",
        right_tag_id="nuru",
        undo=True,
    )
    assert _pairs(back) == [("nuru", "massage")]

    # Splitting a group later remembers the pair as different.
    _run(binary, sidecar, stub_stash, "set_tag_group", tag_ids=["nuru", "massage"])
    split = _run(binary, sidecar, stub_stash, "split_tag_group", tag_id="nuru")
    assert split["groups"] == [] and _pairs(split) == []


def test_suggests_names_and_stashdb_aliases_without_overlap(
    binary: Path, stub_stash: str, tmp_path: Path
) -> None:
    # Two taggers, two names for one thing, never on the same scene.
    sidecar = tmp_path / "curator.sqlite3"
    connection = _database(sidecar)
    try:
        tags = {
            "long": "Long Hair",
            "long-f": "Long Hair (Female)",
            "long-m": "Long Hair (Male)",
            "stockings": "Stockings",
            "hose": "Sheer Hose",
        }
        connection.executemany(
            "INSERT INTO source_tag(tag_id, name, source_hash) VALUES (?, ?, ?)",
            ((tag, name, tag) for tag, name in tags.items()),
        )
        scenes = {f"{tag}-{i}": tag for tag in tags for i in range(4)}
        connection.executemany(
            "INSERT INTO source_scene(scene_id, title, studio_id, source_hash)"
            " VALUES (?, ?, 'studio-2', ?)",
            ((scene, scene, scene) for scene in scenes),
        )
        connection.executemany(
            "INSERT INTO scene_tag(scene_id, tag_id, provenance) VALUES (?, ?, 'scene')",
            scenes.items(),
        )
        connection.execute(
            "INSERT INTO taxonomy_snapshot VALUES ('snap', 'https://stashdb.test/graphql', 1, 0, 1)"
        )
        connection.execute(
            "INSERT INTO taxonomy_tag VALUES ('snap', 'ext-stockings', 'Stockings', NULL)"
        )
        connection.execute(
            "INSERT INTO taxonomy_tag_alias VALUES ('snap', 'ext-stockings', 'Sheer Hose')"
        )
        connection.execute(
            "INSERT INTO application_meta(key, value) VALUES ('taxonomy_snapshot_id', 'snap')"
        )
        PreferenceModelBuilder(connection, clock_ms=lambda: REFERENCE_MS).build()
        connection.commit()
    finally:
        connection.close()

    result = _run(binary, sidecar, stub_stash, "get_tag_groups")
    found = {
        frozenset((item["left"]["tag_id"], item["right"]["tag_id"])): item
        for item in result["suggestions"]
    }
    assert set(found) == {frozenset(("long", "long-f")), frozenset(("stockings", "hose"))}
    assert found[frozenset(("long", "long-f"))]["reasons"] == ["name"]
    alias = found[frozenset(("stockings", "hose"))]
    assert alias["reasons"] == ["stashdb"] and alias["stashdb_name"] == "Stockings"
    assert alias["both"] == 0
