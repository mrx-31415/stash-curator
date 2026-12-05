"""Counterfactual evaluation of performer matchup answers.

Copies a Curator backup twice, removes every matchup answer from one copy,
builds a model from each with the compiled core (same clock), and reports what
the answers changed: For You order, scene appeal, and per-answer performer
scores. Both builds see identical plays, feedback and impressions, so every
difference is the answers'.

Usage:
  uv run python scripts/eval_matchups.py BACKUP.sqlite3 DERIVED_DIR WORK_DIR [--top N]

DERIVED_DIR holds the backup's feature artifacts (feature-fv-*.sqlite3).
WORK_DIR is created and removed again unless --keep is given; it needs about
1.5 GB. The report goes to stdout (Markdown) and WORK_DIR/../matchup-eval.json.
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import sqlite3
import subprocess
import sys
import time
from pathlib import Path

CORE = Path(__file__).resolve().parent.parent / "core" / "bin" / "curator-core"


def prepare(backup: Path, derived: Path, work: Path, name: str, with_answers: bool) -> Path:
    directory = work / name
    (directory / "curator-derived").mkdir(parents=True)
    db = directory / "curator.sqlite3"
    shutil.copyfile(backup, db)
    os.chmod(db, 0o644)
    connection = sqlite3.connect(db)
    feature_version = connection.execute(
        "SELECT feature_version FROM model_version WHERE status='published'"
    ).fetchone()[0]
    # Only the feature artifact is attached; the published model file is not copied.
    connection.execute("UPDATE model_version SET status='superseded' WHERE status='published'")
    if not with_answers:
        connection.execute("DELETE FROM performer_matchup")
    connection.commit()
    connection.close()
    feature = f"feature-{feature_version}.sqlite3"
    shared = work / feature
    if not shared.exists():
        shutil.copyfile(derived / feature, shared)
        os.chmod(shared, 0o644)
    os.link(shared, directory / "curator-derived" / feature)
    return db


def build(db: Path, now_ms: int) -> Path:
    payload = json.dumps({"db": str(db), "now_ms": now_ms, "attach_artifacts": True}).encode()
    result = subprocess.run([str(CORE), "model-build"], input=payload, capture_output=True)
    if result.returncode != 0:
        sys.exit(f"build failed for {db}: {result.stderr.decode()[-2000:]}")
    model_id = None
    for line in result.stdout.decode().splitlines():
        parsed = json.loads(line)
        if "result" in parsed:
            model_id = parsed["result"]["model_id"]
    connection = sqlite3.connect(db)
    basename = connection.execute(
        "SELECT artifact_basename FROM model_version WHERE model_id=?", (model_id,)
    ).fetchone()[0]
    connection.close()
    return db.parent / "curator-derived" / basename


def read_model(artifact: Path, ordering: str) -> dict:
    connection = sqlite3.connect(artifact)

    def lane(kind: str) -> list[str]:
        return [
            row[0]
            for row in connection.execute(
                "SELECT scene_id FROM model_lane_order"
                " WHERE lane='for_you' AND ordering=? ORDER BY position",
                (kind,),
            )
        ]

    shown, by_score = lane(ordering), lane("score_first")
    source_lane = dict(
        connection.execute(
            "SELECT scene_id, source_lane FROM model_lane_order"
            " WHERE lane='for_you' AND ordering='score_first'"
        )
    )
    scores, performers = {}, {}
    for scene_id, appeal, components in connection.execute(
        "SELECT scene_id, appeal, components_json FROM model_scene_score"
    ):
        scores[scene_id] = appeal
        identity = json.loads(components).get("performer_identity") or {}
        for item in identity.get("performers", []):
            performers.setdefault(str(item["performer_id"]), item)
    connection.close()
    return {
        "shown": shown,
        "shown_rank": {s: i for i, s in enumerate(shown)},
        "order": by_score,
        "rank": {s: i for i, s in enumerate(by_score)},
        "appeal": scores,
        "performers": performers,
        "source_lane": source_lane,
    }


def spearman(a: list[str], b: dict[str, int]) -> float:
    common = [s for s in a if s in b]
    ra = {s: i for i, s in enumerate(common)}
    rb_sorted = sorted(common, key=lambda s: b[s])
    rb = {s: i for i, s in enumerate(rb_sorted)}
    n = len(common)
    if n < 2:
        return 1.0
    d2 = sum((ra[s] - rb[s]) ** 2 for s in common)
    return 1 - 6 * d2 / (n * (n * n - 1))


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("backup", type=Path)
    parser.add_argument("derived", type=Path)
    parser.add_argument("work", type=Path)
    parser.add_argument("--top", type=int, default=100)
    parser.add_argument("--keep", action="store_true")
    args = parser.parse_args()
    if args.work.exists():
        sys.exit(f"{args.work} exists; pick a new directory")
    args.work.mkdir(parents=True)
    try:
        now_ms = int(time.time() * 1000)
        dbs = {
            name: prepare(args.backup, args.derived, args.work, name, name == "with")
            for name in ("without", "with")
        }
        source = sqlite3.connect(dbs["with"])
        config = json.loads(source.execute("SELECT config_json FROM curator_config").fetchone()[0])
        ordering = "varied" if config.get("diversity_enabled", True) else "score_first"
        names = dict(
            source.execute("SELECT performer_id, coalesce(name, '') FROM source_performer")
        )
        titles = dict(source.execute("SELECT scene_id, coalesce(title, '') FROM source_scene"))
        cast: dict[str, set[str]] = {}
        for scene_id, performer_id in source.execute(
            "SELECT scene_id, performer_id FROM scene_performer"
        ):
            cast.setdefault(scene_id, set()).add(performer_id)
        answers = source.execute(
            "SELECT matchup_id, left_performer_id, right_performer_id, outcome"
            " FROM performer_matchup ORDER BY matchup_id"
        ).fetchall()
        source.close()
        models = {}
        for name, db in dbs.items():
            started = time.time()
            models[name] = read_model(build(db, now_ms), ordering)
            print(f"<!-- built {name} in {time.time() - started:.0f}s -->", file=sys.stderr)
        report(models["without"], models["with"], answers, names, titles, cast, args.top, ordering)
    finally:
        if not args.keep:
            shutil.rmtree(args.work)


def fmt_rank(rank: int | None) -> str:
    return "-" if rank is None else str(rank + 1)


def performer_value(model: dict, performer: str) -> float:
    return (model["performers"].get(performer) or {}).get("value", 0.0)


def report(before, after, answers, names, titles, cast, top, ordering) -> None:
    b, a = before["order"], after["order"]
    sb, sa = before["shown"], after["shown"]
    asked = {p for _, left, right, _ in answers for p in (left, right)}
    print("# Matchup answers: counterfactual evaluation\n")
    print(f"{len(answers)} answers; {len(a)} For You scenes; same data and clock in both builds.\n")
    print("## Overall ranking\n")
    print("Score order ranks by the model alone. The shown order adds variety, which")
    print("reshuffles the neighbours of any scene that moved, so it changes more.\n")
    print(f"| | kept (score order) | kept (shown, {ordering}) |\n|---|---|---|")
    for k in (20, 100, 300, 1000):
        kept, kept_shown = len(set(b[:k]) & set(a[:k])), len(set(sb[:k]) & set(sa[:k]))
        print(f"| top {k} | {kept}/{k} | {kept_shown}/{k} |")
    print(f"\nSpearman, top 1000 by score: {spearman(b[:1000], after['rank']):.4f}")
    print(f"Spearman, top 1000 as shown: {spearman(sb[:1000], after['shown_rank']):.4f}")
    moved = [
        s
        for s in b[:1000]
        if s in after["rank"] and abs(after["rank"][s] - before["rank"][s]) >= 10
    ]
    print(f"Top-1000 scenes (score order) that moved 10+ places: {len(moved)}\n")

    def delta(scene_id: str) -> float:
        return after["appeal"].get(scene_id, 0) - before["appeal"].get(scene_id, 0)

    def why(scene_id: str) -> str:
        reasons = []
        people = cast.get(scene_id, set())
        for _, left, right, outcome in answers:
            if left in people and right in people and outcome != "tie":
                winner, loser = (left, right) if outcome == "left" else (right, left)
                reasons.append(f"shared: {names[winner]} > {names[loser]}")
        for performer in sorted(people & asked):
            if not any(names[performer] in r for r in reasons):
                reasons.append(names[performer])
        if reasons:
            return "; ".join(dict.fromkeys(reasons))
        return (
            "- (score unchanged; others moved)"
            if abs(delta(scene_id)) < 0.001
            else "- (via similar performers)"
        )

    def row(scene_id: str) -> str:
        before_rank = fmt_rank(before["rank"].get(scene_id))
        after_rank = fmt_rank(after["rank"].get(scene_id))
        title = titles.get(scene_id, scene_id)[:40]
        lane_before = before["source_lane"].get(scene_id)
        lane_after = after["source_lane"].get(scene_id)
        if lane_before and lane_after and lane_before != lane_after:
            after_rank += f" ({lane_before}→{lane_after})"
        return (
            f"| {before_rank} → {after_rank} | {delta(scene_id):+.3f} | {title} | {why(scene_id)} |"
        )

    header = "| rank (score order) | appeal Δ | scene | answers involved |\n|---|---|---|---|"
    print(f"## Entered top {top}\n\n{header}")
    for s in [s for s in a[:top] if s not in b[:top]]:
        print(row(s))
    print(f"\n## Left top {top}\n\n{header}")
    for s in [s for s in b[:top] if s not in a[:top]]:
        print(row(s))
    changed = sorted(
        (s for s in after["appeal"] if abs(delta(s)) >= 0.005), key=lambda s: -abs(delta(s))
    )
    print(f"\n## Biggest appeal changes ({len(changed)} scenes moved ≥ 0.005)\n\n{header}")
    for s in changed[:25]:
        print(row(s))

    def kind(left: str, right: str) -> str:
        shared = any(left in people and right in people for people in cast.values())
        return "costar" if shared else "cross"

    print("\n## Per answer (performer identity value)\n")
    print(
        "| # | kind | answer | draw: before → after | other: before → after |"
        "\n|---|---|---|---|---|"
    )
    per_kind: dict[str, list[float]] = {}
    for matchup_id, left, right, outcome in answers:
        w, o = (right, left) if outcome == "right" else (left, right)
        text = f"{names[w]} {'=' if outcome == 'tie' else '>'} {names[o]}"
        bw, aw = performer_value(before, w), performer_value(after, w)
        bo, ao = performer_value(before, o), performer_value(after, o)
        k = kind(left, right)
        stats = per_kind.setdefault(k, [0, 0, 0, 0])  # answers, ties, expected, surprise
        stats[0] += 1
        if outcome == "tie":
            stats[1] += 1
        elif bw - bo >= 0.02:
            stats[2] += 1
        elif bw - bo <= -0.02:
            stats[3] += 1
        print(f"| {matchup_id} | {k} | {text} | {bw:+.3f} → {aw:+.3f} | {bo:+.3f} → {ao:+.3f} |")
    print("\n## Per kind\n")
    print("Expected: the draw already led by 0.02+ without answers; surprise: it trailed.\n")
    print(
        "| kind | answers | ties | expected | surprise | no prior view |\n|---|---|---|---|---|---|"
    )
    for k, (total, ties, expected, surprise) in sorted(per_kind.items()):
        rest = total - ties - expected - surprise
        print(f"| {k} | {total} | {ties} | {expected} | {surprise} | {rest} |")
    # Each decided answer must widen the gap between its draw and the other,
    # unless the same performers' other answers pull the other way.
    involvement: dict[str, int] = {}
    for _, left, right, _ in answers:
        involvement[left] = involvement.get(left, 0) + 1
        involvement[right] = involvement.get(right, 0) + 1
    narrowed, explained = [], 0
    for matchup_id, left, right, outcome in answers:
        if outcome == "tie":
            continue
        w, o = (left, right) if outcome == "left" else (right, left)
        before_gap = performer_value(before, w) - performer_value(before, o)
        after_gap = performer_value(after, w) - performer_value(after, o)
        if after_gap > before_gap - 1e-9:
            continue
        if involvement[w] > 1 or involvement[o] > 1:
            explained += 1
        else:
            narrowed.append(
                f"#{matchup_id} {names[w]} > {names[o]}: gap {before_gap:+.3f} → {after_gap:+.3f}"
            )
    print("\n## Checks\n")
    verdict = "OK" if not narrowed else "VIOLATIONS\n  - " + "\n  - ".join(narrowed)
    print(f"- every decided answer widens its own gap: {verdict}")
    print(f"  ({explained} narrowed where the same performers' other answers outweigh it)")
    implied = implied_orderings(answers)
    print(f"- orderings implied by chains of answers, never asked directly: {implied}")


def implied_orderings(answers) -> int:
    beats: dict[str, set[str]] = {}
    asked = set()
    for _, left, right, outcome in answers:
        asked.add(frozenset((left, right)))
        if outcome != "tie":
            w, o = (left, right) if outcome == "left" else (right, left)
            beats.setdefault(w, set()).add(o)
    count = 0
    for start in beats:
        seen: set[str] = set()
        stack = list(beats[start])
        while stack:
            current = stack.pop()
            if current in seen:
                continue
            seen.add(current)
            stack.extend(beats.get(current, ()))
        count += sum(
            1 for other in seen if other != start and frozenset((start, other)) not in asked
        )
    return count


if __name__ == "__main__":
    main()
