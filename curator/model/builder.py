"""Build a deterministic, bounded preference model from features and outcomes."""

from __future__ import annotations

import hashlib
import json
import math
import sqlite3
import time
from collections import defaultdict
from collections.abc import Callable, Iterable, Mapping, Sequence
from dataclasses import asdict, dataclass, replace
from itertools import batched
from pathlib import Path
from typing import Any, cast

from curator import core
from curator.config import DEFAULT_CONFIG, CuratorConfig
from curator.events.contracts import DEFAULT_CALIBRATION, OBSERVED_PLAYBACK_SQL
from curator.features import FeatureBuilder, FeatureStore
from curator.features.builder import _fingerprint_table
from curator.features.profiles import NUMERIC_BLOCKS, NUMERIC_SCALES
from curator.features.store import StoredFeature
from curator.features.tag_groups import TagGroups, read_tag_groups
from curator.model.boundaries import scene_eligibility
from curator.model.curves import blend_appeal, direct_confidence, scene_recovery
from curator.model.fingerprint import SCORING_FINGERPRINT
from curator.profiling import current_trace, record_duration, span
from curator.storage import ModelStore, transaction
from curator.storage.artifacts import (
    ARTIFACT_SCHEMA_VERSION,
    activate_artifact,
    artifact_path,
    attach_build_sources,
    create_artifact,
    create_indexes,
    database_path,
    discard_artifact,
    publish_file,
    validate_artifact,
)
from curator.storage.retention import prune_snapshots

# ponytail: 0.005 removed 38% of measured seeds; make configurable only if
# library-specific timing and quality measurements justify the extra surface.
PERFORMER_SIMILARITY_AFFINITY_CUTOFF = 0.005
# A performer's own rating: the Stash rating, unless it is still the one
# Curator wrote from the ladder, which stands in for the rating before it
# (performer_rating_write). Mirrors core's ownPerformerRatingSQL.
OWN_PERFORMER_RATING_SQL = (
    "CASE WHEN w.performer_id IS NOT NULL AND p.rating100 IS w.written_rating100"
    " THEN w.original_rating100 ELSE p.rating100 END"
)
OWN_PERFORMER_RATING_FROM = (
    "source_performer p LEFT JOIN performer_rating_write w ON w.performer_id = p.performer_id"
)
MODEL_BUILD_VERSION = 4
# Half a direct answer (8): see _inherit_tag_preferences.
INHERITED_SUPPORT = 4.0
# Pseudo-watches at the library rate that shrink a thin tag's watch lift.
WATCH_LIFT_SHRINK = 10.0


@dataclass(frozen=True)
class ModelBuildResult:
    model_id: str
    feature_version: str
    scene_count: int
    labeled_scene_count: int
    reused: bool
    stage_timings_ms: dict[str, int]


# The label signal for a "Just this scene" answer; it never reaches training.
SCENE_ONLY_SIGNAL = "scene_reason_scene"
# Local performers and their StashDB ids, from the cached external links.
LINKED_PERFORMERS = """
    SELECT link.key AS performer_id, link.value AS stash_id
    FROM application_meta m, json_each(json_extract(m.value, '$.links.performers')) link
    WHERE m.key='external_links'
"""
# Every reason subject with its answer: Why these? answers on library scenes,
# "What put you off?" answers on dismissed StashDB scenes, and disliked StashDB
# performers that have since linked to a local performer.
REASON_ROWS = f"""
    SELECT r.subject_type, r.subject_id, a.polarity, a.occurred_at_ms, a.answer_id
    FROM scene_reason r JOIN scene_reason_answer a ON a.answer_id=r.answer_id
    UNION ALL
    SELECT r.subject_type, r.subject_id, a.polarity, a.occurred_at_ms, a.answer_id
    FROM external_scene_reason r
    JOIN external_scene_reason_answer a ON a.answer_id=r.answer_id
    UNION ALL
    SELECT 'performer', l.performer_id, -1, d.created_at_ms,
           'stashdb-performer:' || d.performer_id
    FROM external_performer_dislike d JOIN ({LINKED_PERFORMERS}) l ON l.stash_id=d.performer_id
"""


@dataclass(frozen=True)
class _SceneLabel:
    """A scene's aggregated feedback, split into two channels.

    ``outcome``/``confidence``/``effective_evidence`` cover every signal and
    drive feature-affinity learning; ``absolute_*`` is what materializes as
    the scene's own appeal. Every current label signal is absolute, so the two
    agree; pairwise evidence (implicit skips) enters affinities as matched
    pair events instead of labels.
    """

    outcome: float
    confidence: float
    effective_evidence: float
    signal_types: tuple[str, ...]
    absolute_outcome: float = 0.0
    absolute_evidence: float = 0.0


@dataclass(frozen=True)
class _Affinity:
    feature_id: str
    affinity: float
    confidence: float
    support: float
    scene_count: int
    contexts: dict[str, object]


@dataclass(frozen=True)
class _Prior:
    value: float
    confidence: float


@dataclass(frozen=True)
class _NeighborEvidence:
    value: float
    outcome_mean: float
    lift: float
    confidence: float
    total_weight: float
    neighbors: tuple[dict[str, object], ...]


@dataclass(frozen=True)
class _PairEvent:
    """One implicit comparison: a played or thumbed card beating an earlier
    card it was shown below. ``confidence`` is the surprise-weighted value."""

    winner_scene: str
    loser_scene: str
    confidence: float


@dataclass(frozen=True)
class _Score:
    scene_id: str
    general_appeal: float
    direct_appeal: float
    direct_confidence: float
    appeal: float
    current_fit: float
    confidence: float
    metadata_confidence: float
    recovery: float
    components: dict[str, object]
    neighbors: tuple[dict[str, object], ...]
    eligibility: dict[str, object]


def _clamp(value: float, lower: float = -1.0, upper: float = 1.0) -> float:
    return max(lower, min(upper, value))


RATING_SIGNALS = frozenset({"scene_rating", "curation_rating"})


def _rating_line(rating100: int) -> float:
    """The uncalibrated reading of a Stash rating: 50 neutral, 0 and 100 the ends."""
    return _clamp((rating100 - 50) / 50)


def _rating_calibration(
    behavior: list[tuple[int, list[tuple[float, float, str]]]], support: float
) -> list[float]:
    """What each rating bucket (0, 10, ..., 100) means for this library.

    Ranking plugins (ELO percentiles, tiers, brackets) and users who only rate
    what they keep put well-liked scenes low on the scale, where the plain line
    reads them as dislikes. Each bucket's value is the mean non-rating outcome
    (plays, repeats, O's, thumbs) of its rated scenes, shrunk toward the line
    by ``support`` pseudo-scenes and made non-decreasing in the rating. The
    caller only ever lifts a rating to this value, never lowers it.
    ``behavior`` is (rating100, non-rating signals) in a fixed scene order.
    """
    weights = [0.0] * 11
    sums = [0.0] * 11
    for rating100, scene_signals in behavior:
        evidence = sum(confidence for _, confidence, _ in scene_signals)
        if evidence <= 0:
            continue
        outcome = sum(value * confidence for value, confidence, _ in scene_signals) / evidence
        weight = 1 - math.exp(-evidence)
        bucket = min(10, max(0, (rating100 + 5) // 10))
        weights[bucket] += weight
        sums[bucket] += weight * outcome
    # Pool adjacent violators: merge buckets until the means never decrease.
    blocks: list[tuple[float, float, int]] = []  # (weighted sum, weight, bucket count)
    for bucket in range(11):
        weight = weights[bucket] + support
        total = sums[bucket] + support * _rating_line(bucket * 10)
        count = 1
        while blocks and blocks[-1][0] / blocks[-1][1] >= total / weight:
            previous_total, previous_weight, previous_count = blocks.pop()
            total += previous_total
            weight += previous_weight
            count += previous_count
        blocks.append((total, weight, count))
    result: list[float] = []
    for total, weight, count in blocks:
        result.extend([total / weight] * count)
    return result


def _calibrated_rating(rating100: int, calibration: list[float]) -> float:
    rating100 = min(100, max(0, rating100))
    low = rating100 // 10
    high = min(10, low + 1)
    fraction = (rating100 - low * 10) / 10
    calibrated = calibration[low] + fraction * (calibration[high] - calibration[low])
    return max(_rating_line(rating100), _clamp(calibrated))


def _soft_bound(value: float, bound: float, knee: float = 0.8) -> float:
    """Bound a component without collapsing ordering at the cap.

    Exact below ``knee * bound`` — where a hard clamp was inactive anyway —
    then smoothly asymptotic to ``bound``. A hard clamp maps every strong
    scene to the identical value, so scenes that saturate stop being
    comparable: 41 scenes shared an appeal of exactly 1.0 on a real library,
    and 43 of the top 200 shared a score with another scene. Appeal is
    ranked and thresholded directly (Prune, Sentiment review), so those ties
    are lost information, not a harmless display detail.

    ``1 - exp(-t)`` rather than ``tanh(t)``: the same saturating shape, but
    the exponential is already used across the Go/Python boundary here and
    is proven to agree bit-for-bit, which the artifact parity gate requires.
    """
    knee_at = knee * bound
    head = bound - knee_at
    magnitude = abs(value)
    if magnitude <= knee_at or head <= 0:
        return _clamp(value, -bound, bound)
    return math.copysign(knee_at + head * (1 - math.exp(-(magnitude - knee_at) / head)), value)


def _number(value: object) -> float:
    return float(value) if isinstance(value, (int, float)) else 0.0


def _affinity_sanity_check(
    artifact: sqlite3.Connection,
    model_id: str,
    computed_affinity_count: int,
) -> None:
    """Issue #186 build-time guard: fail the build loudly when the in-memory
    affinity computation produced rows but the write path landed zero of them.

    The write is the only silently-corruptible stage here: the load-induced
    in-memory loss (affinities computed empty under heavy load) is not reliably
    distinguishable from a legitimately empty build (a corpus whose labels have
    no absolute evidence and whose pair events cancel out), so this check does
    NOT fire on an empty in-memory result — it verifies what the build said it
    computed actually reached the artifact table. Mirrors
    modelAffinitySanityCheck in core/modelbuild3.go.
    """
    if computed_affinity_count <= 0:
        return
    affinity_count = int(
        artifact.execute(
            "SELECT count(*) FROM feature_affinity WHERE model_id=?", (model_id,)
        ).fetchone()[0]
    )
    if affinity_count == computed_affinity_count:
        return
    raise RuntimeError(
        "model build sanity check failed at model.publish: "
        f"feature_affinity has {affinity_count} rows but the build computed "
        f"{computed_affinity_count}; refusing to publish a model whose "
        "content affinities were not fully written"
    )


def _edge_matches(entry: dict[str, object]) -> list[Any]:
    """The build's similar-performer matches, validated for persistence."""
    matches = entry.get("matches")
    if not isinstance(matches, list):
        raise RuntimeError("performer similarity result is missing matches")
    return matches


_CLASSIFICATION_FAMILIES = (
    "content",
    "content_neighbor",
    "performer_identity",
    "performer_similarity",
    "studio",
    "structure",
)


def _classification_payload(
    components: dict[str, object], *, stretch_contributor_count: int = 3
) -> dict[str, object]:
    """Slim component view that lane classification reads.

    Classification only needs the six family values, the direct signals, and a
    bounded Stretch contributor list; this avoids storing (and later parsing) the
    full components_json with its unbounded top-contributor metadata for every
    scene.
    """
    payload: dict[str, object] = {}
    for family in _CLASSIFICATION_FAMILIES:
        component = components.get(family)
        value = component.get("value") if isinstance(component, dict) else 0.0
        payload[family] = {"value": _number(value)}
    direct = components.get("direct")
    payload["direct"] = {
        "signals": list(direct.get("signals", [])) if isinstance(direct, dict) else []
    }
    payload["stretch_contributors"] = _stretch_contributor_payload(
        components, count=stretch_contributor_count
    )
    return payload


def _stored_components(components: dict[str, object]) -> dict[str, object]:
    """components_json without the build-only stretch_candidates lists.

    _classification_payload has already condensed them into stretch_contributors;
    they were over half of every stored row and every slate item.
    """
    return {
        family: (
            {key: value for key, value in component.items() if key != "stretch_candidates"}
            if isinstance(component, dict)
            else component
        )
        for family, component in components.items()
    }


def _confirmed_tag_candidates(contributions: list[dict[str, object]]) -> list[dict[str, object]]:
    """Content-family contributions restricted to StashDB-confirmed tags.

    Unconfirmed tags cannot be named as a Stretch taste
    dimension — see docs/workpackage-lane-redesign.md ("Facets, not tags").
    """
    candidates = []
    for item in contributions:
        metadata = item.get("metadata")
        if not isinstance(metadata, dict) or metadata.get("tag_id") is None:
            continue
        # A performer trait the user leans against is not a taste to stretch.
        if metadata.get("describes_performer") is True:
            continue
        reason = metadata.get("role_reason")
        if not (isinstance(reason, str) and reason.startswith("stashdb_")):
            continue
        candidates.append(
            {
                "feature_id": item["feature_id"],
                "name": metadata.get("tag_name") or item["name"],
                "facet_type": "tag",
                "value": item["value"],
                "affinity": item["affinity"],
                "confidence": item["confidence"],
                "effective_support": item["effective_support"],
            }
        )
    return candidates


_STRETCH_CONTRIBUTOR_FIELDS = (
    "feature_id",
    "name",
    "facet_type",
    "value",
    "affinity",
    "confidence",
    "effective_support",
)


def _stretch_contributor_payload(components: dict[str, object], *, count: int) -> dict[str, object]:
    """Bounded positive/negative contributor list for the Stretch lane.

    Combines the confirmed-tag and studio candidates computed alongside the
    content/studio components, sorted by signed value, and capped at `count` per
    side — six small records rather than the unbounded per-feature detail
    258452e removed from classification_json.
    """
    pool: list[dict[str, object]] = []
    for family in ("content", "studio"):
        component = components.get(family)
        if isinstance(component, dict):
            pool.extend(cast(list[dict[str, object]], component.get("stretch_candidates") or []))
    positive = sorted(
        (item for item in pool if _number(item.get("value")) > 0),
        key=lambda item: (-_number(item["value"]), str(item["name"])),
    )[:count]
    negative = sorted(
        (item for item in pool if _number(item.get("value")) < 0),
        key=lambda item: (_number(item["value"]), str(item["name"])),
    )[:count]
    return {
        "positive": [{key: item[key] for key in _STRETCH_CONTRIBUTOR_FIELDS} for item in positive],
        "negative": [{key: item[key] for key in _STRETCH_CONTRIBUTOR_FIELDS} for item in negative],
    }


def _entity_dormancy_rows(
    artifact: sqlite3.Connection, model_id: str, feature_version: str
) -> list[tuple[str, str, int, float, int, int]]:
    """Per-entity (performer/studio/confirmed tag) play history for the
    Dormant lane: entity_type, entity_id, last_played_at_ms, positive_strength,
    play_count, distinct_scene_count.

    Only entities with at least one recorded play appear (last_played_at_ms
    has no meaningful value otherwise, and the Dormant gate's play_count
    floor would reject them anyway). positive_strength averages over
    *distinct* played scenes, not raw play events, so a scene replayed many
    times doesn't out-vote scenes played once each. Tags are restricted to
    StashDB-confirmed ones (see docs/workpackage-lane-redesign.md, "Tag
    confirmation") since the lane names the entity to the user, and their
    positive_strength comes from the tag's own learned feature_affinity
    rather than a play-weighted mean — the taste signal is in the affinity,
    not in how many of the tag's scenes happened to be played.
    """
    rows: list[tuple[str, str, int, float, int, int]] = []
    performer_rows = artifact.execute(
        """
        WITH plays AS (
            SELECT sp.performer_id AS entity_id, spl.scene_id, spl.played_at_ms
            FROM scene_performer sp JOIN source_play spl ON spl.scene_id = sp.scene_id
        ),
        stats AS (
            SELECT entity_id, max(played_at_ms) AS last_played_at_ms, count(*) AS play_count,
                   count(DISTINCT scene_id) AS distinct_scene_count
            FROM plays GROUP BY entity_id
        ),
        distinct_scenes AS (SELECT DISTINCT entity_id, scene_id FROM plays),
        appeal AS (
            SELECT ds.entity_id,
                   sum(mss.direct_appeal * mss.direct_confidence) AS weighted_sum,
                   sum(mss.direct_confidence) AS weight_sum
            FROM distinct_scenes ds
            JOIN model_scene_score mss ON mss.scene_id = ds.scene_id AND mss.model_id = ?
            GROUP BY ds.entity_id
        )
        SELECT s.entity_id, s.last_played_at_ms, s.play_count, s.distinct_scene_count,
               COALESCE(a.weighted_sum, 0) AS weighted_sum, COALESCE(a.weight_sum, 0) AS weight_sum
        FROM stats s LEFT JOIN appeal a ON a.entity_id = s.entity_id
        """,
        (model_id,),
    )
    for row in performer_rows:
        weight_sum = _number(row["weight_sum"])
        positive_strength = _number(row["weighted_sum"]) / weight_sum if weight_sum else 0.0
        rows.append(
            (
                "performer",
                str(row["entity_id"]),
                int(row["last_played_at_ms"]),
                positive_strength,
                int(row["play_count"]),
                int(row["distinct_scene_count"]),
            )
        )
    studio_rows = artifact.execute(
        """
        WITH plays AS (
            SELECT ss.studio_id AS entity_id, spl.scene_id, spl.played_at_ms
            FROM source_scene ss JOIN source_play spl ON spl.scene_id = ss.scene_id
            WHERE ss.studio_id IS NOT NULL
        ),
        stats AS (
            SELECT entity_id, max(played_at_ms) AS last_played_at_ms, count(*) AS play_count,
                   count(DISTINCT scene_id) AS distinct_scene_count
            FROM plays GROUP BY entity_id
        ),
        distinct_scenes AS (SELECT DISTINCT entity_id, scene_id FROM plays),
        appeal AS (
            SELECT ds.entity_id,
                   sum(mss.direct_appeal * mss.direct_confidence) AS weighted_sum,
                   sum(mss.direct_confidence) AS weight_sum
            FROM distinct_scenes ds
            JOIN model_scene_score mss ON mss.scene_id = ds.scene_id AND mss.model_id = ?
            GROUP BY ds.entity_id
        )
        SELECT s.entity_id, s.last_played_at_ms, s.play_count, s.distinct_scene_count,
               COALESCE(a.weighted_sum, 0) AS weighted_sum, COALESCE(a.weight_sum, 0) AS weight_sum
        FROM stats s LEFT JOIN appeal a ON a.entity_id = s.entity_id
        """,
        (model_id,),
    )
    for row in studio_rows:
        weight_sum = _number(row["weight_sum"])
        positive_strength = _number(row["weighted_sum"]) / weight_sum if weight_sum else 0.0
        rows.append(
            (
                "studio",
                str(row["entity_id"]),
                int(row["last_played_at_ms"]),
                positive_strength,
                int(row["play_count"]),
                int(row["distinct_scene_count"]),
            )
        )
    tag_rows = artifact.execute(
        """
        WITH confirmed_tags AS (
            SELECT fd.feature_id, json_extract(fd.metadata_json, '$.tag_id') AS tag_id
            FROM feature_definition fd
            WHERE fd.feature_version = ? AND fd.family = 'content'
              AND json_extract(fd.metadata_json, '$.tag_id') IS NOT NULL
              AND json_extract(fd.metadata_json, '$.role_reason') LIKE 'stashdb_%'
        ),
        plays AS (
            SELECT ct.tag_id AS entity_id, spl.scene_id, spl.played_at_ms
            FROM scene_tag st
            JOIN confirmed_tags ct ON ct.tag_id = st.tag_id
            JOIN source_play spl ON spl.scene_id = st.scene_id
        ),
        stats AS (
            SELECT entity_id, max(played_at_ms) AS last_played_at_ms, count(*) AS play_count,
                   count(DISTINCT scene_id) AS distinct_scene_count
            FROM plays GROUP BY entity_id
        )
        SELECT s.entity_id, s.last_played_at_ms, s.play_count, s.distinct_scene_count,
               fa.affinity, fa.confidence
        FROM stats s
        JOIN confirmed_tags ct ON ct.tag_id = s.entity_id
        JOIN feature_affinity fa ON fa.feature_id = ct.feature_id AND fa.model_id = ?
        """,
        (feature_version, model_id),
    )
    for row in tag_rows:
        rows.append(
            (
                "tag",
                str(row["entity_id"]),
                int(row["last_played_at_ms"]),
                _number(row["affinity"]) * _number(row["confidence"]),
                int(row["play_count"]),
                int(row["distinct_scene_count"]),
            )
        )
    return rows


# A performer who wins every head-to-head matchup moves as far as a 100
# rating; a pair answer is relative, so its confidence stays below a rating's.
PERFORMER_MATCHUP_BOUND = 0.10
PERFORMER_MATCHUP_MAX_CONFIDENCE = 0.60
# Floor of the share, in scenes two performers share, that the one co-star
# answers say is not the draw keeps of the credit for what went well (and the
# draw of the blame for what went badly); reached only after many answers.
PERFORMER_MATCHUP_LOSER_CREDIT = 0.25


def _co_star_share(n: float) -> float:
    """Share of credit kept after n net co-star answers: one tap is a moderate
    step (0.625), two keep 0.5, many approach PERFORMER_MATCHUP_LOSER_CREDIT."""
    return 1 - (1 - PERFORMER_MATCHUP_LOSER_CREDIT) * n / (n + 1)


def _credit_of(
    credit: dict[str, dict[str, tuple[float, float]]],
    scene_id: str,
    feature: StoredFeature,
    outcome: float,
) -> float:
    """A performer feature's share of one piece of evidence from a scene shared
    in decided co-star answers: the one who is not the draw keeps a reduced
    share of what went well, the draw of what went badly."""
    if feature.family != "performer_identity":
        return 1.0
    role = credit.get(scene_id, {}).get(feature.name.removeprefix("performer:"))
    if role is None:
        return 1.0
    as_draw, as_other = role
    if outcome > 0 and as_other > 0:
        return _co_star_share(as_other)
    if outcome < 0 and as_draw > 0:
        return _co_star_share(as_draw)
    return 1.0


PERFORMER_MATCHUP_SCALE = 10.0
PERFORMER_MATCHUP_RIDGE = 50.0
PERFORMER_MATCHUP_SWEEPS = 50


def _matchup_offsets(
    answers: Sequence[tuple[str, str, float]], anchors: Mapping[str, float]
) -> dict[str, float]:
    """Bradley-Terry fit of every answer (left, right, left score) at once.

    Each performer starts from their anchor (viewing, favourite and rating)
    and gets an offset, pulled to zero by a ridge, so that P(i beats j) =
    sigmoid(scale * (anchor_i + offset_i - anchor_j - offset_j)) explains
    the answers: upsets move more than foregone answers, offsets travel
    along chains, and a tie (half a win each way) pulls together two
    performers the ladder puts far apart. Mirrors Go matchupOffsets.
    """
    involved: dict[str, list[int]] = {}
    for index, (left, right, _) in enumerate(answers):
        involved.setdefault(left, []).append(index)
        involved.setdefault(right, []).append(index)
    ids = sorted(involved)
    offsets = dict.fromkeys(ids, 0.0)
    for _ in range(PERFORMER_MATCHUP_SWEEPS):
        for performer in ids:
            gradient = 2 * PERFORMER_MATCHUP_RIDGE * offsets[performer]
            curvature = 2 * PERFORMER_MATCHUP_RIDGE
            for index in involved[performer]:
                left, right, left_score = answers[index]
                opponent, score = right, left_score
                if performer == right:
                    opponent, score = left, 1 - left_score
                x = PERFORMER_MATCHUP_SCALE * (
                    anchors.get(performer, 0.0)
                    + offsets[performer]
                    - anchors.get(opponent, 0.0)
                    - offsets[opponent]
                )
                expected = 1 / (1 + math.exp(-x))
                gradient -= PERFORMER_MATCHUP_SCALE * (score - expected)
                curvature += (
                    PERFORMER_MATCHUP_SCALE * PERFORMER_MATCHUP_SCALE * expected * (1 - expected)
                )
            offsets[performer] -= gradient / curvature
    return {
        performer: max(-PERFORMER_MATCHUP_BOUND, min(PERFORMER_MATCHUP_BOUND, offset))
        for performer, offset in offsets.items()
    }


# Tag matchups (mirror core/tagmatchup.go and applyTagMatchups): a tag valued
# this far from zero has a clear view, and picks only nudge it; nearer zero
# they may move it up to TAG_MATCHUP_OPEN_BOUND with a weaker ridge.
TAG_MATCHUP_OPINION = 0.3
TAG_MATCHUP_OPEN_BOUND = 0.4
TAG_MATCHUP_SKIP_KEEP = 0.5
TAG_MATCHUP_SURE_CHANCE = 0.8
TAG_MATCHUP_NOT_FOR_ME = 0.3
TAG_MATCHUP_LINE_KEY = "tag_matchup_line"
TAG_MATCHUP_SKIP_KEY = "tag_matchup_skip"


def _tag_matchup_ridge(anchor: float) -> float:
    return PERFORMER_MATCHUP_RIDGE * (0.2 + 0.8 * min(1.0, abs(anchor) / TAG_MATCHUP_OPINION))


def _tag_matchup_fit(
    answers: Sequence[tuple[str, str, float]], anchors: Mapping[str, float]
) -> tuple[dict[str, float], dict[str, float]]:
    """Each answered tag's offset and the spread of its place. Mirrors Go
    tagMatchupFit: per-tag ridge and bound set by how clear its value is."""
    involved: dict[str, list[int]] = {}
    for index, (left, right, _) in enumerate(answers):
        involved.setdefault(left, []).append(index)
        involved.setdefault(right, []).append(index)
    ids = sorted(involved)
    offsets = dict.fromkeys(ids, 0.0)
    spread: dict[str, float] = {}
    for _ in range(PERFORMER_MATCHUP_SWEEPS):
        for tag in ids:
            ridge = _tag_matchup_ridge(anchors.get(tag, 0.0))
            gradient = 2 * ridge * offsets[tag]
            curvature = 2 * ridge
            for index in involved[tag]:
                left, right, left_score = answers[index]
                opponent, score = right, left_score
                if tag == right:
                    opponent, score = left, 1 - left_score
                x = PERFORMER_MATCHUP_SCALE * (
                    anchors.get(tag, 0.0)
                    + offsets[tag]
                    - anchors.get(opponent, 0.0)
                    - offsets[opponent]
                )
                expected = 1 / (1 + math.exp(-x))
                gradient -= PERFORMER_MATCHUP_SCALE * (score - expected)
                curvature += (
                    PERFORMER_MATCHUP_SCALE * PERFORMER_MATCHUP_SCALE * expected * (1 - expected)
                )
            offsets[tag] -= gradient / curvature
            clear = min(1.0, abs(anchors.get(tag, 0.0)) / TAG_MATCHUP_OPINION)
            bound = PERFORMER_MATCHUP_BOUND + (TAG_MATCHUP_OPEN_BOUND - PERFORMER_MATCHUP_BOUND) * (
                1 - clear
            )
            offsets[tag] = max(-bound, min(bound, offsets[tag]))
            spread[tag] = 1 / math.sqrt(curvature)
    return offsets, spread


def _tag_matchup_line_zero(place: Mapping[str, float], line: str) -> float:
    if line not in place:
        return 0.0
    below = [value for value in place.values() if value < place[line]]
    following = max(below) if below else place[line] - 0.1
    return (place[line] + following) / 2


def _tag_matchup_below(
    place: Mapping[str, float], spread: Mapping[str, float], line: str
) -> dict[str, float]:
    if line not in place:
        return {}
    zero = _tag_matchup_line_zero(place, line)
    out: dict[str, float] = {}
    for tag, value in place.items():
        if tag == line or value >= zero:
            continue
        chance = 0.5 * math.erfc((value - zero) / (spread[tag] * math.sqrt(2)))
        out[tag] = min(1.0, (chance - 0.5) / (TAG_MATCHUP_SURE_CHANCE - 0.5))
    return out


def _matchup_confidence(answers: float) -> float:
    return PERFORMER_MATCHUP_MAX_CONFIDENCE * answers / (answers + 2)


class PreferenceModelBuilder:
    def __init__(
        self,
        connection: sqlite3.Connection,
        config: CuratorConfig = DEFAULT_CONFIG,
        *,
        clock_ms: Callable[[], int] | None = None,
        progress: Callable[[int, int], None] | None = None,
    ) -> None:
        self.connection = connection
        self.config = config
        self.clock_ms = clock_ms or (lambda: time.time_ns() // 1_000_000)
        self.progress = progress

    def build(self) -> ModelBuildResult:
        started = time.perf_counter()
        stage_started = started
        timings: dict[str, int] = {}
        # FeatureBuilder is deterministic and reuses an existing version when neither
        # source data nor feature configuration changed. Always ask it for the current
        # version so a feature-only configuration change cannot silently train against
        # stale vectors.
        feature = FeatureBuilder(
            self.connection,
            self.config,
            clock_ms=self.clock_ms,
            progress=lambda processed, total: self._report(0.25 * processed / max(1, total)),
        ).build()
        feature_version = feature.feature_version
        self._report(0.25)
        timings.update(
            {f"feature_{name}": duration for name, duration in feature.stage_timings_ms.items()}
        )
        record_duration(
            "python",
            "model.features",
            round((time.perf_counter() - stage_started) * 1000),
        )
        stage_started = time.perf_counter()
        reference_at_ms = (self.clock_ms() // 86_400_000) * 86_400_000
        labels = self._scene_labels()
        training_labels = self._training_labels(labels)
        self._report(0.30)
        timings["labels"] = round((time.perf_counter() - stage_started) * 1000)
        record_duration("python", "model.labels", timings["labels"])
        evidence_fingerprint = self._evidence_fingerprint(labels)
        # SCORING_FINGERPRINT makes the code that produced the artifact part of
        # the key: without it an algorithm change with unchanged data and config
        # yields the same model_id, and the build reuses the previous
        # algorithm's artifact instead of rebuilding.
        model_digest = hashlib.sha256(
            (
                f"{feature_version}\0{evidence_fingerprint}\0{self._source_fingerprint()}\0"
                f"{self.config.canonical_json()}\0{PERFORMER_SIMILARITY_AFFINITY_CUTOFF}\0"
                f"{MODEL_BUILD_VERSION}\0{reference_at_ms}\0{SCORING_FINGERPRINT}"
            ).encode()
        ).hexdigest()
        model_id = f"model-{model_digest[:20]}"
        existing = self.connection.execute(
            """
            SELECT status, artifact_basename, validation_status FROM model_version
            WHERE model_id=?
            """,
            (model_id,),
        ).fetchone()
        if (
            existing
            and existing["status"] == "published"
            and existing["validation_status"] == "valid"
            and existing["artifact_basename"]
            and artifact_path(
                database_path(self.connection), str(existing["artifact_basename"])
            ).is_file()
        ):
            with transaction(self.connection):
                self.connection.execute(
                    "UPDATE model_version SET reuse_count=reuse_count+1 WHERE model_id=?",
                    (model_id,),
                )
            self._report(1.0)
            timings["total"] = round((time.perf_counter() - started) * 1000)
            return self._result(
                model_id, feature_version, len(labels), reused=True, timings=timings
            )

        model_config_json = json.dumps(
            {
                "config": asdict(self.config),
                "model_build_version": MODEL_BUILD_VERSION,
                "reference_at_ms": reference_at_ms,
                "scoring_fingerprint": SCORING_FINGERPRINT,
            },
            sort_keys=True,
            separators=(",", ":"),
        )
        model_store = ModelStore(self.connection)
        if existing is None:
            model_store.start_build(
                model_id=model_id,
                feature_version=feature_version,
                config=json.loads(model_config_json),
                sync_watermark=self._sync_watermark(),
                created_at_ms=self.clock_ms(),
            )
        else:
            with transaction(self.connection):
                self.connection.execute(
                    "UPDATE model_version SET status='building' WHERE model_id=?", (model_id,)
                )
        try:
            stage_started = time.perf_counter()
            scene_features = FeatureStore(self.connection).entity_features(feature_version, "scene")
            label_mean = self._label_mean(training_labels)
            # _affinities' general per-scene loop is scoped to the absolute
            # channel (see _affinities), so its own baseline is too.
            absolute_label_mean = self._absolute_label_mean(training_labels)
            affinities = self._affinities(scene_features, training_labels, absolute_label_mean)
            self._report(0.35)
            timings["affinities"] = round((time.perf_counter() - stage_started) * 1000)
            record_duration("python", "model.affinities", timings["affinities"])
            stage_started = time.perf_counter()
            scores, performer_similarity_scores = self._scores(
                feature_version,
                scene_features,
                affinities,
                labels,
                training_labels,
                label_mean,
                reference_at_ms,
                timings,
            )
            score_total = round((time.perf_counter() - stage_started) * 1000)
            timings["scoring"] = max(0, score_total - timings["similarity"])
            record_duration("python", "model.scores", score_total)
            stage_started = time.perf_counter()
            score_count = len(scores)
            labeled_count = len(labels)
            artifact, temporary, final, write_timings = self._write_model_tables(
                model_id,
                feature_version,
                affinities,
                labels,
                scores,
                performer_similarity_scores,
            )
            # Issue #214: release the build's in-memory working set (scene
            # feature matrix, affinities, scores, performer edges) before the
            # lane-classification and ordering-materialization stages, so their
            # peak memory no longer stacks on top of it.
            del scene_features, affinities, labels, training_labels, scores
            del performer_similarity_scores
            timings.update(write_timings)
            timings.update(
                self._publish_tail(artifact, temporary, final, model_id, score_count, timings)
            )
            self._report(0.98)
            record_duration(
                "python",
                "model.publish",
                round((time.perf_counter() - stage_started) * 1000),
            )
        except Exception:
            model_store.fail(model_id)
            raise
        stage_started = time.perf_counter()
        prune_snapshots(self.connection)
        timings["cleanup"] = round((time.perf_counter() - stage_started) * 1000)
        self._report(1.0)
        timings["total"] = round((time.perf_counter() - started) * 1000)
        return self._result(model_id, feature_version, labeled_count, reused=False, timings=timings)

    def _report(self, fraction: float) -> None:
        if self.progress:
            self.progress(round(fraction * 1_000), 1_000)

    def _result(
        self,
        model_id: str,
        feature_version: str,
        labeled: int,
        *,
        reused: bool,
        timings: dict[str, int],
    ) -> ModelBuildResult:
        count = int(
            self.connection.execute(
                "SELECT count(*) FROM model_scene_score WHERE model_id=?", (model_id,)
            ).fetchone()[0]
        )
        return ModelBuildResult(model_id, feature_version, count, labeled, reused, timings)

    def _scene_labels(self) -> dict[str, _SceneLabel]:
        signals: dict[str, list[tuple[float, float, str]]] = defaultdict(list)
        for row in self.connection.execute(
            """
            SELECT scene_id, event_type, outcome, confidence, payload_json FROM behavior_event
            WHERE scene_id IS NOT NULL AND outcome IS NOT NULL ORDER BY scene_id, occurred_at_ms
            """
        ):
            payload = json.loads(row["payload_json"])
            signals[str(row["scene_id"])].append(
                (
                    float(row["outcome"]),
                    float(row["confidence"]),
                    str(payload.get("primary_signal", row["event_type"])),
                )
            )
        for row in self.connection.execute(
            """
            SELECT scene_id, feedback_type, occurred_at_ms FROM feedback
            WHERE reversed_by_id IS NULL AND feedback_type IN ('thumb_up', 'thumb_down')
            ORDER BY scene_id, occurred_at_ms
            """
        ):
            signals[str(row["scene_id"])].append(
                (
                    DEFAULT_CALIBRATION.thumb_up_value
                    if row["feedback_type"] == "thumb_up"
                    else DEFAULT_CALIBRATION.thumb_down_value,
                    DEFAULT_CALIBRATION.explicit_feedback_confidence,
                    str(row["feedback_type"]),
                )
            )
        for row in self.connection.execute(
            """
            SELECT scene_id, value FROM feedback
            WHERE reversed_by_id IS NULL AND feedback_type='curation_rating'
            ORDER BY scene_id, occurred_at_ms
            """
        ):
            value = row["value"]
            try:
                rating = int(value)
            except (TypeError, ValueError):
                continue
            if not 0 <= rating <= 10:
                continue
            signals[str(row["scene_id"])].append(
                (
                    _clamp((rating - 5) / 5),
                    self.config.model.curation_rating_confidence,
                    "curation_rating",
                )
            )
        # A Stash rating keeps its place in the scene's signal order; its value
        # is filled in below, once the non-rating evidence it is calibrated
        # against is known.
        ratings: dict[str, tuple[int, int]] = {}
        for row in self.connection.execute(
            "SELECT scene_id, rating100 FROM source_scene WHERE rating100 IS NOT NULL"
        ):
            scene_id = str(row["scene_id"])
            ratings[scene_id] = (len(signals[scene_id]), int(row["rating100"]))
            signals[scene_id].append(
                (0.0, self.config.model.scene_rating_confidence, "scene_rating")
            )
        for row in self.connection.execute(
            """SELECT scene_id, value FROM feedback
               WHERE reversed_by_id IS NULL AND feedback_type='impact_correction'
               ORDER BY scene_id, occurred_at_ms"""
        ):
            value = str(row["value"])
            try:
                outcome = float(value)
            except (TypeError, ValueError):
                continue
            if outcome not in (1.0, -1.0):
                continue
            # A deliberate "this impact move is wrong" correction is direct
            # evidence about the scene's own appeal, so it feeds the absolute
            # channel (unlike a pairwise comparison). Direction: +1 moves the
            # scene up (a demotion was wrong), -1 moves it down (a promotion
            # was wrong).
            signals[str(row["scene_id"])].append(
                (outcome, self.config.model.impact_correction_confidence, "impact_correction")
            )
        # Why these? answers about the scene itself, at a thumb's value and
        # confidence (without a thumb's Prune side effects). "Just this scene"
        # is about this scene only: it moves the scene's own appeal but is left
        # out of the training labels, so nothing generalizes from it. A flip
        # ("Curator has it backwards") without it generalizes: a mild one as a
        # slight correction (scene_reason_flip_value/confidence), a strong one
        # like a thumb.
        for row in self.connection.execute(
            """
            SELECT a.scene_id, a.polarity, a.flipped, a.flip_strength,
                   EXISTS (SELECT 1 FROM scene_reason r
                           WHERE r.answer_id=a.answer_id AND r.subject_type='scene') AS only_scene
            FROM scene_reason_answer a
            ORDER BY a.scene_id, a.occurred_at_ms, a.answer_id
            """
        ):
            if not row["only_scene"] and not row["flipped"]:
                continue
            positive = int(row["polarity"]) > 0
            # A strong flip ("Not for me" / "I'd really like this") is a thumb.
            if row["only_scene"] or row["flip_strength"] == "strong":
                signal = (
                    DEFAULT_CALIBRATION.thumb_up_value
                    if positive
                    else DEFAULT_CALIBRATION.thumb_down_value,
                    DEFAULT_CALIBRATION.explicit_feedback_confidence,
                    SCENE_ONLY_SIGNAL if row["only_scene"] else "scene_reason_flip",
                )
            else:
                flip = self.config.model.scene_reason_flip_value
                signal = (
                    flip if positive else -flip,
                    self.config.model.scene_reason_flip_confidence,
                    "scene_reason_flip",
                )
            signals[str(row["scene_id"])].append(signal)
        calibration = _rating_calibration(
            [
                (
                    rating100,
                    [item for item in signals[scene_id] if item[2] not in RATING_SIGNALS],
                )
                for scene_id, (_, rating100) in sorted(ratings.items())
            ],
            self.config.model.scene_rating_calibration_support,
        )
        for scene_id, (index, rating100) in ratings.items():
            signals[scene_id][index] = (
                _calibrated_rating(rating100, calibration),
                self.config.model.scene_rating_confidence,
                "scene_rating",
            )
        labels: dict[str, _SceneLabel] = {}
        self._training_overrides: dict[str, _SceneLabel | None] = {}
        for scene_id, scene_signals in signals.items():
            label = self._aggregate_label(scene_signals)
            if label is not None:
                labels[scene_id] = label
            if any(signal == SCENE_ONLY_SIGNAL for _, _, signal in scene_signals):
                self._training_overrides[scene_id] = self._aggregate_label(
                    [item for item in scene_signals if item[2] != SCENE_ONLY_SIGNAL]
                )
        return labels

    @staticmethod
    def _aggregate_label(scene_signals: list[tuple[float, float, str]]) -> _SceneLabel | None:
        evidence = sum(confidence for _, confidence, _ in scene_signals)
        if evidence <= 0:
            return None
        outcome = sum(value * confidence for value, confidence, _ in scene_signals) / evidence
        absolute_signals = scene_signals
        # float(): sum() over no absolute signals returns int 0, which the
        # fingerprint would serialize as "0" where the Go core writes "0.0".
        absolute_evidence = float(sum(confidence for _, confidence, _ in absolute_signals))
        absolute_outcome = (
            sum(value * confidence for value, confidence, _ in absolute_signals) / absolute_evidence
            if absolute_evidence > 0
            else 0.0
        )
        return _SceneLabel(
            _clamp(outcome),
            1 - math.exp(-evidence),
            evidence,
            tuple(signal for _, _, signal in scene_signals),
            _clamp(absolute_outcome),
            absolute_evidence,
        )

    def _metadata_wrong_scenes(self) -> set[str]:
        return {
            str(row[0])
            for row in self.connection.execute(
                """
                SELECT DISTINCT scene_id FROM feedback
                WHERE feedback_type='metadata_wrong' AND reversed_by_id IS NULL
                """
            )
        }

    def _training_labels(self, labels: dict[str, _SceneLabel]) -> dict[str, _SceneLabel]:
        """Labels features learn from: no scene marked "metadata is wrong", and
        a scene's "Just this scene" answers left out (see _scene_labels)."""
        metadata_wrong = self._metadata_wrong_scenes()
        overrides = getattr(self, "_training_overrides", {})
        result: dict[str, _SceneLabel] = {}
        for scene_id, label in labels.items():
            if scene_id in metadata_wrong:
                continue
            training = overrides.get(scene_id, label)
            if training is not None:
                result[scene_id] = training
        return result

    def _evidence_fingerprint(self, labels: dict[str, _SceneLabel]) -> str:
        payload = [
            (
                scene_id,
                label.outcome,
                label.confidence,
                label.effective_evidence,
                label.signal_types,
                label.absolute_outcome,
                label.absolute_evidence,
            )
            for scene_id, label in sorted(labels.items())
        ]
        feedback_state = [
            tuple(row)
            for row in self.connection.execute(
                """
                SELECT feedback_id, scene_id, feedback_type, value, occurred_at_ms,
                       reversed_by_id, payload_json
                FROM feedback ORDER BY feedback_id
                """
            )
        ]
        exclusions = [
            tuple(row)
            for row in self.connection.execute("SELECT * FROM exclusion ORDER BY exclusion_id")
        ]
        pruning = [
            tuple(row)
            for row in self.connection.execute("SELECT * FROM pruning_candidate ORDER BY scene_id")
        ]
        tag_preferences = [
            tuple(row)
            for row in self.connection.execute(
                """
                SELECT tag_id, preference_id, value, occurred_at_ms
                FROM direct_tag_preference ORDER BY tag_id
                """
            )
        ]
        # Why these? and external "What put you off?" reasons feed
        # _scene_reason_evidence, so a new answer must change the model_id or
        # the build would reuse the previous artifact.
        scene_reasons = [
            tuple(row)
            for row in self.connection.execute(
                f"""
                SELECT answer_id, subject_type, subject_id, polarity
                FROM ({REASON_ROWS})
                ORDER BY answer_id, subject_type, subject_id
                """
            )
        ]
        document: dict[str, object] = {
            "labels": payload,
            "feedback": feedback_state,
            "exclusions": exclusions,
            "pruning": pruning,
            "tag_preferences": tag_preferences,
            "scene_reasons": scene_reasons,
        }
        # Matchup answers feed _performer_priors; only present answers enter,
        # so a sidecar without any keeps its model_id.
        matchups = [
            tuple(row)
            for row in self.connection.execute(
                """
                SELECT matchup_id, left_performer_id, right_performer_id, outcome
                FROM performer_matchup ORDER BY matchup_id
                """
            )
        ]
        if matchups:
            document["performer_matchups"] = matchups
        # Studio matchup answers feed _studio_priors the same way.
        studio_matchups = [
            tuple(row)
            for row in self.connection.execute(
                """
                SELECT matchup_id, left_studio_id, right_studio_id, outcome
                FROM studio_matchup ORDER BY matchup_id
                """
            )
        ]
        if studio_matchups:
            document["studio_matchups"] = studio_matchups
        tag_matchups = self._tag_matchup_model_input()
        if tag_matchups is not None:
            document["tag_matchups"] = tag_matchups
        return hashlib.sha256(
            json.dumps(
                document,
                sort_keys=True,
                separators=(",", ":"),
            ).encode()
        ).hexdigest()

    def _sync_watermark(self) -> str | None:
        row = self.connection.execute(
            "SELECT max(watermark) FROM sync_cursor WHERE state='complete'"
        ).fetchone()
        return str(row[0]) if row and row[0] else None

    def _source_fingerprint(self) -> str:
        digest = hashlib.sha256()
        for label, statement in (
            (
                "source_play",
                """
                SELECT scene_id, max(played_at_ms) FROM source_play
                GROUP BY scene_id ORDER BY scene_id
                """,
            ),
            (
                "source_performer",
                f"""
                SELECT p.performer_id, p.favorite, {OWN_PERFORMER_RATING_SQL}
                FROM {OWN_PERFORMER_RATING_FROM} ORDER BY p.performer_id
                """,
            ),
            (
                "source_studio",
                "SELECT studio_id, favorite FROM source_studio ORDER BY studio_id",
            ),
            (
                "source_file",
                """
                SELECT scene_id, max(available) FROM source_file
                GROUP BY scene_id ORDER BY scene_id
                """,
            ),
            (
                "source_scene",
                "SELECT scene_id, created_at_ms, organized FROM source_scene ORDER BY scene_id",
            ),
        ):
            _fingerprint_table(self.connection, digest, label, statement)
        return digest.hexdigest()

    def _implicit_skip_events(self) -> list[_PairEvent]:
        """Implicit negatives from impressions (#146 Channel A): when a
        recommended scene is played or thumbed, the earlier-position cards in
        the same impression are treated as weak pairwise losers.

        The chosen card is the winner (+1); every earlier-position card is a
        loser (-1). Surprise uses the stored policy_score recorded at display
        time (surprise = max(0, loser_score - winner_score)), so a pick that
        contradicts the model's ordering is informative while a confirmation
        adds nothing. Confidence uses the implicit base, so implicit signal
        never outranks explicit feedback. Trigger is played or thumbed only — never a raw click.

        Pairs are virtual (build-time only): they are emitted here and fed to
        the affinity accumulator, never written to the feedback table.
        """
        metadata_wrong = self._metadata_wrong_scenes()
        # Positive actions linking a scene to the impression that surfaced it:
        # an observed playback of a Curator-recommended scene, or an explicit
        # thumb-up. A scene played or thumbed in the same impression twice is
        # collapsed to its earliest position (the first positive action).
        winners: dict[str, tuple[str, str]] = {}
        for row in self.connection.execute(
            f"""
            SELECT ps.scene_id, ps.impression_id FROM play_session ps
            WHERE ps.impression_id IS NOT NULL
              AND ps.provenance='direct_player' AND {OBSERVED_PLAYBACK_SQL}
            UNION
            SELECT f.scene_id, f.impression_id FROM feedback f
            WHERE f.impression_id IS NOT NULL
              AND f.feedback_type='thumb_up' AND f.reversed_by_id IS NULL
            """
        ):
            scene_id, impression_id = str(row["scene_id"]), str(row["impression_id"])
            if scene_id in metadata_wrong or scene_id in winners:
                continue
            winners[scene_id] = (scene_id, impression_id)
        events: list[_PairEvent] = []
        for winner_scene, impression_id in sorted(winners.values()):
            items = [
                (str(row["scene_id"]), int(row["position"]), float(row["policy_score"]))
                for row in self.connection.execute(
                    """
                    SELECT scene_id, position, policy_score FROM impression_item
                    WHERE impression_id=? ORDER BY position
                    """,
                    (impression_id,),
                )
            ]
            winner_position = None
            winner_score = 0.0
            for scene, position, score in items:
                if scene == winner_scene:
                    winner_position = position
                    winner_score = score
                    break
            if winner_position is None:
                continue
            for loser_scene, position, loser_score in items:
                if position >= winner_position or loser_scene == winner_scene:
                    continue
                surprise = max(0.0, loser_score - winner_score)
                confidence = min(
                    1.0,
                    self.config.model.implicit_skip_confidence
                    * (1.0 + self.config.model.implicit_skip_surprise_bonus * surprise)
                    * min(self.config.model.implicit_skip_ips_cap, 1.0),
                )
                events.append(_PairEvent(winner_scene, loser_scene, confidence))
        return events

    def _sibling_priors(
        self,
        scene_features: dict[str, tuple[StoredFeature, ...]],
        supports: dict[str, float],
        numerators: dict[str, float],
    ) -> dict[str, float]:
        """Per-tag prior means borrowed from the taxonomy.

        A tag's prior is the support-weighted mean of its *siblings'* unsmoothed
        affinities -- the other children of its parents, itself excluded. The
        parent's own affinity is deliberately not used: a scene usually carries
        both a tag and its parent, so a parent's affinity is partly learned from
        the very child being smoothed, and shrinking a value toward something
        derived from itself is not borrowing.

        Measured on a real library, this prior predicts a held-out tag's
        affinity materially better than zero does (about 15% of squared error,
        r = +0.33 over 333 tags with support), and shuffling the parent
        assignments destroys the effect (permutation p = 0.0025).

        Tags with no parent, and tags whose siblings carry no support, are
        absent from the result and keep the previous zero prior.
        """
        if self.config.model.affinity_sibling_prior <= 0:
            return {}
        feature_of_tag: dict[str, str] = {}
        for features in scene_features.values():
            for feature in features:
                tag_id = feature.metadata.get("tag_id") if feature.family == "content" else None
                if tag_id is not None:
                    feature_of_tag.setdefault(str(tag_id), feature.feature_id)
        if not feature_of_tag:
            return {}

        parents: dict[str, list[str]] = defaultdict(list)
        children: dict[str, list[str]] = defaultdict(list)
        for row in self.connection.execute(
            "SELECT tag_id, parent_tag_id FROM tag_parent ORDER BY tag_id, parent_tag_id"
        ):
            tag_id = str(row["tag_id"])
            parent_tag_id = str(row["parent_tag_id"])
            parents[tag_id].append(parent_tag_id)
            children[parent_tag_id].append(tag_id)

        priors: dict[str, float] = {}
        for tag_id in sorted(parents):
            feature_id = feature_of_tag.get(tag_id)
            if feature_id is None:
                continue
            siblings = {
                sibling
                for parent_tag_id in parents[tag_id]
                for sibling in children[parent_tag_id]
                if sibling != tag_id
            }
            weight = 0.0
            total = 0.0
            # sorted(): these feed floating-point sums that must stay
            # byte-identical run to run and against the Go mirror.
            for sibling in sorted(siblings):
                sibling_feature = feature_of_tag.get(sibling)
                if sibling_feature is None:
                    continue
                support = supports.get(sibling_feature, 0.0)
                if support <= 0:
                    continue
                affinity = numerators[sibling_feature] / (
                    self.config.model.affinity_prior + support
                )
                total += affinity * support
                weight += support
            if weight > 0:
                priors[feature_id] = total / weight
        return priors

    def _affinities(
        self,
        scene_features: dict[str, tuple[StoredFeature, ...]],
        labels: dict[str, _SceneLabel],
        absolute_label_mean: float,
    ) -> dict[str, _Affinity]:
        accumulators: dict[str, list[tuple[str, float, float]]] = defaultdict(list)
        credit = self._co_star_credit()
        for scene_id, label in labels.items():
            # Absolute channel only: pairwise evidence is accumulated as
            # matched pairs below, where shared features cancel by construction.
            if label.absolute_evidence <= 0:
                continue
            absolute_confidence = 1 - math.exp(-label.absolute_evidence)
            for feature in scene_features.get(scene_id, ()):
                outcome = (label.absolute_outcome - absolute_label_mean) * math.copysign(
                    1, feature.value
                )
                weight = (
                    absolute_confidence
                    * feature.confidence
                    * abs(feature.value)
                    * _credit_of(credit, scene_id, feature, outcome)
                )
                accumulators[feature.feature_id].append((scene_id, weight, outcome))
        # Pairwise comparisons: matched winner/loser, so a feature both scenes
        # share is skipped entirely (no numerator or support contribution) —
        # only what differed between the two scenes carries information. No
        # label_mean subtraction: the comparison already isolates the signal.
        for event in self._implicit_skip_events():
            winner_features = {f.feature_id: f for f in scene_features.get(event.winner_scene, ())}
            loser_features = {f.feature_id: f for f in scene_features.get(event.loser_scene, ())}
            # sorted(): set difference has no defined order, and this feeds
            # floating-point sums that must stay byte-identical run to run.
            for feature_id in sorted(winner_features.keys() - loser_features.keys()):
                feature = winner_features[feature_id]
                weight = (
                    event.confidence
                    * feature.confidence
                    * abs(feature.value)
                    * _credit_of(
                        credit, event.winner_scene, feature, math.copysign(1, feature.value)
                    )
                )
                accumulators[feature_id].append(
                    (event.winner_scene, weight, math.copysign(1, feature.value))
                )
            for feature_id in sorted(loser_features.keys() - winner_features.keys()):
                feature = loser_features[feature_id]
                weight = (
                    event.confidence
                    * feature.confidence
                    * abs(feature.value)
                    * _credit_of(
                        credit, event.loser_scene, feature, -math.copysign(1, feature.value)
                    )
                )
                accumulators[feature_id].append(
                    (event.loser_scene, weight, -math.copysign(1, feature.value))
                )
        scene_context = self._scene_contexts()
        supports = {
            feature_id: sum(weight for _, weight, _ in values)
            for feature_id, values in accumulators.items()
        }
        numerators = {
            feature_id: sum(weight * outcome for _, weight, outcome in values)
            for feature_id, values in accumulators.items()
        }
        sibling_priors = self._sibling_priors(scene_features, supports, numerators)
        lift = self._watch_lift(scene_features, credit)
        for feature_id, (reason_support, reason_numerator) in self._scene_reason_evidence(
            scene_features
        ).items():
            lift_support, lift_numerator = lift.get(feature_id, (0.0, 0.0))
            lift[feature_id] = (lift_support + reason_support, lift_numerator + reason_numerator)
        result: dict[str, _Affinity] = {}
        for feature_id, values in accumulators.items():
            lift_support, lift_numerator = lift.get(feature_id, (0.0, 0.0))
            support = supports[feature_id] + lift_support
            numerator = numerators[feature_id] + lift_numerator
            # Shrink toward what the tag's siblings say rather than toward zero,
            # so a thin tag inherits its category's evidence instead of "no
            # opinion". The prior is scaled by affinity_sibling_prior and enters
            # as pseudo-observations at the sibling mean; a tag with no parent,
            # or none whose siblings carry support, gets 0.0 here and reduces
            # exactly to the previous expression.
            prior_mean = sibling_priors.get(feature_id, 0.0)
            prior_pseudo = (
                self.config.model.affinity_prior
                * self.config.model.affinity_sibling_prior
                * prior_mean
            )
            affinity = (numerator + prior_pseudo) / (self.config.model.affinity_prior + support)
            studios = {
                scene_context[scene_id][0]
                for scene_id, _, _ in values
                if scene_context.get(scene_id, (None, ()))[0]
            }
            performers = {
                performer
                for scene_id, _, _ in values
                for performer in scene_context.get(scene_id, (None, ()))[1]
            }
            result[feature_id] = _Affinity(
                feature_id,
                _clamp(affinity),
                1 - math.exp(-support / self.config.model.affinity_confidence_scale),
                support,
                len({scene_id for scene_id, _, _ in values}),
                {"studios": len(studios), "performers": len(performers)},
            )
        # Tags never on a labelled scene can still be avoided (or chosen) when
        # browsing; watch lift alone speaks for them.
        for feature_id in sorted(lift.keys() - accumulators.keys()):
            lift_support, lift_numerator = lift[feature_id]
            result[feature_id] = _Affinity(
                feature_id,
                _clamp(lift_numerator / (self.config.model.affinity_prior + lift_support)),
                1 - math.exp(-lift_support / self.config.model.affinity_confidence_scale),
                lift_support,
                0,
                {"studios": 0, "performers": 0},
            )
        tag_features = {
            str(feature.metadata["tag_id"]): feature.feature_id
            for features in scene_features.values()
            for feature in features
            if feature.family in ("content", "trait") and feature.metadata.get("tag_id")
        }
        groups = read_tag_groups(self.connection)
        # Answers on a group's members count once, as their mean.
        declared: dict[str, tuple[float, int]] = {}
        for row in self.connection.execute(
            "SELECT tag_id, value FROM direct_tag_preference ORDER BY tag_id"
        ):
            direct_feature_id = tag_features.get(groups.of(str(row["tag_id"])))
            if direct_feature_id is None:
                continue
            total, count = declared.get(direct_feature_id, (0.0, 0))
            declared[direct_feature_id] = (total + float(row["value"]), count + 1)
        for direct_feature_id in sorted(declared):
            total, count = declared[direct_feature_id]
            learned = result.get(
                direct_feature_id,
                _Affinity(direct_feature_id, 0.0, 0.0, 0.0, 0, {}),
            )
            direct_support = 8.0
            direct_value = total / count
            result[direct_feature_id] = _Affinity(
                direct_feature_id,
                _clamp(
                    (learned.affinity * learned.support + direct_value * direct_support)
                    / (learned.support + direct_support)
                ),
                max(learned.confidence, 0.9),
                learned.support + direct_support,
                learned.scene_count,
                {
                    **learned.contexts,
                    "declared_preference": direct_value,
                    "learned_affinity": learned.affinity,
                    "learned_confidence": learned.confidence,
                },
            )
        self._inherit_tag_preferences(groups, tag_features, result)
        self._apply_tag_matchups(groups, tag_features, result)
        return result

    def _tag_matchup_meta(self) -> dict[str, str]:
        return {
            str(row[0]): str(row[1])
            for row in self.connection.execute(
                "SELECT key, value FROM application_meta WHERE key IN (?, ?)",
                (TAG_MATCHUP_LINE_KEY, TAG_MATCHUP_SKIP_KEY),
            )
        }

    def _apply_tag_matchups(
        self, groups: TagGroups, tag_features: dict[str, str], result: dict[str, _Affinity]
    ) -> None:
        """Tag matchups move scores only through what the user marked.

        Below the "not for me" line a tag goes down toward its ladder place
        under the line, pushed a further TAG_MATCHUP_NOT_FOR_ME, as far as
        the picks are sure it is below; never up. Above the line the order
        stays viewing's. A "doesn't matter" tag keeps TAG_MATCHUP_SKIP_KEEP
        of its value. Tags count as their Same tags group. Mirrors Go
        applyTagMatchups.
        """
        try:
            rows = self.connection.execute(
                "SELECT left_tag_id, right_tag_id, outcome FROM tag_matchup ORDER BY matchup_id"
            ).fetchall()
        except sqlite3.OperationalError as error:
            if "no such table" in str(error):
                return
            raise
        meta = self._tag_matchup_meta()
        skipped: set[str] = set()
        if TAG_MATCHUP_SKIP_KEY in meta:
            try:
                raw = json.loads(meta[TAG_MATCHUP_SKIP_KEY])
            except ValueError:
                raw = []
            if isinstance(raw, list):
                skipped = {groups.of(str(tag)) for tag in raw if isinstance(tag, str)}
        scores = {"left": 1.0, "right": 0.0, "tie": 0.5}
        answers: list[tuple[str, str, float]] = []
        for row in rows:
            left, right = groups.of(str(row[0])), groups.of(str(row[1]))
            if left == right or left in skipped or right in skipped:
                continue
            answers.append((left, right, scores.get(str(row[2]), 0.0)))
        line = groups.of(meta[TAG_MATCHUP_LINE_KEY]) if TAG_MATCHUP_LINE_KEY in meta else ""

        def affinity(tag: str) -> float:
            found = result.get(tag_features.get(tag, ""))
            return found.affinity if found is not None else 0.0

        if line and line not in skipped:
            ladder = {tag for answer in answers for tag in answer[:2]} | {line}
            anchor = {tag: affinity(tag) for tag in ladder}
            offsets, spread = _tag_matchup_fit(answers, anchor)
            place = {tag: anchor[tag] + offsets.get(tag, 0.0) for tag in anchor}
            zero = _tag_matchup_line_zero(place, line)
            sure = _tag_matchup_below(place, spread, line)
            for tag in sorted(sure):
                feature_id = tag_features.get(tag, "")
                current = result.get(feature_id)
                if current is None or sure[tag] == 0:
                    continue
                full = min(current.affinity, place[tag] - zero - TAG_MATCHUP_NOT_FOR_ME)
                result[feature_id] = replace(
                    current,
                    affinity=_clamp(current.affinity + sure[tag] * (full - current.affinity)),
                )
        for tag in sorted(skipped):
            feature_id = tag_features.get(tag, "")
            current = result.get(feature_id)
            if current is None:
                continue
            result[feature_id] = replace(
                current, affinity=_clamp(TAG_MATCHUP_SKIP_KEEP * current.affinity)
            )

    def _watch_lift(
        self,
        scene_features: dict[str, tuple[StoredFeature, ...]],
        credit: dict[str, dict[str, tuple[float, float]]] | None = None,
    ) -> dict[str, tuple[float, float]]:
        """Pseudo-evidence from what is chosen for watching, per tag, performer, and studio.

        Outcome labels only say how a watched scene went; nearly every chosen
        scene goes fine, so they cannot see the choice itself. Lift compares a
        tag's share of watched scenes with its share of the library:
        lift = log(((watched_with + k * base) / (watched + k)) / base). It enters
        as watch_lift_support * r pseudo-observations at tanh(lift), where
        r = m / (m + k) and m = max(watched_with, expected watched_with), so a
        tag needs either real watches or a real expectation of them to count.
        Performers and studios get the same lift at entity_watch_lift_support.
        Returns {feature_id: (support, numerator)}; empty when disabled.
        """
        weights = {
            family: weight
            for family, weight in (
                ("content", self.config.model.watch_lift_support),
                ("trait", self.config.model.watch_lift_support),
                ("performer_identity", self.config.model.entity_watch_lift_support),
                ("studio", self.config.model.entity_watch_lift_support),
            )
            if weight > 0
        }
        if not weights:
            return {}
        k = WATCH_LIFT_SHRINK
        watched = {
            str(row[0])
            for row in self.connection.execute("SELECT DISTINCT scene_id FROM source_play")
        } & scene_features.keys()
        if not watched:
            return {}
        library: dict[str, int] = defaultdict(int)
        chosen: dict[str, float] = defaultdict(float)
        family_of: dict[str, str] = {}
        for scene_id in sorted(scene_features):
            by_id: dict[str, StoredFeature] = {}
            for feature in scene_features[scene_id]:
                if feature.family in weights:
                    family_of[feature.feature_id] = feature.family
                    by_id.setdefault(feature.feature_id, feature)
            for feature_id in sorted(by_id):
                library[feature_id] += 1
                if scene_id in watched:
                    chosen[feature_id] += _credit_of(credit or {}, scene_id, by_id[feature_id], 1.0)
        total, watched_count = len(scene_features), len(watched)
        terms: dict[str, tuple[float, float]] = {}
        for feature_id in sorted(library):
            base = library[feature_id] / total
            with_tag = chosen.get(feature_id, 0.0)
            lift = math.log(((with_tag + k * base) / (watched_count + k)) / base)
            mass = max(float(with_tag), watched_count * base)
            pseudo = weights[family_of[feature_id]] * mass / (mass + k)
            terms[feature_id] = (pseudo, pseudo * math.tanh(lift))
        return terms

    def _scene_reason_evidence(
        self, scene_features: dict[str, tuple[StoredFeature, ...]]
    ) -> dict[str, tuple[float, float]]:
        """Pseudo-evidence from Why these? and external "What put you off?"
        answers, per tag, performer, or studio.

        Each tapped subject adds scene_reason_support pseudo-observations at the
        answer's polarity to its feature; a missing tag counts as that tag. The
        scene itself ("Just this scene") and subjects without a feature carry
        nothing. Returns {feature_id: (support, numerator)}; empty when disabled.
        """
        weight = self.config.model.scene_reason_support
        if weight <= 0:
            return {}
        groups = read_tag_groups(self.connection)
        subjects: dict[tuple[str, str], str] = {}
        for features in scene_features.values():
            for feature in features:
                if feature.family in ("content", "trait") and feature.metadata.get("tag_id"):
                    subjects[("tag", str(feature.metadata["tag_id"]))] = feature.feature_id
                elif feature.family == "performer_identity":
                    subjects[("performer", feature.name.removeprefix("performer:"))] = (
                        feature.feature_id
                    )
                elif feature.family == "studio":
                    subjects[("studio", feature.name.removeprefix("studio:"))] = feature.feature_id
        terms: dict[str, tuple[float, float]] = {}
        for row in self.connection.execute(
            f"""
            SELECT subject_type, subject_id, polarity FROM ({REASON_ROWS})
            ORDER BY occurred_at_ms, answer_id, subject_type, subject_id
            """
        ):
            kind = "tag" if row["subject_type"] == "missing_tag" else str(row["subject_type"])
            subject_id = str(row["subject_id"])
            if kind == "tag":
                subject_id = groups.of(subject_id)
            feature_id = subjects.get((kind, subject_id))
            if feature_id is None:
                continue
            support, numerator = terms.get(feature_id, (0.0, 0.0))
            terms[feature_id] = (support + weight, numerator + weight * int(row["polarity"]))
        return terms

    def _inherit_tag_preferences(
        self, groups: TagGroups, tag_features: dict[str, str], result: dict[str, _Affinity]
    ) -> None:
        """Blend the nearest answered ancestors' mean answer into unanswered tags.

        Half a direct answer's support: a replay on real answers found a
        parent's answer predicts a child's far better than learned history.
        Never answers do not propagate here. Group members answer, and
        inherit, as their group's canonical tag; several answers in one group
        count as their mean.
        """
        sums: dict[str, tuple[float, int]] = {}
        answered: set[str] = set()
        for row in self.connection.execute(
            "SELECT tag_id, value, blocked FROM direct_tag_preference ORDER BY tag_id"
        ):
            tag_id = groups.of(str(row["tag_id"]))
            answered.add(tag_id)
            if not row["blocked"]:
                total, count = sums.get(tag_id, (0.0, 0))
                sums[tag_id] = (total + float(row["value"]), count + 1)
        if not sums:
            return
        answers = {tag_id: total / count for tag_id, (total, count) in sums.items()}
        parents: dict[str, list[str]] = defaultdict(list)
        for row in self.connection.execute(
            "SELECT tag_id, parent_tag_id FROM tag_parent ORDER BY tag_id, parent_tag_id"
        ):
            child = groups.of(str(row["tag_id"]))
            parent = groups.of(str(row["parent_tag_id"]))
            if child != parent and parent not in parents[child]:
                parents[child].append(parent)
        for tag_id in sorted(tag_features):
            if tag_id in answered or not parents.get(tag_id):
                continue
            seen = {tag_id}
            frontier = list(parents[tag_id])
            sources: list[str] = []
            while frontier and not sources:
                following: list[str] = []
                for parent_tag_id in frontier:
                    if parent_tag_id in seen:
                        continue
                    seen.add(parent_tag_id)
                    if parent_tag_id in answers:
                        sources.append(parent_tag_id)
                    following.extend(parents.get(parent_tag_id, ()))
                frontier = following
            if not sources:
                continue
            sources.sort()
            inherited = sum(answers[source] for source in sources) / len(sources)
            feature_id = tag_features[tag_id]
            learned = result.get(feature_id, _Affinity(feature_id, 0.0, 0.0, 0.0, 0, {}))
            result[feature_id] = _Affinity(
                feature_id,
                _clamp(
                    (learned.affinity * learned.support + inherited * INHERITED_SUPPORT)
                    / (learned.support + INHERITED_SUPPORT)
                ),
                max(learned.confidence, 0.6),
                learned.support + INHERITED_SUPPORT,
                learned.scene_count,
                {
                    **learned.contexts,
                    "inherited_preference": inherited,
                    "inherited_from": sources,
                    "learned_affinity": learned.affinity,
                    "learned_confidence": learned.confidence,
                },
            )

    @staticmethod
    def _label_mean(labels: dict[str, _SceneLabel]) -> float:
        support = sum(label.confidence for label in labels.values())
        if support <= 0:
            return 0.0
        return sum(label.outcome * label.confidence for label in labels.values()) / support

    @staticmethod
    def _absolute_label_mean(labels: dict[str, _SceneLabel]) -> float:
        """The population baseline for _affinities' general per-scene loop.

        Scoped to the absolute channel, matching that loop's own scope.
        """
        weighted = [
            (1 - math.exp(-label.absolute_evidence), label.absolute_outcome)
            for label in labels.values()
            if label.absolute_evidence > 0
        ]
        support = sum(confidence for confidence, _ in weighted)
        if support <= 0:
            return 0.0
        return sum(confidence * outcome for confidence, outcome in weighted) / support

    def _scene_contexts(self) -> dict[str, tuple[str | None, tuple[str, ...]]]:
        contexts: dict[str, tuple[str | None, list[str]]] = {}
        for row in self.connection.execute(
            "SELECT scene_id, studio_id FROM source_scene ORDER BY scene_id"
        ):
            contexts[str(row["scene_id"])] = (
                str(row["studio_id"]) if row["studio_id"] else None,
                [],
            )
        for row in self.connection.execute(
            "SELECT scene_id, performer_id FROM scene_performer ORDER BY scene_id, performer_id"
        ):
            context = contexts[str(row["scene_id"])]
            context[1].append(str(row["performer_id"]))
        return {key: (value[0], tuple(value[1])) for key, value in contexts.items()}

    def _scores(
        self,
        feature_version: str,
        scene_features: dict[str, tuple[StoredFeature, ...]],
        affinities: dict[str, _Affinity],
        labels: dict[str, _SceneLabel],
        training_labels: dict[str, _SceneLabel],
        label_mean: float,
        reference_at_ms: int,
        timings: dict[str, int],
    ) -> tuple[tuple[_Score, ...], dict[str, dict[str, object]]]:
        with span("python", "model.score_vectors"):
            vectors = FeatureStore(self.connection).scene_content_vectors(feature_version)
        all_scene_ids = [
            str(row[0])
            for row in self.connection.execute(
                "SELECT scene_id FROM source_scene ORDER BY scene_id"
            )
        ]
        similarity_started = time.perf_counter()
        with span("python", "model.score_neighbors"):
            preference_vectors, discriminative_tag_count = self._preference_content_vectors(
                vectors, scene_features, affinities
            )
            progress_total = len(preference_vectors) + len(all_scene_ids)
            neighbors = self._content_neighbors(
                feature_version, affinities, training_labels, label_mean, progress_total
            )
        with span("python", "model.score_performer_similarity"):
            performer_similarity_scores = self._performer_similarity_scores(
                feature_version, scene_features, affinities
            )
        timings["similarity"] = round((time.perf_counter() - similarity_started) * 1000)
        baseline_support = sum(label.confidence for label in training_labels.values())
        baseline = (
            label_mean * baseline_support / (self.config.model.affinity_prior + baseline_support)
        )
        baseline = _soft_bound(baseline, self.config.model.baseline_bound)
        last_played = {
            str(row["scene_id"]): int(row["last_played"])
            for row in self.connection.execute(
                """
                SELECT scene_id, max(played_at_ms) AS last_played
                FROM source_play GROUP BY scene_id
                """
            )
        }
        recent_context = self._recent_context(reference_at_ms, vectors)
        eligibility = self._eligibility(reference_at_ms)
        performer_priors = self._performer_priors(
            {
                performer: value
                for performer, (value, _) in self._identity_affinity(
                    scene_features, affinities
                ).items()
            }
        )
        studio_priors = self._studio_priors(
            {
                feature.name.removeprefix("studio:"): affinities[feature.feature_id].affinity
                * affinities[feature.feature_id].confidence
                for features in scene_features.values()
                for feature in features
                if feature.family == "studio" and feature.feature_id in affinities
            }
        )
        studio_names = {
            str(row["studio_id"]): str(row["name"] or "")
            for row in self.connection.execute("SELECT studio_id, name FROM source_studio")
        }
        scores: list[_Score] = []
        profiles = FeatureStore(self.connection).performer_profiles(feature_version)
        total_scenes = len(all_scene_ids)
        for scene_index, scene_id in enumerate(all_scene_ids, 1):
            features = scene_features.get(scene_id, ())
            components: dict[str, object] = {
                "baseline": {
                    "raw": baseline,
                    "value": baseline,
                    "training_outcome_mean": label_mean,
                    "effective_support": baseline_support,
                }
            }
            family_confidences: dict[str, float] = {}
            for family, bound in (
                ("content", self.config.model.content_bound),
                ("structure", self.config.model.structure_bound),
            ):
                contributions = []
                for feature in features:
                    # Answered performer traits score with the content tags.
                    if feature.family != family and not (
                        family == "content" and feature.family == "trait"
                    ):
                        continue
                    affinity = affinities.get(feature.feature_id)
                    if affinity is None:
                        continue
                    value = feature.value * affinity.affinity * affinity.confidence
                    contributions.append(
                        {
                            "feature_id": feature.feature_id,
                            "name": feature.name,
                            "value": value,
                            "affinity": affinity.affinity,
                            "confidence": affinity.confidence,
                            "effective_support": affinity.support,
                            "metadata": feature.metadata,
                            "affinity_metadata": affinity.contexts,
                        }
                    )
                raw = sum(_number(item["value"]) for item in contributions)
                contribution_mass = sum(abs(_number(item["value"])) for item in contributions)
                evidence_confidence = (
                    sum(
                        abs(_number(item["value"])) * _number(item["confidence"])
                        for item in contributions
                    )
                    / contribution_mass
                    if contribution_mass
                    else 0.0
                )
                family_confidences[family] = evidence_confidence
                family_payload: dict[str, object] = {
                    "raw": raw,
                    "value": _soft_bound(raw, bound),
                    "evidence_confidence": evidence_confidence,
                    "top": sorted(
                        contributions,
                        key=lambda item: (-abs(_number(item["value"])), str(item["name"])),
                    )[:5],
                }
                if family == "content":
                    family_payload["stretch_candidates"] = _confirmed_tag_candidates(contributions)
                components[family] = family_payload
            performer_items = [
                feature for feature in features if feature.family == "performer_identity"
            ]
            identity_values = []
            similarity_values = []
            for feature in performer_items:
                performer_id = feature.name.removeprefix("performer:")
                affinity = affinities.get(feature.feature_id)
                learned = affinity.affinity * affinity.confidence if affinity else 0.0
                prior = performer_priors.get(performer_id, _Prior(0.0, 0.0))
                identity_values.append(
                    {
                        "performer_id": performer_id,
                        "value": learned + prior.value,
                        "learned": learned,
                        "prior": prior.value,
                        "confidence": max(
                            affinity.confidence if affinity else 0.0,
                            prior.confidence,
                        ),
                    }
                )
                similarity = performer_similarity_scores.get(
                    performer_id, {"value": 0.0, "confidence": 0.0, "matches": []}
                )
                identity_confidence = max(
                    affinity.confidence if affinity else 0.0,
                    prior.confidence,
                )
                novelty_weight = max(
                    self.config.model.performer_similarity_novelty_floor,
                    1 - identity_confidence,
                )
                similarity_values.append(
                    {
                        "performer_id": performer_id,
                        **similarity,
                        "raw_value": _number(similarity.get("value")),
                        "value": _number(similarity.get("value"))
                        * _number(similarity.get("confidence"))
                        * novelty_weight,
                        "confidence": _number(similarity.get("confidence")) * novelty_weight,
                        "identity_confidence": identity_confidence,
                        "novelty_weight": novelty_weight,
                    }
                )
            identity_raw = self._asymmetric([_number(item["value"]) for item in identity_values])
            similarity_raw = self._asymmetric(
                [_number(item["value"]) for item in similarity_values]
            )
            identity_confidence = max(
                (_number(item.get("confidence")) for item in identity_values), default=0.0
            )
            similarity_confidence = max(
                (_number(item.get("confidence")) for item in similarity_values), default=0.0
            )
            family_confidences["performer_identity"] = identity_confidence
            family_confidences["performer_similarity"] = similarity_confidence
            components["performer_identity"] = {
                "raw": identity_raw,
                "value": _soft_bound(identity_raw, self.config.model.performer_identity_bound),
                "performers": identity_values,
                "evidence_confidence": identity_confidence,
            }
            components["performer_similarity"] = {
                "raw": similarity_raw,
                "value": _soft_bound(similarity_raw, self.config.model.performer_similarity_bound),
                "performers": similarity_values,
                "evidence_confidence": similarity_confidence,
            }
            studio_features = [feature for feature in features if feature.family == "studio"]
            studio_items = []
            stretch_studio_candidates: list[dict[str, object]] = []
            for feature in studio_features:
                studio_id = feature.name.removeprefix("studio:")
                affinity = affinities.get(feature.feature_id)
                learned = affinity.affinity * affinity.confidence if affinity else 0.0
                prior = studio_priors.get(studio_id, _Prior(0.0, 0.0))
                studio_items.append(
                    {
                        "studio_id": studio_id,
                        "value": learned + prior.value,
                        "learned": learned,
                        "prior": prior.value,
                        "confidence": max(
                            affinity.confidence if affinity else 0.0,
                            prior.confidence,
                        ),
                    }
                )
                # A studio only qualifies as a Stretch dimension when the model has an
                # actual feature_affinity row for it — without that, "learned" is 0.0
                # for every studio the model has no opinion on and they would all tie
                # at maximum challenge distance. See docs/workpackage-lane-redesign.md
                # defect 8.
                if affinity is not None:
                    stretch_studio_candidates.append(
                        {
                            "feature_id": feature.feature_id,
                            "name": studio_names.get(studio_id) or feature.name,
                            "facet_type": "studio",
                            "value": learned,
                            "affinity": affinity.affinity,
                            "confidence": affinity.confidence,
                            "effective_support": affinity.support,
                        }
                    )
            studio_raw = sum(_number(item["value"]) for item in studio_items)
            studio_confidence = max(
                (_number(item.get("confidence")) for item in studio_items), default=0.0
            )
            family_confidences["studio"] = studio_confidence
            components["studio"] = {
                "raw": studio_raw,
                "value": _soft_bound(studio_raw, self.config.model.studio_bound),
                "studios": studio_items,
                "evidence_confidence": studio_confidence,
                "stretch_candidates": stretch_studio_candidates,
            }
            neighbor_data = neighbors.get(
                scene_id,
                _NeighborEvidence(0.0, label_mean, 0.0, 0.0, 0.0, ()),
            )
            family_confidences["content_neighbor"] = neighbor_data.confidence
            components["content_neighbor"] = {
                "raw": neighbor_data.value,
                "value": _soft_bound(neighbor_data.value, self.config.model.neighbor_bound),
                "outcome_mean": neighbor_data.outcome_mean,
                "training_outcome_mean": label_mean,
                "lift": neighbor_data.lift,
                "evidence_confidence": neighbor_data.confidence,
                "total_weight": neighbor_data.total_weight,
                "vector_mode": "preference_discriminative",
                "discriminative_tag_count": discriminative_tag_count,
            }
            component_total = sum(
                float(value["value"])
                for value in components.values()
                if isinstance(value, dict) and "value" in value
            )
            general = _soft_bound(component_total, 1.0)
            direct = labels.get(scene_id, _SceneLabel(0.0, 0.0, 0.0, ()))
            exact_confidence = direct_confidence(direct.absolute_evidence, config=self.config.model)
            appeal = blend_appeal(general, direct.absolute_outcome, exact_confidence)
            last = last_played.get(scene_id)
            recovery = self._recovery(last, reference_at_ms)
            cooldown = max(0.0, appeal) * (1 - recovery)
            satiation = self._satiation(scene_id, appeal, recent_context)
            not_now = self._not_now_penalty(scene_id, reference_at_ms, recent_context)
            current_fit = _clamp(appeal - cooldown - satiation - not_now)
            content_count = len(vectors.get(scene_id, {}))
            performer_profile_count = sum(
                str(item.get("performer_id")) in profiles for item in identity_values
            )
            metadata_confidence = 1 - math.exp(
                -(content_count + performer_profile_count + len(studio_items)) / 5
            )
            active_evidence: list[tuple[float, float]] = []
            for family, family_confidence in family_confidences.items():
                component = components.get(family)
                if not isinstance(component, dict) or family_confidence <= 0:
                    continue
                component_value = abs(_number(component.get("value")))
                if component_value >= 0.005:
                    active_evidence.append((component_value, family_confidence))
            evidence_mass = sum(value for value, _ in active_evidence)
            evidence_confidence = (
                sum(value * confidence for value, confidence in active_evidence) / evidence_mass
                if evidence_mass
                else 0.0
            )
            breadth = 1 - math.exp(-len(active_evidence) / 2)
            prediction_confidence = evidence_confidence * (0.65 + 0.35 * breadth)
            confidence = _clamp(
                exact_confidence + (1 - exact_confidence) * prediction_confidence,
                0,
                1,
            )
            components["direct"] = {
                "value": direct.absolute_outcome,
                "confidence": exact_confidence,
                "effective_evidence": direct.absolute_evidence,
                "signals": list(direct.signal_types),
                "residual": _clamp(direct.absolute_outcome - general, -2, 2),
                "learning_outcome": direct.outcome,
                "learning_evidence": direct.effective_evidence,
            }
            components["fit"] = {
                "cooldown": -cooldown,
                "satiation": -satiation,
                "not_now": -not_now,
                "recovery": recovery,
            }
            scores.append(
                _Score(
                    scene_id,
                    general,
                    direct.absolute_outcome,
                    exact_confidence,
                    appeal,
                    current_fit,
                    confidence,
                    metadata_confidence,
                    recovery,
                    components,
                    neighbor_data.neighbors,
                    eligibility.get(scene_id, {"eligible": False, "reasons": ["missing"]}),
                )
            )
            progress_index = len(preference_vectors) + scene_index
            if self.progress and (scene_index == total_scenes or scene_index % 250 == 0):
                self._report(0.35 + 0.40 * progress_index / max(1, progress_total))
        return tuple(scores), performer_similarity_scores

    def _preference_content_vectors(
        self,
        vectors: dict[str, dict[str, float]],
        scene_features: dict[str, tuple[StoredFeature, ...]],
        affinities: dict[str, _Affinity],
    ) -> tuple[dict[str, dict[str, float]], int]:
        strengths: dict[str, float] = {}
        for features in scene_features.values():
            for feature in features:
                if feature.family != "content" or feature.name in strengths:
                    continue
                affinity = affinities.get(feature.feature_id)
                learned_affinity = (
                    _number(affinity.contexts.get("learned_affinity", affinity.affinity))
                    if affinity
                    else 0.0
                )
                learned_confidence = (
                    _number(affinity.contexts.get("learned_confidence", affinity.confidence))
                    if affinity
                    else 0.0
                )
                strengths[feature.name] = max(0.0, learned_affinity) * learned_confidence
        maximum = max(strengths.values(), default=0.0)
        generic = self.config.model.neighbor_generic_weight
        weighted: dict[str, dict[str, float]] = {}
        for scene_id, vector in vectors.items():
            values: dict[str, float] = {}
            for name, value in vector.items():
                multiplier = (
                    generic + (1 - generic) * strengths.get(name, 0.0) / maximum
                    if maximum > 0
                    else 1.0
                )
                if multiplier > 1e-9:
                    values[name] = value * multiplier
            norm = math.sqrt(sum(value * value for value in values.values())) or 1.0
            weighted[scene_id] = {name: value / norm for name, value in values.items()}
        return weighted, sum(strength > 0 for strength in strengths.values())

    @staticmethod
    def _neighbor_evidence(
        scene_id: str,
        selected: list[tuple[str, float, float, float]],
        label_mean: float,
        confidence_scale: float,
    ) -> _NeighborEvidence:
        """Derive evidence fields from the selected neighbor tuples.

        Shared by the compiled-core and oracle paths so the post-selection math
        stays identical by construction.
        """
        denominator = sum(item[2] for item in selected)
        outcome_mean = (
            sum(item[2] * item[3] for item in selected) / denominator if denominator else 0.0
        )
        lift = outcome_mean - label_mean if denominator else 0.0
        confidence = 1 - math.exp(-denominator / confidence_scale) if denominator else 0.0
        return _NeighborEvidence(
            lift * confidence,
            outcome_mean,
            lift,
            confidence,
            denominator,
            tuple(
                {
                    "scene_id": item[0],
                    "similarity": item[1],
                    "weight": item[2],
                    "outcome": item[3],
                }
                for item in selected[:5]
            ),
        )

    def _feature_artifact_path(self, feature_version: str) -> Path:
        row = self.connection.execute(
            """
            SELECT artifact_basename FROM feature_build
            WHERE feature_version=? AND validation_status='valid'
            """,
            (feature_version,),
        ).fetchone()
        if row is None or not row[0]:
            raise RuntimeError(f"feature artifact missing for {feature_version}")
        return artifact_path(database_path(self.connection), str(row[0]))

    def _content_neighbors(
        self,
        feature_version: str,
        affinities: dict[str, _Affinity],
        labels: dict[str, _SceneLabel],
        label_mean: float,
        progress_total: int,
    ) -> dict[str, _NeighborEvidence]:
        """Content-neighbor evidence via the compiled core.

        The binary reads the content feature rows from the feature artifact and
        derives the preference vectors itself, so this path takes the same
        inputs the numpy path derives from (affinities, labels, config) instead
        of the already-weighted vectors.
        """
        affinity_payload: dict[str, object] = {}
        for feature_id, affinity in affinities.items():
            entry: dict[str, object] = {
                "affinity": affinity.affinity,
                "confidence": affinity.confidence,
            }
            for key in ("learned_affinity", "learned_confidence"):
                if key in affinity.contexts:
                    entry[key] = _number(affinity.contexts[key])
            affinity_payload[feature_id] = entry
        payload: dict[str, object] = {
            "db": str(self._feature_artifact_path(feature_version)),
            "feature_version": feature_version,
            "labels": {
                scene_id: [label.outcome, label.confidence] for scene_id, label in labels.items()
            },
            "label_mean": label_mean,
            "affinities": affinity_payload,
            "config": {
                "min_similarity": self.config.model.minimum_neighbor_similarity,
                "neighbor_count": self.config.model.neighbor_count,
                "confidence_scale": self.config.model.neighbor_confidence_scale,
                "generic_weight": self.config.model.neighbor_generic_weight,
            },
            "progress_total": progress_total,
        }
        response = core.run_core(
            "content-neighbors",
            payload,
            progress=(
                (lambda fraction: self._report(0.35 + 0.40 * fraction)) if self.progress else None
            ),
            profile=current_trace() is not None,
        )
        entries = cast(dict[str, dict[str, object]], response)
        default = _NeighborEvidence(0.0, 0.0, 0.0, 0.0, 0.0, ())
        result: dict[str, _NeighborEvidence] = {}
        for scene_id, entry in entries.items():
            neighbors = entry.get("neighbors")
            if not isinstance(neighbors, list) or not neighbors:
                result[scene_id] = default
                continue
            selected: list[tuple[str, float, float, float]] = []
            for raw in neighbors:
                item = cast(list[Any], raw)
                selected.append((str(item[0]), float(item[1]), float(item[2]), float(item[3])))
            result[scene_id] = self._neighbor_evidence(
                scene_id,
                selected,
                label_mean,
                self.config.model.neighbor_confidence_scale,
            )
        return result

    @staticmethod
    def _identity_affinity(
        scene_features: dict[str, tuple[StoredFeature, ...]],
        affinities: dict[str, _Affinity],
    ) -> dict[str, tuple[float, float]]:
        """Known-performer signals shared by every similarity implementation."""
        identity_affinity: dict[str, tuple[float, float]] = {}
        for features in scene_features.values():
            for feature in features:
                if feature.family != "performer_identity" or feature.feature_id not in affinities:
                    continue
                affinity = affinities[feature.feature_id]
                identity_affinity[feature.name.removeprefix("performer:")] = (
                    affinity.affinity * affinity.confidence,
                    affinity.confidence,
                )
        return identity_affinity

    def _performer_similarity_scores(
        self,
        feature_version: str,
        scene_features: dict[str, tuple[StoredFeature, ...]],
        affinities: dict[str, _Affinity],
    ) -> dict[str, dict[str, object]]:
        """Performer-similarity scores via the compiled core.

        The binary reads the performer profiles from the feature artifact; the
        result dict is already the production format.
        """
        identity_affinity = self._identity_affinity(scene_features, affinities)
        learned = {performer: value for performer, (value, _) in identity_affinity.items()}
        for performer_id, prior in self._performer_priors(learned).items():
            value, confidence = identity_affinity.get(performer_id, (0.0, 0.0))
            identity_affinity[performer_id] = (
                value + prior.value,
                max(confidence, prior.confidence),
            )
        payload: dict[str, object] = {
            "db": str(self._feature_artifact_path(feature_version)),
            "feature_version": feature_version,
            "identity_affinity": {
                performer_id: [value, confidence]
                for performer_id, (value, confidence) in identity_affinity.items()
            },
            "block_weights": dict(self.config.feature.performer_block_weights),
            "cutoff": PERFORMER_SIMILARITY_AFFINITY_CUTOFF,
            "numeric_blocks": sorted(NUMERIC_BLOCKS),
            "numeric_scales": dict(NUMERIC_SCALES),
        }
        response = core.run_core(
            "performer-similarity", payload, profile=current_trace() is not None
        )
        return cast(dict[str, dict[str, object]], response)

    def _performer_priors(self, learned: Mapping[str, float] | None = None) -> dict[str, _Prior]:
        """Favourite and rating, plus matchup offsets fitted on top of them and
        the learned identity values (affinity x confidence)."""
        answers = self._matchup_answers()
        result: dict[str, _Prior] = {}
        for row in self.connection.execute(
            f"SELECT p.performer_id, p.favorite, {OWN_PERFORMER_RATING_SQL} AS rating100"
            f" FROM {OWN_PERFORMER_RATING_FROM}"
        ):
            prior = self.config.model.performer_favorite_prior if row["favorite"] else 0.0
            if row["rating100"] is not None:
                prior += (
                    _clamp((float(row["rating100"]) - 50) / 50)
                    * self.config.model.performer_rating_bound
                )
            result[str(row["performer_id"])] = _Prior(
                prior,
                0.90 if row["favorite"] else 0.75 if row["rating100"] is not None else 0.0,
            )
        if not answers:
            return result
        counts: dict[str, float] = {}
        for left, right, _ in answers:
            counts[left] = counts.get(left, 0.0) + 1
            counts[right] = counts.get(right, 0.0) + 1
        learned = learned or {}
        anchors = {
            performer: learned.get(performer, 0.0)
            + (result[performer].value if performer in result else 0.0)
            for performer in counts
        }
        offsets = _matchup_offsets(answers, anchors)
        for performer in sorted(counts):
            if performer not in result:
                continue
            base = result[performer]
            result[performer] = _Prior(
                base.value + offsets[performer],
                max(base.confidence, _matchup_confidence(counts[performer])),
            )
        return result

    def _co_star_credit(self) -> dict[str, dict[str, tuple[float, float]]]:
        """scene -> performer -> (net answers as the draw, net answers as not the
        draw) for the scenes two performers in decided co-star answers share.
        Answers on a pair net out; ties change nothing."""
        net: dict[tuple[str, str], float] = defaultdict(float)
        for row in self.connection.execute(
            "SELECT left_performer_id, right_performer_id, outcome FROM performer_matchup"
        ):
            if row["outcome"] == "tie":
                continue
            left, right = str(row["left_performer_id"]), str(row["right_performer_id"])
            winner = left if row["outcome"] == "left" else right
            pair = (min(left, right), max(left, right))
            net[pair] += 1 if winner == pair[0] else -1
        result: dict[str, dict[str, tuple[float, float]]] = {}
        for pair in sorted(net):
            if net[pair] == 0:
                continue
            draw, other = pair if net[pair] > 0 else (pair[1], pair[0])
            n = abs(net[pair])
            for row in self.connection.execute(
                """
                SELECT a.scene_id FROM scene_performer a
                JOIN scene_performer b ON b.scene_id = a.scene_id AND b.performer_id = ?
                WHERE a.performer_id = ? ORDER BY a.scene_id
                """,
                pair,
            ):
                roles = result.setdefault(str(row[0]), {})
                as_draw, as_other = roles.get(draw, (0.0, 0.0))
                roles[draw] = (max(as_draw, n), as_other)
                as_draw, as_other = roles.get(other, (0.0, 0.0))
                roles[other] = (as_draw, max(as_other, n))
        return result

    def _tag_matchup_model_input(self) -> dict[str, object] | None:
        """What of Tag matchups reaches scores, stored as given; None until a
        line is drawn or a tag marked "doesn't matter". Mirrors Go
        tagMatchupModelInput."""
        meta = self._tag_matchup_meta()
        if not meta:
            return None
        try:
            answers = [
                tuple(row)
                for row in self.connection.execute(
                    "SELECT matchup_id, left_tag_id, right_tag_id, outcome"
                    " FROM tag_matchup ORDER BY matchup_id"
                )
            ]
        except sqlite3.OperationalError as error:
            if "no such table" in str(error):
                return None
            raise
        return {
            "answers": answers,
            "line": meta.get(TAG_MATCHUP_LINE_KEY, ""),
            "skip": meta.get(TAG_MATCHUP_SKIP_KEY, ""),
        }

    def _matchup_answers(self) -> list[tuple[str, str, float]]:
        """(left, right, left score) per answer, in the order given."""
        left_score = {"left": 1.0, "right": 0.0, "tie": 0.5}
        return [
            (str(row[0]), str(row[1]), left_score[row[2]])
            for row in self.connection.execute(
                "SELECT left_performer_id, right_performer_id, outcome"
                " FROM performer_matchup ORDER BY matchup_id"
            )
        ]

    def _studio_matchup_answers(self) -> list[tuple[str, str, float]]:
        """(left, right, left score) per studio answer, in the order given."""
        left_score = {"left": 1.0, "right": 0.0, "tie": 0.5}
        return [
            (str(row[0]), str(row[1]), left_score[row[2]])
            for row in self.connection.execute(
                "SELECT left_studio_id, right_studio_id, outcome"
                " FROM studio_matchup ORDER BY matchup_id"
            )
        ]

    def _studio_priors(self, learned: Mapping[str, float] | None = None) -> dict[str, _Prior]:
        """A Stash favourite, plus studio matchup offsets fitted on top of it
        and the learned studio values (affinity x confidence)."""
        answers = self._studio_matchup_answers()
        result: dict[str, _Prior] = {}
        known: set[str] = set()
        for row in self.connection.execute("SELECT studio_id, favorite FROM source_studio"):
            known.add(str(row["studio_id"]))
            if row["favorite"]:
                result[str(row["studio_id"])] = _Prior(
                    self.config.model.studio_favorite_prior, 0.70
                )
        if not answers:
            return result
        counts: dict[str, float] = {}
        for left, right, _ in answers:
            counts[left] = counts.get(left, 0.0) + 1
            counts[right] = counts.get(right, 0.0) + 1
        learned = learned or {}
        anchors = {
            studio: learned.get(studio, 0.0) + (result[studio].value if studio in result else 0.0)
            for studio in counts
        }
        offsets = _matchup_offsets(answers, anchors)
        for studio in sorted(counts):
            if studio not in known:
                continue
            base = result.get(studio, _Prior(0.0, 0.0))
            result[studio] = _Prior(
                base.value + offsets[studio],
                max(base.confidence, _matchup_confidence(counts[studio])),
            )
        return result

    @staticmethod
    def _asymmetric(values: list[float]) -> float:
        # Mean of the liked performers, not the best one: more performers must
        # not mean more chances to match.
        positives = [value for value in values if value > 0]
        negatives = [value for value in values if value < 0]
        positive = sum(positives) / len(positives) if positives else 0.0
        friction = 0.25 * sum(negatives) / len(negatives) if negatives else 0.0
        return positive + friction

    def _recovery(self, last_played_ms: int | None, reference_at_ms: int) -> float:
        if last_played_ms is None:
            return 1.0
        days = max(0.0, (reference_at_ms - last_played_ms) / 86_400_000)
        return scene_recovery(days, config=self.config.model)

    def _recent_context(
        self, reference_at_ms: int, vectors: dict[str, dict[str, float]]
    ) -> dict[str, object]:
        scene_performers: dict[str, list[str]] = defaultdict(list)
        for row in self.connection.execute(
            "SELECT scene_id, performer_id FROM scene_performer ORDER BY scene_id, performer_id"
        ):
            scene_performers[str(row["scene_id"])].append(str(row["performer_id"]))
        scene_studios = {
            str(row["scene_id"]): str(row["studio_id"])
            for row in self.connection.execute(
                "SELECT scene_id, studio_id FROM source_scene WHERE studio_id IS NOT NULL"
            )
        }
        not_now = {
            str(row["scene_id"]): int(row["occurred_at_ms"])
            for row in self.connection.execute(
                """
                SELECT scene_id, max(occurred_at_ms) AS occurred_at_ms FROM feedback
                WHERE feedback_type='not_now' AND reversed_by_id IS NULL GROUP BY scene_id
                """
            )
        }
        cutoff = reference_at_ms - 30 * 86_400_000
        rows = self.connection.execute(
            """
            SELECT p.scene_id, max(p.played_at_ms) AS played_at, s.studio_id
            FROM source_play p JOIN source_scene s ON s.scene_id=p.scene_id
            WHERE p.played_at_ms >= ? GROUP BY p.scene_id ORDER BY played_at DESC LIMIT 200
            """,
            (cutoff,),
        ).fetchall()
        performers: dict[str, int] = {}
        studios: dict[str, int] = {}
        recent_by_name: dict[str, list[tuple[int, float]]] = {}
        recent_scene_ids: list[str] = []
        recent_played: list[int] = []
        for row in rows:
            scene_id = str(row["scene_id"])
            played_at = int(row["played_at"])
            if row["studio_id"]:
                studios[str(row["studio_id"])] = max(
                    played_at, studios.get(str(row["studio_id"]), 0)
                )
            for performer_id in scene_performers.get(scene_id, ()):
                performers[performer_id] = max(played_at, performers.get(performer_id, 0))
            if scene_id in vectors:
                index = len(recent_scene_ids)
                recent_scene_ids.append(scene_id)
                recent_played.append(played_at)
                for name, value in vectors[scene_id].items():
                    recent_by_name.setdefault(name, []).append((index, value))
        return {
            "reference": reference_at_ms,
            "performers": performers,
            "studios": studios,
            "scene_performers": scene_performers,
            "scene_studios": scene_studios,
            "not_now": not_now,
            # Transposed recent-content index: satiation dots accumulate once per
            # candidate feature instead of once per (feature, recent scene) pair.
            "recent_by_name": recent_by_name,
            "recent_scene_ids": recent_scene_ids,
            "recent_played": recent_played,
            "scene_vectors": vectors,
        }

    def _satiation(self, scene_id: str, appeal: float, context: dict[str, object]) -> float:
        if appeal <= 0:
            return 0.0
        reference_value = context["reference"]
        if not isinstance(reference_value, int):
            raise TypeError("recent-context reference must be an integer")
        reference = reference_value
        performer_times = context["performers"]
        studio_times = context["studios"]
        scene_performers = context["scene_performers"]
        scene_studios = context["scene_studios"]
        assert isinstance(performer_times, dict)
        assert isinstance(studio_times, dict)
        assert isinstance(scene_performers, dict)
        assert isinstance(scene_studios, dict)
        performer_penalty = 0.0
        for performer_id in scene_performers.get(scene_id, ()):
            timestamp = performer_times.get(str(performer_id))
            if isinstance(timestamp, int):
                days = max(0.0, (reference - timestamp) / 86_400_000)
                performer_penalty = max(performer_penalty, 0.06 * math.exp(-days / 7))
        studio_penalty = 0.0
        studio_id = scene_studios.get(scene_id)
        if isinstance(studio_id, str) and isinstance(studio_times.get(studio_id), int):
            timestamp = int(studio_times[studio_id])
            days = max(0.0, (reference - timestamp) / 86_400_000)
            studio_penalty = 0.03 * math.exp(-days / 7)
        content_penalty = 0.0
        recent_by_name = context["recent_by_name"]
        recent_scene_ids = context["recent_scene_ids"]
        recent_played = context["recent_played"]
        scene_vectors = context["scene_vectors"]
        assert isinstance(recent_by_name, dict)
        assert isinstance(recent_scene_ids, list)
        assert isinstance(recent_played, list)
        assert isinstance(scene_vectors, dict)
        candidate = scene_vectors.get(scene_id, {})
        if isinstance(candidate, dict) and candidate:
            dots: dict[int, float] = {}
            for name, value in candidate.items():
                for index, recent_value in recent_by_name.get(name, ()):
                    dots[index] = dots.get(index, 0.0) + value * recent_value
            for index, cosine in dots.items():
                if recent_scene_ids[index] == scene_id:
                    continue
                days = max(0.0, (reference - recent_played[index]) / 86_400_000)
                content_penalty = max(content_penalty, 0.04 * cosine * math.exp(-days / 7))
        return min(
            self.config.model.satiation_bound,
            appeal * (performer_penalty + studio_penalty + content_penalty),
        )

    def _not_now_penalty(
        self, scene_id: str, reference_at_ms: int, context: dict[str, object]
    ) -> float:
        not_now = context["not_now"]
        assert isinstance(not_now, dict)
        occurred_at_ms = not_now.get(scene_id)
        if not isinstance(occurred_at_ms, int):
            return 0.0
        age_days = max(0.0, (reference_at_ms - occurred_at_ms) / 86_400_000)
        if age_days >= self.config.model.not_now_days:
            return 0.0
        return self.config.model.not_now_penalty * (1 - age_days / self.config.model.not_now_days)

    def _eligibility(self, reference_at_ms: int) -> dict[str, dict[str, object]]:
        return scene_eligibility(
            self.connection, reference_at_ms, self.config, include_temporary=False
        )

    def _write_model_tables(
        self,
        model_id: str,
        feature_version: str,
        affinities: dict[str, _Affinity],
        labels: dict[str, _SceneLabel],
        scores: tuple[_Score, ...],
        performer_similarity_scores: dict[str, dict[str, object]],
    ) -> tuple[sqlite3.Connection, Path, Path, dict[str, int]]:
        """Write the model artifact tables and return the open artifact plus
        timings. The lane-classification and ordering stages run separately
        (``_publish_tail``) so the build's in-memory working set can be
        released first (issue #214)."""
        timings: dict[str, int] = {}
        writing_started = time.perf_counter()
        scores_by_scene = {score.scene_id: score for score in scores}
        feature_path = self._feature_artifact_path(feature_version)
        artifact, temporary, final = create_artifact(self.connection, "model", model_id)
        attach_build_sources(artifact, self.connection, feature_path)

        def insert_rows(sql: str, rows: Iterable[tuple[object, ...]]) -> None:
            for batch in batched(rows, 1_000):
                with transaction(artifact):
                    artifact.executemany(sql, batch)

        try:
            insert_rows(
                """
                INSERT INTO feature_affinity(
                    model_id, feature_id, affinity, confidence, effective_support,
                    distinct_scene_count, metadata_json
                ) VALUES (?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    (
                        model_id,
                        affinity.feature_id,
                        affinity.affinity,
                        affinity.confidence,
                        affinity.support,
                        affinity.scene_count,
                        json.dumps(affinity.contexts, sort_keys=True, separators=(",", ":")),
                    )
                    for affinity in sorted(affinities.values(), key=lambda item: item.feature_id)
                ),
            )
            # Issue #186: verify what the build computed in memory actually
            # reached the artifact table. If the write path dropped rows (or a
            # load-induced in-memory loss produced fewer than expected), the
            # published model would silently carry partial/no content affinities.
            _affinity_sanity_check(artifact, model_id, len(affinities))
            self._report(0.78)
            insert_rows(
                """
                INSERT INTO direct_scene_state(
                    model_id, scene_id, direct_appeal, effective_evidence, confidence, residual
                ) VALUES (?, ?, ?, ?, ?, ?)
                """,
                (
                    (
                        model_id,
                        scene_id,
                        label.absolute_outcome,
                        label.absolute_evidence,
                        direct_confidence(label.absolute_evidence, config=self.config.model),
                        _clamp(
                            label.absolute_outcome - scores_by_scene[scene_id].general_appeal,
                            -2,
                            2,
                        ),
                    )
                    for scene_id, label in sorted(labels.items())
                    # A scene deleted from Stash since these signals were recorded has no
                    # score to compare against. feedback carries no foreign key to
                    # source_scene (unlike behavior_event/play_session) because it is kept
                    # as user-facing history past scene deletion, so this can still happen.
                    if scene_id in scores_by_scene
                ),
            )
            self._report(0.81)
            insert_rows(
                """
                INSERT INTO model_scene_score(
                    model_id, scene_id, general_appeal, direct_appeal, direct_confidence,
                    appeal, current_fit, confidence, metadata_confidence, recovery,
                    components_json, classification_json, eligibility_json
                ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    (
                        model_id,
                        score.scene_id,
                        score.general_appeal,
                        score.direct_appeal,
                        score.direct_confidence,
                        score.appeal,
                        score.current_fit,
                        score.confidence,
                        score.metadata_confidence,
                        score.recovery,
                        json.dumps(
                            _stored_components(score.components),
                            sort_keys=True,
                            separators=(",", ":"),
                        ),
                        # Lane classification reads only the six family values and the
                        # direct signals; keeping them in a small document avoids
                        # parsing the full components_json (with its top-contributor
                        # metadata for explanations) for every scene on every build.
                        json.dumps(
                            _classification_payload(
                                score.components,
                                stretch_contributor_count=(
                                    self.config.ranking.stretch_contributor_count
                                ),
                            ),
                            sort_keys=True,
                            separators=(",", ":"),
                        ),
                        json.dumps(score.eligibility, sort_keys=True, separators=(",", ":")),
                    )
                    for score in scores
                ),
            )
            insert_rows(
                """
                INSERT INTO model_scene_neighbor(
                    model_id, scene_id, rank, neighbor_scene_id, similarity, weight, outcome
                ) VALUES (?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    (
                        model_id,
                        score.scene_id,
                        rank,
                        neighbor["scene_id"],
                        neighbor["similarity"],
                        neighbor["weight"],
                        neighbor["outcome"],
                    )
                    for score in scores
                    for rank, neighbor in enumerate(score.neighbors)
                ),
            )
            self._report(0.85)
            insert_rows(
                "INSERT INTO model_performer_estimate(model_id, performer_id, value, confidence) "
                "VALUES (?, ?, ?, ?)",
                (
                    (
                        model_id,
                        performer_id,
                        _number(entry.get("value")),
                        _number(entry.get("confidence")),
                    )
                    for performer_id, entry in sorted(performer_similarity_scores.items())
                    if _edge_matches(entry)
                ),
            )
            insert_rows(
                """
                INSERT INTO model_performer_edge(
                    model_id, performer_id, rank, similar_performer_id,
                    similarity, affinity, confidence
                ) VALUES (?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    (
                        model_id,
                        performer_id,
                        rank,
                        str(match["performer_id"]),
                        _number(match["similarity"]),
                        _number(match["affinity"]),
                        _number(match["confidence"]),
                    )
                    for performer_id, entry in sorted(performer_similarity_scores.items())
                    for rank, match in enumerate(_edge_matches(entry))
                ),
            )
            insert_rows(
                """
                INSERT INTO model_entity_dormancy(
                    model_id, entity_type, entity_id, last_played_at_ms,
                    positive_strength, play_count, distinct_scene_count
                ) VALUES (?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    (model_id, *row)
                    for row in _entity_dormancy_rows(artifact, model_id, feature_version)
                ),
            )
            timings["database_writing"] = round((time.perf_counter() - writing_started) * 1000)
            return artifact, temporary, final, timings
        except Exception:
            discard_artifact(artifact, temporary)
            if not temporary.exists():
                final.unlink(missing_ok=True)
            raise

    def _publish_tail(
        self,
        artifact: sqlite3.Connection,
        temporary: Path,
        final: Path,
        model_id: str,
        score_count: int,
        timings: dict[str, int],
    ) -> dict[str, int]:
        """Lane classification, ordering materialization, indexing, validation,
        and artifact publication. Runs after the in-memory working set
        (features, affinities, scores) has been released so the ordering
        stages don't stack their peak on top of it (issue #214)."""
        from curator.ranking import LanePolicy, SlateBuilder

        published = False
        try:
            indexing_started = time.perf_counter()
            stage_started = time.perf_counter()
            LanePolicy(artifact, self.config).classify(
                model_id,
                progress=lambda processed, total: self._report(
                    0.85 + 0.02 * processed / max(1, total)
                ),
                now_ms=self.clock_ms(),
            )
            timings["lane_classification"] = round((time.perf_counter() - stage_started) * 1000)
            record_duration("python", "model.lane_classification", timings["lane_classification"])
            slate_builder = SlateBuilder(artifact, self.config)
            slate_builder.materialize(
                model_id,
                force=True,
                progress=lambda processed, total: self._report(
                    0.87 + 0.04 * processed / max(1, total)
                ),
            )
            timings.update(slate_builder.materialize_timings_ms)
            for name in ("score_first_ordering", "varied_ordering"):
                record_duration("python", f"model.{name}", timings[name])
            timings["reason_generation"] = 0
            record_duration("python", "model.reason_generation", 0)
            self._report(0.94)
            stage_started = time.perf_counter()
            create_indexes(artifact, "model")
            timings["sqlite_index_creation"] = round((time.perf_counter() - stage_started) * 1000)
            record_duration(
                "python", "model.sqlite_index_creation", timings["sqlite_index_creation"]
            )
            timings["indexing"] = round((time.perf_counter() - indexing_started) * 1000)
            self._report(0.96)
            validation_started = time.perf_counter()
            stored_count = int(
                artifact.execute(
                    "SELECT count(*) FROM model_scene_score WHERE model_id=?", (model_id,)
                ).fetchone()[0]
            )
            lane_count = int(
                artifact.execute(
                    "SELECT count(*) FROM model_scene_lane WHERE model_id=?", (model_id,)
                ).fetchone()[0]
            )
            reason_scene_count = reason_count = 0
            lane_state = artifact.execute(
                "SELECT 1 FROM model_lane_order_state WHERE model_id=?", (model_id,)
            ).fetchone()
            if stored_count != score_count or lane_state is None:
                raise RuntimeError(
                    "model validation failed: "
                    f"scores={stored_count}/{score_count}, "
                    f"lane state={lane_state is not None}"
                )
            summary = validate_artifact(
                artifact,
                "model",
                {
                    "scenes": stored_count,
                    "lanes": lane_count,
                    "reason_scenes": int(reason_scene_count),
                    "reasons": int(reason_count),
                },
                # ponytail: generated models are atomic and rebuildable; restore the
                # full-file scan if installed evidence ever shows artifact corruption.
                check_integrity=False,
            )
            timings["validation"] = round((time.perf_counter() - validation_started) * 1000)
            self._report(0.97)
            publication_started = time.perf_counter()
            size = publish_file(artifact, temporary, final)
            with transaction(self.connection):
                self.connection.execute(
                    "UPDATE model_version SET status='superseded' WHERE status='published'"
                )
                self.connection.execute(
                    """
                    UPDATE model_version SET status='published', published_at_ms=?,
                        artifact_basename=?, artifact_schema_version=?, artifact_bytes=?,
                        scene_count=?, lane_count=?, reason_scene_count=?, reason_count=?,
                        validation_status='valid', validation_summary_json=?,
                        cleanup_error=NULL
                    WHERE model_id=?
                    """,
                    (
                        self.clock_ms(),
                        final.name,
                        ARTIFACT_SCHEMA_VERSION,
                        size,
                        stored_count,
                        lane_count,
                        int(reason_scene_count),
                        int(reason_count),
                        json.dumps(summary, sort_keys=True, separators=(",", ":")),
                        model_id,
                    ),
                )
                self.connection.execute(
                    """
                    INSERT INTO application_meta(key, value) VALUES ('current_model_id', ?)
                    ON CONFLICT(key) DO UPDATE SET value=excluded.value
                    """,
                    (model_id,),
                )
            published = True
            activate_artifact(self.connection, "model", final)
            timings["publication"] = round((time.perf_counter() - publication_started) * 1000)
            self._report(0.98)
            return timings
        finally:
            if not published:
                discard_artifact(artifact, temporary)
                if not temporary.exists():
                    final.unlink(missing_ok=True)
