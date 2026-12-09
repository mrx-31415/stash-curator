"""Tag matchups: ladder from pairs, "not for me" line, tags that don't matter, Same tags."""

from __future__ import annotations

import json
import threading
from http.server import HTTPServer
from pathlib import Path

import pytest

from curator.core import core_binary
from curator.model import PreferenceModelBuilder
from tests.core.test_backend import PLUGIN_DIR, _StubStash, payload, run_backend
from tests.model.test_builder import DAY_MS, REFERENCE_MS, _database

STASHDB_ENDPOINT = "https://stashdb.org/graphql"
# (tag, name, external tag, category): two positions and a location.
TAGS = (
    ("cowgirl", "Cowgirl", "ext-cowgirl", "cat-acts"),
    ("missionary", "Missionary", "ext-missionary", "cat-acts"),
    ("bedroom", "Bedroom", "ext-bedroom", "cat-places"),
)
# Watched scenes carry all three; viewing cannot tell the two positions apart.
# Bedroom has no scenes of its own, so it can never be shown alone.
WATCHED = tuple(f"w{i:02d}" for i in range(4))
# Each position also has scenes of its own, so each side can be shown alone.
ONLY = {
    "cowgirl": tuple(f"c{i:02d}" for i in range(25)),
    "missionary": tuple(f"m{i:02d}" for i in range(25)),
}


def _make_sidecar(path: Path) -> None:
    connection = _database(path)
    try:
        connection.executemany(
            "INSERT INTO source_tag(tag_id, name, source_hash) VALUES (?, ?, ?)",
            ((tag, name, tag) for tag, name, _, _ in TAGS),
        )
        connection.executemany(
            "INSERT INTO source_tag_stash_id(tag_id, endpoint, stash_id) VALUES (?, ?, ?)",
            ((tag, STASHDB_ENDPOINT, ext) for tag, _, ext, _ in TAGS),
        )
        scenes = {scene: ("good", "cowgirl", "missionary", "bedroom") for scene in WATCHED}
        for tag, own in ONLY.items():
            scenes.update({scene: ("good", tag) for scene in own})
        connection.executemany(
            "INSERT INTO source_scene(scene_id, title, studio_id, source_hash)"
            " VALUES (?, ?, 'studio-2', ?)",
            ((scene, scene.upper(), scene) for scene in scenes),
        )
        connection.executemany(
            "INSERT INTO source_file(file_id, scene_id, available, source_hash)"
            " VALUES (?, ?, 1, ?)",
            ((f"file-{scene}", scene, f"hash-{scene}") for scene in scenes),
        )
        connection.executemany(
            "INSERT INTO scene_tag(scene_id, tag_id, provenance) VALUES (?, ?, 'scene')",
            ((scene, tag) for scene, tags in scenes.items() for tag in tags),
        )
        # A liked, watched base scene makes cowgirl scenes For You picks (reach).
        connection.execute(
            "INSERT INTO scene_tag(scene_id, tag_id, provenance)"
            " VALUES ('old-good', 'cowgirl', 'scene')"
        )
        # One performer each, so For You's per-performer cap keeps them all.
        connection.executemany(
            "INSERT INTO source_performer(performer_id, name, source_hash) VALUES (?, ?, ?)",
            ((f"x-{scene}", f"Performer {scene}", f"x-{scene}") for scene in scenes),
        )
        connection.executemany(
            "INSERT INTO scene_performer(scene_id, performer_id, position) VALUES (?, ?, 0)",
            ((scene, f"x-{scene}") for scene in scenes),
        )
        connection.executemany(
            "INSERT INTO source_play(scene_id, played_at_ms, ordinal) VALUES (?, ?, 0)",
            ((scene, REFERENCE_MS - (i + 2) * DAY_MS) for i, scene in enumerate(WATCHED)),
        )
        connection.execute(
            """INSERT INTO taxonomy_snapshot(
                snapshot_id, endpoint, fetched_at_ms, category_count, tag_count
            ) VALUES ('tax-1', ?, 1, 2, 3)""",
            (STASHDB_ENDPOINT,),
        )
        connection.executemany(
            "INSERT INTO taxonomy_category(snapshot_id, category_id, name, group_name)"
            " VALUES ('tax-1', ?, ?, ?)",
            (("cat-acts", "Acts", "ACTION"), ("cat-places", "Locations", "SCENE")),
        )
        connection.executemany(
            "INSERT INTO taxonomy_tag(snapshot_id, tag_id, name, category_id)"
            " VALUES ('tax-1', ?, ?, ?)",
            ((ext, name, category) for _, name, ext, category in TAGS),
        )
        connection.execute(
            "INSERT INTO application_meta(key, value) VALUES ('taxonomy_snapshot_id', 'tax-1')"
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


@pytest.fixture
def sidecar(tmp_path: Path) -> Path:
    path = tmp_path / "curator.sqlite3"
    _make_sidecar(path)
    return path


def _run(binary: Path, sidecar: Path, stash: str, op: str, **args: object) -> dict:
    out = json.loads(run_backend(binary, PLUGIN_DIR, payload(op, sidecar, stash, **args)).stdout)
    assert "error" not in out, out
    return out["output"]


def test_pairs_tags_that_can_be_shown_apart_and_keeps_answers(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    result = _run(binary, sidecar, stub_stash, "get_tag_matchups", limit=5)
    pairs = result["items"]
    assert [{p["left"]["tag_id"], p["right"]["tag_id"]} for p in pairs] == [
        {"cowgirl", "missionary"}
    ]
    pair = pairs[0]
    assert pair["left"]["category"] == "ACTION/Acts"
    for side in (pair["left"], pair["right"]):
        # Each side is shown through scenes without the other tag.
        own = {*ONLY[side["tag_id"]], *(("old-good",) if side["tag_id"] == "cowgirl" else ())}
        assert side["examples"] and {e["scene_id"] for e in side["examples"]} <= own
        assert side["own_scenes"] == len(own)
        assert side["portrait"].startswith("/scene/")
    left, right = pair["left"]["tag_id"], pair["right"]["tag_id"]

    submitted = _run(
        binary,
        sidecar,
        stub_stash,
        "submit_tag_matchup",
        left_tag_id=left,
        right_tag_id=right,
        outcome="right",
    )

    # The pick gains on the other by a bounded offset (model value + fit).
    def gap(ladder: list[dict]) -> float:
        value = {rung["tag_id"]: rung["value"] for rung in ladder}
        return value[right] - value[left]

    assert gap(submitted["ladder"]) > gap(result["ladder"])

    # The "not for me" line sits right below the tag it is drawn under.
    top, second = (rung["tag_id"] for rung in submitted["ladder"])
    lined = _run(binary, sidecar, stub_stash, "set_tag_matchup_line", after_tag_id=top)["ladder"]
    marks = {rung["tag_id"]: (rung["line_after"], rung["below_line"]) for rung in lined}
    assert marks == {top: (True, False), second: (False, True)}
    cleared = _run(binary, sidecar, stub_stash, "set_tag_matchup_line", after_tag_id="")["ladder"]
    assert not any(rung["line_after"] or rung["below_line"] for rung in cleared)

    # "Doesn't matter to me": off the ladder and out of pairs, until brought back.
    skipped = _run(binary, sidecar, stub_stash, "set_tag_matchup_skip", tag_id=top, skip=True)
    assert [t["tag_id"] for t in skipped["skipped"]] == [top]
    assert [rung["tag_id"] for rung in skipped["ladder"]] == []  # its answer no longer counts
    back = _run(binary, sidecar, stub_stash, "set_tag_matchup_skip", tag_id=top, skip=False)
    assert back["skipped"] == [] and {r["tag_id"] for r in back["ladder"]} == {top, second}
    assert _run(binary, sidecar, stub_stash, "get_tag_matchups", limit=5)["items"] == []
    listed = _run(binary, sidecar, stub_stash, "list_tag_matchups", limit=10)["items"]
    assert [(i["left"]["tag_id"], i["right"]["tag_id"], i["outcome"]) for i in listed] == [
        (left, right, "right")
    ]

    _run(binary, sidecar, stub_stash, "set_tag_matchup_skip", tag_id=left, skip=True)
    assert (
        _run(binary, sidecar, stub_stash, "get_tag_matchups", limit=5)["skipped"][0]["tag_id"]
        == left
    )
    _run(binary, sidecar, stub_stash, "set_tag_matchup_skip", tag_id=left, skip=False)

    undone = _run(binary, sidecar, stub_stash, "undo_tag_matchup")
    assert undone["removed"]["matchup_id"] == listed[0]["matchup_id"]
    assert _run(binary, sidecar, stub_stash, "list_tag_matchups", limit=10)["items"] == []
    # Undo brings the pair back.
    assert len(_run(binary, sidecar, stub_stash, "get_tag_matchups", limit=5)["items"]) == 1

    # "Not for me" from a card may hang the line on a tag with no picks yet:
    # that tag stays on the ladder so the line keeps its place.
    lined = _run(binary, sidecar, stub_stash, "set_tag_matchup_line", after_tag_id=left)["ladder"]
    assert [(rung["tag_id"], rung["line_after"]) for rung in lined] == [(left, True)]


def _requested(sidecar: Path) -> int:
    import sqlite3

    connection = sqlite3.connect(sidecar)
    try:
        return connection.execute(
            "SELECT requested_generation FROM model_update_state WHERE singleton=1"
        ).fetchone()[0]
    finally:
        connection.close()


def test_same_tags_groups_and_model_updates(binary: Path, stub_stash: str, sidecar: Path) -> None:
    import sqlite3

    # Bedroom is grouped under Missionary: one tag here, by its main name.
    connection = sqlite3.connect(sidecar)
    try:
        connection.execute(
            "INSERT INTO application_meta(key, value) VALUES ('tag_groups', ?)",
            (json.dumps({"groups": [["missionary", "bedroom"]], "not_same": []}),),
        )
        connection.commit()
    finally:
        connection.close()
    pairs = _run(binary, sidecar, stub_stash, "get_tag_matchups", limit=5)["items"]
    assert [{p["left"]["tag_id"], p["right"]["tag_id"]} for p in pairs] == [
        {"cowgirl", "missionary"}
    ]

    # Picks alone never change scores, so they ask for no model update.
    before = _requested(sidecar)
    submitted = _run(
        binary,
        sidecar,
        stub_stash,
        "submit_tag_matchup",
        left_tag_id="cowgirl",
        right_tag_id="bedroom",
        outcome="left",
    )
    assert {rung["tag_id"] for rung in submitted["ladder"]} == {"cowgirl", "missionary"}
    assert _requested(sidecar) == before

    # A line (here on a member) is stored as the group and starts an update;
    # from then on picks and "doesn't matter" do too.
    lined = _run(binary, sidecar, stub_stash, "set_tag_matchup_line", after_tag_id="bedroom")
    assert [r["tag_id"] for r in lined["ladder"] if r["line_after"]] == ["missionary"]
    assert _requested(sidecar) == before + 1
    _run(
        binary,
        sidecar,
        stub_stash,
        "submit_tag_matchup",
        left_tag_id="missionary",
        right_tag_id="cowgirl",
        outcome="tie",
    )
    assert _requested(sidecar) == before + 2
    skipped = _run(binary, sidecar, stub_stash, "set_tag_matchup_skip", tag_id="bedroom", skip=True)
    assert [t["tag_id"] for t in skipped["skipped"]] == ["missionary"]
    assert _requested(sidecar) == before + 3


def test_related_pairs_and_rounds_within_a_group(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    import sqlite3

    def pair_ids(**args: object) -> list[set[str]]:
        items = _run(binary, sidecar, stub_stash, "get_tag_matchups", limit=5, **args)["items"]
        return [{p["left"]["tag_id"], p["right"]["tag_id"]} for p in items]

    both = [{"cowgirl", "missionary"}]
    # Two acts: related by their StashDB category.
    assert pair_ids(pairing="related") == both
    assert pair_ids(group_category="ACTION/Acts") == both
    assert pair_ids(group_category="SCENE/Locations") == []
    # A parent tag over both makes a round of its children; over one, no pair.
    connection = sqlite3.connect(sidecar)
    try:
        connection.executemany(
            "INSERT INTO source_tag(tag_id, name, source_hash) VALUES (?, ?, ?)",
            (("positions", "Positions", "p"), ("ontop", "On top", "o")),
        )
        connection.executemany(
            "INSERT INTO tag_parent(tag_id, parent_tag_id) VALUES (?, ?)",
            (("cowgirl", "positions"), ("missionary", "positions"), ("cowgirl", "ontop")),
        )
        connection.commit()
    finally:
        connection.close()
    assert pair_ids(group_tag_id="positions") == both
    assert pair_ids(group_tag_id="ontop") == []


def test_a_bridge_turn_without_a_bridge_worth_asking_asks_a_related_pair(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    import sqlite3

    # Four earlier answers (between tags outside this fixture's pairs): the
    # next pair is a bridge turn, but nothing here is worth bridging to.
    connection = sqlite3.connect(sidecar)
    try:
        connection.executemany(
            "INSERT INTO tag_matchup(left_tag_id, right_tag_id, outcome, occurred_at_ms)"
            " VALUES (?, ?, 'left', ?)",
            ((f"x{i}", f"y{i}", REFERENCE_MS + i) for i in range(4)),
        )
        connection.commit()
    finally:
        connection.close()
    result = _run(binary, sidecar, stub_stash, "get_tag_matchups", limit=1, pairing="related")
    [pair] = result["items"]
    assert {pair["left"]["tag_id"], pair["right"]["tag_id"]} == {"cowgirl", "missionary"}
    assert pair["bridge"] is False
    categories = {rung["tag_id"]: rung.get("category") for rung in result["ladder"]}
    assert categories.get("cowgirl", "ACTION/Acts") == "ACTION/Acts"
