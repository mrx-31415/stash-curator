"""Studio matchups: pairs, answers, the ladder, and the prior they become."""

from __future__ import annotations

import json
import shutil
import threading
from http.server import HTTPServer
from pathlib import Path

import pytest

from curator.core import core_binary
from curator.model import PreferenceModelBuilder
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
    path = tmp_path_factory.mktemp("studio-matchups") / "curator.sqlite3"
    make_tag_question_sidecar(path)
    return path


@pytest.fixture
def sidecar(built_sidecar: Path, tmp_path: Path) -> Path:
    path = tmp_path / "curator.sqlite3"
    shutil.copyfile(built_sidecar, path)
    for feature in built_sidecar.parent.glob("curator-derived"):
        shutil.copytree(feature, tmp_path / feature.name)
    return path


def _run(binary: Path, raw: bytes) -> dict:
    result = run_backend(binary, PLUGIN_DIR, raw)
    return json.loads(result.stdout)


def _library(sidecar: Path) -> dict[str, int]:
    connection = connect_database(sidecar)
    try:
        return {
            str(studio): int(count)
            for studio, count in connection.execute(
                "SELECT s.studio_id, count(*) FROM source_scene s"
                " WHERE s.studio_id IS NOT NULL AND EXISTS("
                "  SELECT 1 FROM source_file f WHERE f.scene_id = s.scene_id AND f.available = 1)"
                " GROUP BY s.studio_id"
            )
        }
    finally:
        connection.close()


def test_pairs_studios_above_the_minimum_with_their_own_scenes(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    library = _library(sidecar)
    assert len(library) >= 2
    out = _run(binary, payload("get_studio_matchups", sidecar, stub_stash, min_scenes=1))["output"]
    assert out["items"], out
    pair = out["items"][0]
    for side in ("left", "right"):
        studio = pair[side]["studio_id"]
        assert pair[side]["examples"] and pair[side]["own_scenes"] == library[studio]
    # The ladder and targets use studio ids, never performer ids.
    assert all("studio_id" in rung and "performer_id" not in rung for rung in out["ladder"])
    # A minimum above every studio's scene count leaves nobody to pair.
    none = _run(
        binary,
        payload("get_studio_matchups", sidecar, stub_stash, min_scenes=max(library.values()) + 1),
    )["output"]
    assert none["items"] == []


def test_answers_move_the_ladder_and_undo_takes_the_latest_back(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    studios = sorted(_library(sidecar))
    a, b = studios[0], studios[1]

    def submit(left: str, right: str, outcome: str) -> dict:
        return _run(
            binary,
            payload(
                "submit_studio_matchup",
                sidecar,
                stub_stash,
                left_studio_id=left,
                right_studio_id=right,
                outcome=outcome,
            ),
        )["output"]

    submit(a, b, "right")
    after = submit(a, b, "right")
    order = [rung["studio_id"] for rung in after["ladder"]]
    assert order.index(b) < order.index(a)
    assert {r["studio_id"]: r["answers"] for r in after["ladder"]}[b] == 2
    listed = _run(binary, payload("list_studio_matchups", sidecar, stub_stash))["output"]
    assert [item["right"]["studio_id"] for item in listed["items"]] == [b, b]
    undone = _run(binary, payload("undo_studio_matchup", sidecar, stub_stash))["output"]
    assert undone["removed"]["right_studio_id"] == b
    assert {r["studio_id"]: r["answers"] for r in undone["ladder"]}[b] == 1
    bad = run_backend(
        binary,
        PLUGIN_DIR,
        payload(
            "submit_studio_matchup",
            sidecar,
            stub_stash,
            left_studio_id=a,
            right_studio_id=a,
            outcome="left",
        ),
    )
    assert "two different studios" in bad.stdout.decode()


def test_studio_answers_become_the_studio_prior(sidecar: Path) -> None:
    connection = connect_database(sidecar)
    try:
        builder = PreferenceModelBuilder(connection, clock_ms=lambda: REFERENCE_MS)
        studios = sorted(_library(sidecar))
        before_fingerprint = builder._evidence_fingerprint({})
        before = builder._studio_priors()
        connection.executemany(
            "INSERT INTO studio_matchup(left_studio_id, right_studio_id, outcome, occurred_at_ms)"
            " VALUES (?, ?, 'left', ?)",
            ((studios[0], studios[1], i) for i in range(3)),
        )
        after = builder._studio_priors()
        assert builder._evidence_fingerprint({}) != before_fingerprint
        assert after[studios[0]].value > before.get(studios[0], after[studios[1]]).value
        assert (
            after[studios[1]].value
            < 0
            < after[studios[0]].value - before.get(studios[0], after[studios[1]]).value
        )
        assert after[studios[0]].confidence > 0
    finally:
        connection.close()


def test_a_placement_step_is_marked_for_the_page(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    """Climb, the crown and tournaments only take picks on a step marked
    as a placement (as performer steps are)."""
    a, b = sorted(_library(sidecar))[:2]
    out = _run(
        binary,
        payload("get_studio_matchups", sidecar, stub_stash, place_studio_id=a, opponent_ids=[b]),
    )["output"]
    (step,) = out["items"]
    assert step["placement"] is True
    assert step["left"]["studio_id"] == a and step["right"]["studio_id"] == b


def test_clear_matchups_deletes_only_that_kind(
    binary: Path, stub_stash: str, sidecar: Path
) -> None:
    a, b = sorted(_library(sidecar))[:2]
    for outcome in ("left", "right"):
        _run(
            binary,
            payload(
                "submit_studio_matchup",
                sidecar,
                stub_stash,
                left_studio_id=a,
                right_studio_id=b,
                outcome=outcome,
            ),
        )
    connection = connect_database(sidecar)
    try:
        connection.execute(
            "INSERT INTO performer_matchup"
            " (left_performer_id, right_performer_id, outcome, occurred_at_ms)"
            " VALUES ('1', '2', 'left', 1)"
        )
        connection.commit()
    finally:
        connection.close()
    unconfirmed = run_backend(
        binary, PLUGIN_DIR, payload("clear_matchups", sidecar, stub_stash, kind="studio")
    )
    assert "requires confirmation" in unconfirmed.stdout.decode()
    cleared = _run(
        binary,
        payload("clear_matchups", sidecar, stub_stash, kind="studio", confirmation="CLEAR"),
    )["output"]
    assert cleared["removed"] == 2
    listed = _run(binary, payload("list_studio_matchups", sidecar, stub_stash))["output"]
    assert listed["items"] == []
    connection = connect_database(sidecar)
    try:
        assert connection.execute("SELECT count(*) FROM performer_matchup").fetchone()[0] == 1
    finally:
        connection.close()
    again = _run(
        binary,
        payload("clear_matchups", sidecar, stub_stash, kind="studio", confirmation="CLEAR"),
    )["output"]
    assert again["removed"] == 0


def test_records_tournaments_and_head_to_head(binary: Path, stub_stash: str, sidecar: Path) -> None:
    a, b = sorted(_library(sidecar))[:2]
    for outcome in ("left", "tie", "right"):
        _run(
            binary,
            payload(
                "submit_studio_matchup",
                sidecar,
                stub_stash,
                left_studio_id=a,
                right_studio_id=b,
                outcome=outcome,
            ),
        )
    record = _run(binary, payload("get_matchup_record", sidecar, stub_stash, kind="studio", id=a))[
        "output"
    ]
    assert (record["wins"], record["losses"], record["ties"]) == (1, 1, 1)
    assert [(o["id"], o["wins"], o["losses"], o["ties"]) for o in record["opponents"]] == [
        (b, 1, 1, 1)
    ]
    saved = _run(
        binary,
        payload(
            "record_tournament",
            sidecar,
            stub_stash,
            kind="studio",
            champion_id=a,
            runner_up_id=b,
            size=8,
        ),
    )["output"]
    assert saved["titles"] == 1
    ladder = _run(binary, payload("get_studio_matchups", sidecar, stub_stash, min_scenes=1))[
        "output"
    ]["ladder"]
    rungs = {r["studio_id"]: r for r in ladder}
    assert rungs[a]["titles"] == 1 and "titles" not in rungs[b]
    assert (rungs[b]["wins"], rungs[b]["losses"], rungs[b]["ties"]) == (1, 1, 1)
    assert (rungs[a]["results"], rungs[b]["results"]) == ("WTL", "LTW")
    runner_up = _run(
        binary, payload("get_matchup_record", sidecar, stub_stash, kind="studio", id=b)
    )["output"]
    assert [(t["won"], t["size"], t["opponent_id"]) for t in runner_up["tournaments"]] == [
        (False, 8, a)
    ]
    # Start over clears that kind's titles with its answers.
    _run(
        binary,
        payload("clear_matchups", sidecar, stub_stash, kind="studio", confirmation="CLEAR"),
    )
    after = _run(binary, payload("get_matchup_record", sidecar, stub_stash, kind="studio", id=a))[
        "output"
    ]
    assert after["tournaments"] == [] and after["opponents"] == []
