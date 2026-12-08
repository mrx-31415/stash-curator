"""Performer matchups: pair selection, answers, and the prior they become."""

from __future__ import annotations

import json
import shutil
import threading
from http.server import HTTPServer
from pathlib import Path

import pytest

from curator.core import core_binary
from curator.model import PreferenceModelBuilder
from curator.model.builder import PERFORMER_MATCHUP_BOUND, _matchup_offsets
from curator.storage import connect_database
from tests.core.test_backend import PLUGIN_DIR, _StubStash, payload, run_backend
from tests.core.test_backend_tag_questions import make_tag_question_sidecar
from tests.model.test_builder import REFERENCE_MS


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


@pytest.fixture(scope="module")
def built_sidecar(tmp_path_factory: pytest.TempPathFactory) -> Path:
    path = tmp_path_factory.mktemp("matchups") / "curator.sqlite3"
    make_tag_question_sidecar(path)
    return path


@pytest.fixture
def sidecar(built_sidecar: Path, tmp_path: Path) -> Path:
    path = tmp_path / "curator.sqlite3"
    shutil.copyfile(built_sidecar, path)
    for feature in built_sidecar.parent.glob("curator-derived"):
        shutil.copytree(feature, tmp_path / feature.name)
    return path


def _learned(connection) -> dict[str, float]:
    """Learned identity values under the published model (the fit's anchors)."""
    rows = connection.execute(
        """
        SELECT fd.name, fa.affinity * fa.confidence
        FROM model_version mv
        JOIN feature_affinity fa ON fa.model_id = mv.model_id
        JOIN feature_definition fd
          ON fd.feature_id = fa.feature_id AND fd.feature_version = mv.feature_version
        WHERE mv.status = 'published' AND fd.family = 'performer_identity'
        """
    )
    return {name.removeprefix("performer:"): value for name, value in rows}


def _priors(connection, learned=None):
    builder = PreferenceModelBuilder(connection, clock_ms=lambda: REFERENCE_MS)
    return builder._performer_priors(learned)


def _run(binary: Path, raw: bytes) -> dict:
    return json.loads(run_backend(binary, PLUGIN_DIR, raw).stdout)


def test_pairs_two_uncertain_performers_with_their_own_examples(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    result = _run(binary, payload("get_performer_matchups", sidecar, stub_stash, limit=5))
    pairs = result["output"]["items"]
    assert pairs, result
    connection = connect_database(sidecar)
    try:
        cast = {
            (row["scene_id"], row["performer_id"])
            for row in connection.execute("SELECT scene_id, performer_id FROM scene_performer")
        }
    finally:
        connection.close()
    seen: set[str] = set()
    for pair in pairs:
        left, right = pair["left"], pair["right"]
        assert left["performer_id"] != right["performer_id"]
        assert not {left["performer_id"], right["performer_id"]} & seen
        seen |= {left["performer_id"], right["performer_id"]}
        for side, other in ((left, right), (right, left)):
            assert side["examples"]
            for scene in side["examples"]:
                assert (scene, side["performer_id"]) in cast
                assert (scene, other["performer_id"]) not in cast
    excluded = pairs[0]["left"]["performer_id"]
    again = _run(
        binary,
        payload(
            "get_performer_matchups",
            sidecar,
            stub_stash,
            limit=5,
            exclude_performer_ids=[excluded],
        ),
    )["output"]["items"]
    assert excluded not in {p[s]["performer_id"] for p in again for s in ("left", "right")}


def test_only_performer_ids_limits_pairs_to_the_filter(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    pairs = _run(binary, payload("get_performer_matchups", sidecar, stub_stash, limit=5))["output"][
        "items"
    ]
    assert pairs
    only = [pairs[0]["left"]["performer_id"], pairs[0]["right"]["performer_id"]]
    kept = _run(
        binary,
        payload("get_performer_matchups", sidecar, stub_stash, limit=5, only_performer_ids=only),
    )["output"]["items"]
    assert kept
    assert {p[s]["performer_id"] for p in kept for s in ("left", "right")} <= set(only)
    none = _run(
        binary,
        payload("get_performer_matchups", sidecar, stub_stash, limit=5, only_performer_ids=[]),
    )["output"]["items"]
    assert none == []


def test_costars_in_a_played_scene_are_asked_with_it_and_not_twice(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    connection = connect_database(sidecar)
    try:
        # p2 and p3 are close (-0.08 vs 0.06); p1 (0.35) is far above p2.
        # No favourites: a favourite you rarely watch is asked even when far.
        connection.execute("UPDATE source_performer SET favorite=0")
        for scene_id, cast in (("duo", ("p2", "p3")), ("far", ("p1", "p2"))):
            connection.execute(
                "INSERT INTO source_scene(scene_id, title, studio_id, source_hash)"
                " VALUES (?, ?, 'studio-2', ?)",
                (scene_id, scene_id.upper(), scene_id),
            )
            connection.execute(
                "INSERT INTO source_file(file_id, scene_id, available, source_hash)"
                " VALUES (?, ?, 1, ?)",
                (f"file-{scene_id}", scene_id, f"file-hash-{scene_id}"),
            )
            connection.executemany(
                "INSERT INTO scene_performer(scene_id, performer_id, position) VALUES (?, ?, ?)",
                ((scene_id, performer, i) for i, performer in enumerate(cast)),
            )
            connection.execute(
                "INSERT INTO source_play(scene_id, played_at_ms, ordinal) VALUES (?, 1, 0)",
                (scene_id,),
            )
        connection.commit()
    finally:
        connection.close()

    def costar_pairs(items):
        return [
            frozenset((p["left"]["performer_id"], p["right"]["performer_id"]))
            for p in items
            if p["kind"] == "costar"
        ]

    # The kinds alternate, so cross pairs reaching more do not crowd out
    # the co-star pair.
    mixed = _run(binary, payload("get_performer_matchups", sidecar, stub_stash, limit=5))
    assert "costar" in {p["kind"] for p in mixed["output"]["items"]}, mixed
    # With everyone else excluded the close co-stars are asked with their
    # shared scene; the far-apart ones never are (the answer is foregone).
    others = [f"p{i}" for i in range(4, 10)]
    first = _run(
        binary,
        payload(
            "get_performer_matchups", sidecar, stub_stash, limit=5, exclude_performer_ids=others
        ),
    )
    items = first["output"]["items"]
    assert costar_pairs(items) == [frozenset(("p2", "p3"))], first
    pair = next(p for p in items if p["kind"] == "costar")
    assert pair["context_scene_id"] == "duo"
    for side in ("left", "right"):
        assert pair[side]["examples"] and "duo" not in pair[side]["examples"]
    _run(
        binary,
        payload(
            "submit_performer_matchup",
            sidecar,
            stub_stash,
            left_performer_id="p3",
            right_performer_id="p2",
            outcome="left",
        ),
    )
    again = _run(binary, payload("get_performer_matchups", sidecar, stub_stash, limit=5))
    asked = {frozenset(("p2", "p3"))}
    assert all(
        frozenset((p["left"]["performer_id"], p["right"]["performer_id"])) not in asked
        for p in again["output"]["items"]
    ), again
    assert frozenset(("p1", "p2")) not in costar_pairs(again["output"]["items"])


def test_answers_are_stored_request_a_build_and_become_a_prior(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    connection = connect_database(sidecar)
    try:
        before = _priors(connection)
    finally:
        connection.close()
    bad = _run(
        binary,
        payload(
            "submit_performer_matchup",
            sidecar,
            stub_stash,
            left_performer_id="p1",
            right_performer_id="p2",
            outcome="both",
        ),
    )
    assert bad.get("error")
    for outcome in ("left", "left", "tie"):
        result = _run(
            binary,
            payload(
                "submit_performer_matchup",
                sidecar,
                stub_stash,
                left_performer_id="p1",
                right_performer_id="p2",
                outcome=outcome,
            ),
        )
        assert result["output"]["recorded"] is True, result
    connection = connect_database(sidecar)
    try:
        requested, published = connection.execute(
            "SELECT requested_generation, published_generation FROM model_update_state"
        ).fetchone()
        assert requested > published
        learned = _learned(connection)
        priors = _priors(connection, learned)
    finally:
        connection.close()
    # p1 won 2.5 of 3 answers against p2; p3 was not asked.
    offsets = _matchup_offsets(
        [("p1", "p2", 1.0), ("p1", "p2", 1.0), ("p1", "p2", 0.5)],
        {p: learned.get(p, 0.0) + before[p].value for p in ("p1", "p2")},
    )
    assert priors["p1"].value - before["p1"].value == pytest.approx(offsets["p1"])
    assert priors["p2"].value - before["p2"].value == pytest.approx(offsets["p2"])
    # Two wins and a tie keep p1 above p2 (the tie may narrow the gap).
    anchor = {p: learned.get(p, 0.0) + before[p].value for p in ("p1", "p2")}
    assert anchor["p1"] + offsets["p1"] > anchor["p2"] + offsets["p2"]
    assert priors["p3"] == before["p3"]
    affinities = _run(binary, payload("get_performer_affinities", sidecar, stub_stash))
    assert affinities["output"]["affinities"]["p1"]["affinity_details"]["prior"] == pytest.approx(
        priors["p1"].value
    )


def test_matchup_fit_weighs_opponents_ties_and_chains() -> None:
    """Mirrors Go TestMatchupFitWeighsOpponentsTiesAndChains."""
    even = _matchup_offsets([("a", "b", 1.0)], {})
    assert 0.03 < even["a"] < 0.04
    assert even["a"] == pytest.approx(-even["b"], abs=1e-12)
    upset = _matchup_offsets([("a", "b", 1.0)], {"b": 0.3})
    foregone = _matchup_offsets([("a", "b", 1.0)], {"a": 0.3})
    assert upset["a"] > 2 * even["a"]
    assert foregone["a"] < even["a"] / 2
    close = _matchup_offsets([("a", "b", 0.5)], {"a": 0.01})
    far = _matchup_offsets([("a", "b", 0.5)], {"a": 0.3})
    assert abs(close["a"]) < 0.005
    assert far["a"] < -0.03 and far["b"] > 0.03
    mixed = _matchup_offsets([("a", "b", 1.0), ("a", "b", 1.0), ("a", "b", 0.5)], {"a": 0.5})
    assert 0.2 < 0.5 + mixed["a"] - mixed["b"] < 0.5
    chain = _matchup_offsets([("a", "b", 1.0), ("b", "c", 1.0)], {})
    assert chain["a"] > chain["b"] > chain["c"]
    bounded = _matchup_offsets([("a", "b", 1.0)] * 100, {"b": 1.0})
    assert bounded["a"] <= PERFORMER_MATCHUP_BOUND


def test_matchup_answers_change_the_model_evidence(sidecar: Path) -> None:
    connection = connect_database(sidecar)
    try:
        builder = PreferenceModelBuilder(connection, clock_ms=lambda: REFERENCE_MS)
        before = builder._evidence_fingerprint({})
        connection.execute(
            "INSERT INTO performer_matchup(left_performer_id, right_performer_id, outcome,"
            " occurred_at_ms) VALUES ('p1', 'p2', 'left', 1)"
        )
        assert builder._evidence_fingerprint({}) != before
    finally:
        connection.close()


def test_co_star_share_grows_with_repeated_answers() -> None:
    from curator.model.builder import PERFORMER_MATCHUP_LOSER_CREDIT, _co_star_share

    assert _co_star_share(1) == pytest.approx(0.625)
    assert _co_star_share(2) == pytest.approx(0.5)
    assert PERFORMER_MATCHUP_LOSER_CREDIT < _co_star_share(1000) < _co_star_share(3)


def test_ladder_follows_answers_and_undo_takes_the_latest_back(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    first = _run(binary, payload("get_performer_matchups", sidecar, stub_stash, limit=5))
    ladder = first["output"]["ladder"]
    shown = {p[s]["performer_id"] for p in first["output"]["items"] for s in ("left", "right")}
    assert {rung["performer_id"] for rung in ladder} == shown
    values = [rung["value"] for rung in ladder]
    assert values == sorted(values, reverse=True)

    def submit(left: str, right: str, outcome: str) -> dict:
        return _run(
            binary,
            payload(
                "submit_performer_matchup",
                sidecar,
                stub_stash,
                left_performer_id=left,
                right_performer_id=right,
                outcome=outcome,
            ),
        )["output"]

    submit("p1", "p2", "left")
    after = submit("p3", "p2", "left")
    rungs = {rung["performer_id"]: rung for rung in after["ladder"]}
    assert rungs["p2"]["answers"] == 2 and rungs["p1"]["answers"] == 1
    listed = _run(binary, payload("list_performer_matchups", sidecar, stub_stash))["output"]
    assert [item["left"]["performer_id"] for item in listed["items"]] == ["p3", "p1"]

    undone = _run(binary, payload("undo_performer_matchup", sidecar, stub_stash))["output"]
    assert undone["removed"]["left_performer_id"] == "p3"
    rungs = {rung["performer_id"]: rung for rung in undone["ladder"]}
    assert rungs["p2"]["answers"] == 1
    oldest = listed["items"][1]["matchup_id"]
    by_id = _run(binary, payload("undo_performer_matchup", sidecar, stub_stash, matchup_id=oldest))[
        "output"
    ]
    assert by_id["removed"]["matchup_id"] == oldest
    empty = _run(binary, payload("undo_performer_matchup", sidecar, stub_stash))["output"]
    assert empty["removed"] is None


def test_favourites_you_rarely_watch_are_flagged_as_open_questions(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    connection = connect_database(sidecar)
    try:
        connection.execute("UPDATE source_performer SET favorite=1")
        connection.commit()
    finally:
        connection.close()
    affinities = _run(binary, payload("get_performer_affinities", sidecar, stub_stash))["output"][
        "affinities"
    ]
    items = _run(binary, payload("get_performer_matchups", sidecar, stub_stash, limit=5))["output"][
        "items"
    ]
    sides = [pair[side] for pair in items for side in ("left", "right")]
    assert sides
    for side in sides:
        details = affinities.get(side["performer_id"], {}).get("affinity_details", {})
        viewing = details.get("learned_confidence", 0.0)
        assert side["untested_favorite"] == (viewing < 0.5), side
        # The favourite flag lends no confidence when picking questions.
        assert side["confidence"] <= max(viewing, 0.6)


def test_focus_performer_comes_first_even_when_excluded(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    plain = _run(binary, payload("get_performer_matchups", sidecar, stub_stash, limit=5))
    shown = {
        p[side]["performer_id"] for p in plain["output"]["items"] for side in ("left", "right")
    }
    focus = sorted(shown)[-1]
    result = _run(
        binary,
        payload(
            "get_performer_matchups",
            sidecar,
            stub_stash,
            limit=5,
            exclude_performer_ids=[focus],
            focus_performer_id=focus,
        ),
    )
    items = result["output"]["items"]
    assert items, result
    first = {items[0]["left"]["performer_id"], items[0]["right"]["performer_id"]}
    assert focus in first
    # The focus appears once: the other pairs leave it out.
    assert all(
        focus not in {p["left"]["performer_id"], p["right"]["performer_id"]} for p in items[1:]
    )


def test_placement_step_asks_the_first_workable_opponent_and_ladder_shows_stash(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    connection = connect_database(sidecar)
    try:
        connection.execute("UPDATE source_performer SET rating100 = 80 WHERE performer_id = 'p3'")
        connection.commit()
    finally:
        connection.close()
    result = _run(
        binary,
        payload(
            "get_performer_matchups",
            sidecar,
            stub_stash,
            limit=1,
            place_performer_id="p2",
            # Itself and an unknown performer cannot be asked; p3 can.
            opponent_ids=["p2", "nobody", "p3", "p1"],
        ),
    )
    items = result["output"]["items"]
    assert len(items) == 1, result
    pair = items[0]
    assert pair["placement"] is True
    assert (pair["left"]["performer_id"], pair["right"]["performer_id"]) == ("p2", "p3")
    rungs = {rung["performer_id"]: rung for rung in result["output"]["ladder"]}
    assert rungs["p3"]["rating100"] == 80
    assert rungs["p3"]["favorite"] is False
    assert "rating100" not in rungs["p2"] and "favorite" not in rungs["p2"]


def test_placement_steps_rotate_the_placed_performers_clips(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    def examples(rotation: int) -> list[str]:
        result = _run(
            binary,
            payload(
                "get_performer_matchups",
                sidecar,
                stub_stash,
                limit=1,
                place_performer_id="p2",
                opponent_ids=["p3"],
                example_rotation=rotation,
            ),
        )
        return result["output"]["items"][0]["left"]["examples"]

    first, second = examples(0), examples(1)
    assert len(first) == len(second) == 4
    assert first != second, "the next step shows other scenes"


def test_ratings_written_from_the_ladder_keep_the_original_for_the_model(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    def call(op: str, **args: object) -> dict:
        return _run(binary, payload(op, sidecar, stub_stash, **args))["output"]

    def stash_rating(value: int | None) -> None:  # what a sync from Stash leaves
        connection = connect_database(sidecar)
        try:
            connection.execute(
                "UPDATE source_performer SET rating100 = ? WHERE performer_id = 'p1'", (value,)
            )
            connection.commit()
        finally:
            connection.close()

    def prior() -> float:
        connection = connect_database(sidecar)
        try:
            return PreferenceModelBuilder(connection)._performer_priors()["p1"].value
        finally:
            connection.close()

    # One answer puts p1 on the ladder.
    call(
        "submit_performer_matchup",
        left_performer_id="p1",
        right_performer_id="p2",
        outcome="left",
    )
    stash_rating(40)
    own = prior()
    record = {"performer_id": "p1", "current_rating100": 40, "written_rating100": 90}
    assert call("record_rating_writes", items=[record])["recorded"] == 1
    # Curator's copy of Stash takes the written rating at once.
    # The model and the ladder still read your own 40; the ladder shows 90 apart.
    assert prior() == own
    rung = next(r for r in call("get_performer_ladder")["ladder"] if r["performer_id"] == "p1")
    assert (rung["rating100"], rung["curator_rating100"]) == (40, 90)
    # Writing again keeps the original from the first time.
    again = {"performer_id": "p1", "current_rating100": 90, "written_rating100": 70}
    call("record_rating_writes", items=[again])
    writes = call("list_rating_writes")["items"]
    assert [(w["original_rating100"], w["written_rating100"]) for w in writes] == [(40, 70)]
    # Changed in Stash since (by you or a ranking plugin): that rating is yours.
    stash_rating(55)
    assert prior() != own
    changed = {"performer_id": "p1", "current_rating100": 55, "written_rating100": 80}
    call("record_rating_writes", items=[changed])
    assert call("list_rating_writes")["items"][0]["original_rating100"] == 55
    # An unrated performer's original is null; clearing forgets the writes.
    unrated = {"performer_id": "p2", "current_rating100": None, "written_rating100": 60}
    call("record_rating_writes", items=[unrated])
    assert {
        w["performer_id"]: w["original_rating100"] for w in call("list_rating_writes")["items"]
    }["p2"] is None
    cleared = [{"performer_id": "p1", "rating100": 55}, {"performer_id": "p2", "rating100": None}]
    assert call("clear_rating_writes", items=cleared)["cleared"] == 2
    assert call("list_rating_writes")["items"] == []
    # Restored to unrated: Curator's copy is unrated too (a sync never clears).
    connection = connect_database(sidecar)
    try:
        row = connection.execute(
            "SELECT rating100 FROM source_performer WHERE performer_id = 'p2'"
        ).fetchone()
        assert row["rating100"] is None
    finally:
        connection.close()
