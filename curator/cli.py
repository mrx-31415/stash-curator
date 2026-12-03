"""Command-line entry point for Stash Curator."""

from __future__ import annotations

import argparse
import json
import netrc
import os
import time
from collections.abc import Sequence
from dataclasses import asdict
from pathlib import Path

from curator import __version__
from curator.config import DEFAULT_CONFIG
from curator.events import HistoricalEventStore
from curator.explanations import ExplanationService, ReasonGraphStore
from curator.features import FeatureBuilder, FeatureStore
from curator.graphql import GraphQLClient
from curator.model import (
    ModelUpdateCoordinator,
    RecommendationModelStore,
)
from curator.ranking import SlateBuilder
from curator.reporting import ReportGenerator
from curator.storage import MigrationRunner, backup_database, connect_database, prune_snapshots
from curator.storage.migrations import MigrationStatus
from curator.sync import SyncService
from curator.sync.repository import SyncRepository
from curator.sync.service import probe_capabilities
from curator.taxonomy import StashDBTaxonomyClient, TaxonomyStore


def _default_database_path() -> Path:
    return Path(os.environ.get("CURATOR_DB", "data/curator.sqlite3"))


def _default_stash_url() -> str | None:
    return os.environ.get("STASH_URL")


def _stashdb_api_key(host: str = "stashdb.org") -> str | None:
    configured = os.environ.get("STASHDB_API_KEY")
    if configured:
        return configured
    path = Path(os.environ.get("NETRC", Path.home() / ".netrc"))
    if not path.exists():
        return None
    credentials = netrc.netrc(str(path)).authenticators(host)
    if credentials is None:
        return None
    login, _, password = credentials
    return password or login


def _status_payload(status: MigrationStatus) -> dict[str, object]:
    payload: dict[str, object] = {
        "current_version": status.current_version,
        "latest_version": status.latest_version,
        "applied_versions": list(status.applied_versions),
        "pending_versions": list(status.pending_versions),
    }
    if status.ahead_versions:
        payload["newer_versions"] = list(status.ahead_versions)
    return payload


def _print_result(payload: dict[str, object], *, as_json: bool) -> None:
    if as_json:
        print(json.dumps(payload, sort_keys=True))
        return
    for key, value in payload.items():
        print(f"{key}: {value}")


def build_parser() -> argparse.ArgumentParser:
    """Build the public command-line parser."""
    parser = argparse.ArgumentParser(
        prog="curator",
        description="Navigate your Stash library, guided by your taste.",
    )
    parser.add_argument("--version", action="version", version=f"%(prog)s {__version__}")
    parser.add_argument(
        "--db",
        type=Path,
        default=_default_database_path(),
        help="SQLite path (default: CURATOR_DB or data/curator.sqlite3)",
    )
    parser.add_argument(
        "--stash-url",
        default=_default_stash_url(),
        help="Stash base or GraphQL URL (default: STASH_URL)",
    )

    subparsers = parser.add_subparsers(dest="command")
    doctor = subparsers.add_parser("doctor", help="Check the local Curator runtime")
    doctor.add_argument("--json", action="store_true", help="Emit structured JSON")

    sync = subparsers.add_parser("sync", help="Synchronize the read-only Stash cache")
    sync.add_argument("--full", action="store_true", help="Reconcile a complete snapshot")
    sync.add_argument("--page-size", type=int, default=250)
    sync.add_argument("--json", action="store_true", help="Emit structured JSON")

    taxonomy = subparsers.add_parser(
        "sync-taxonomy", help="Cache the read-only StashDB tag taxonomy"
    )
    taxonomy.add_argument(
        "--endpoint",
        default=os.environ.get("STASHDB_URL", "https://stashdb.org/graphql"),
    )
    taxonomy.add_argument("--page-size", type=int, default=500)
    taxonomy.add_argument("--json", action="store_true", help="Emit structured JSON")

    build_model = subparsers.add_parser(
        "build-model", help="Build and atomically publish the recommendation model"
    )
    build_model.add_argument(
        "--preferences-only",
        action="store_true",
        help="Skip historical reconstruction (normal path after recorded actions)",
    )
    build_model.add_argument("--json", action="store_true", help="Emit structured JSON")

    update_model = subparsers.add_parser(
        "update-model", help="Publish a pending debounced model update"
    )
    update_model.add_argument("--force", action="store_true", help="Ignore the quiet period")
    update_model.add_argument("--json", action="store_true", help="Emit structured JSON")

    recommend = subparsers.add_parser("recommend", help="Build a recommendation slate")
    recommend.add_argument(
        "--lane",
        choices=(
            "for_you",
            "best_bets",
            "revisit",
            "stretch",
            "blind_spots",
            "dormant",
            "new_arrivals",
        ),
        required=True,
    )
    recommend.add_argument("--count", type=int, default=20)
    recommend.add_argument("--json", action="store_true", help="Emit structured JSON")

    similar = subparsers.add_parser(
        "similar-performers", help="Find performers with similar metadata and content profiles"
    )
    similar.add_argument("--performer-id", required=True)
    similar.add_argument("--count", type=int, default=5)
    similar.add_argument("--json", action="store_true", help="Emit structured JSON")

    explain = subparsers.add_parser("explain", help="Explain the current score for a scene")
    explain.add_argument("--scene-id", required=True)
    explain.add_argument("--json", action="store_true", help="Emit structured JSON")

    report = subparsers.add_parser("report", help="Generate a self-contained HTML evaluation")
    report.add_argument("--output", type=Path, default=Path("reports/curator-report.html"))
    report.add_argument("--count", type=int, default=20)
    report.add_argument("--redacted", action="store_true")
    report.add_argument("--json", action="store_true", help="Emit structured JSON")

    database = subparsers.add_parser("db", help="Manage Curator's SQLite database")
    db_commands = database.add_subparsers(dest="db_command", required=True)
    status = db_commands.add_parser("status", help="Show schema migration status")
    status.add_argument("--json", action="store_true", help="Emit structured JSON")
    migrate = db_commands.add_parser("migrate", help="Apply pending schema migrations")
    migrate.add_argument("--json", action="store_true", help="Emit structured JSON")
    backup = db_commands.add_parser("backup", help="Create a consistent database backup")
    backup.add_argument("destination", type=Path)
    backup.add_argument("--overwrite", action="store_true")
    backup.add_argument("--json", action="store_true", help="Emit structured JSON")
    gc = db_commands.add_parser("gc", help="Remove obsolete model and feature snapshots")
    gc.add_argument("--apply", action="store_true", help="Apply cleanup (default is dry-run)")
    gc.add_argument("--vacuum", action="store_true", help="Reclaim file space after cleanup")
    gc.add_argument("--json", action="store_true", help="Emit structured JSON")
    return parser


def run(argv: Sequence[str] | None = None) -> int:
    """Run the CLI and return a process status."""
    parser = build_parser()
    args = parser.parse_args(argv)

    if args.command == "doctor":
        connection = connect_database(args.db)
        try:
            migration_status = MigrationRunner(connection).status()
        finally:
            connection.close()
        result: dict[str, object] = {
            "status": "ok",
            "version": __version__,
            "database": str(args.db),
            "schema_current": migration_status.current_version,
            "schema_latest": migration_status.latest_version,
            "stash": "not_configured",
        }
        if args.stash_url:
            client = GraphQLClient(args.stash_url, api_key=os.environ.get("STASH_API_KEY"))
            capabilities = probe_capabilities(client)
            result["stash"] = "connected"
            result["stash_version"] = capabilities.server_version
        if args.json:
            print(json.dumps(result, sort_keys=True))
        else:
            print(f"Stash Curator {__version__}: runtime is ready")
            print(f"Stash: {result['stash']}")
        return 0

    if args.command == "sync":
        if not args.stash_url:
            parser.error("sync requires --stash-url or STASH_URL")
        connection = connect_database(args.db)
        try:
            MigrationRunner(connection).migrate(applied_at_ms=time.time_ns() // 1_000_000)
            client = GraphQLClient(args.stash_url, api_key=os.environ.get("STASH_API_KEY"))
            service = SyncService(
                client,
                SyncRepository(connection),
                page_size=int(args.page_size),
            )
            synced = service.sync(full=bool(args.full))
            synced_historical = HistoricalEventStore(connection).rebuild(
                None if args.full or synced.resumed else synced.scene_ids
            )
            model_update_pending = bool(
                args.full or synced.resumed or any(synced.changed_entity_counts.values())
            )
            if model_update_pending:
                ModelUpdateCoordinator(connection).request("source_sync")
        finally:
            connection.close()
        _print_result(
            {
                "run_id": synced.run_id,
                "mode": synced.mode,
                "server_version": synced.server_version,
                "resumed": synced.resumed,
                "entity_counts": synced.entity_counts,
                "changed_entity_counts": synced.changed_entity_counts,
                "historical_scenes": synced_historical.scene_count,
                "model_update_pending": model_update_pending,
            },
            as_json=bool(args.json),
        )
        return 0

    if args.command == "sync-taxonomy":
        api_key = _stashdb_api_key()
        if not api_key:
            parser.error("sync-taxonomy requires STASHDB_API_KEY or a stashdb.org netrc entry")
        connection = connect_database(args.db)
        try:
            MigrationRunner(connection).migrate(applied_at_ms=time.time_ns() // 1_000_000)
            client = GraphQLClient(str(args.endpoint), api_key=api_key)
            taxonomy = StashDBTaxonomyClient(client, page_size=int(args.page_size)).fetch()
            published = TaxonomyStore(connection).publish(
                taxonomy, fetched_at_ms=time.time_ns() // 1_000_000
            )
            ModelUpdateCoordinator(connection).request("taxonomy_sync")
        finally:
            connection.close()
        _print_result(asdict(published), as_json=bool(args.json))
        return 0

    if args.command == "build-model":
        connection = connect_database(args.db)
        try:
            MigrationRunner(connection).migrate(applied_at_ms=time.time_ns() // 1_000_000)
            historical = (
                None if args.preferences_only else HistoricalEventStore(connection).rebuild()
            )
            coordinator = ModelUpdateCoordinator(connection)
            coordinator.request("manual_build")
            model = coordinator.drain(force=True, max_builds=1)[0]
        finally:
            connection.close()
        _print_result(
            {
                "model_id": model.model_id,
                "feature_version": model.feature_version,
                "scene_count": model.scene_count,
                "labeled_scene_count": model.labeled_scene_count,
                "historical_sessions": historical.session_count if historical else 0,
                "historical_outcomes": historical.outcome_count if historical else 0,
                "reused": model.reused,
                "stage_timings_ms": model.stage_timings_ms,
            },
            as_json=bool(args.json),
        )
        return 0

    if args.command == "update-model":
        connection = connect_database(args.db)
        try:
            MigrationRunner(connection).migrate(applied_at_ms=time.time_ns() // 1_000_000)
            coordinator = ModelUpdateCoordinator(connection)
            models = coordinator.drain(force=bool(args.force))
            update_status = coordinator.status()
        finally:
            connection.close()
        _print_result(
            {
                "build_count": len(models),
                "model_ids": [model.model_id for model in models],
                "pending": update_status.pending,
                "requested_generation": update_status.requested_generation,
                "published_generation": update_status.published_generation,
                "last_duration_ms": update_status.last_duration_ms,
                "stage_timings_ms": update_status.stage_timings_ms,
                "last_error": update_status.last_error,
            },
            as_json=bool(args.json),
        )
        return 0

    if args.command == "recommend":
        connection = connect_database(args.db)
        try:
            slate = SlateBuilder(connection).recommend(str(args.lane), int(args.count))
        finally:
            connection.close()
        _print_result(
            {
                "model_id": slate.model_id,
                "lane": slate.lane,
                "items": [asdict(item) for item in slate.items],
                "diagnostics": list(slate.diagnostics),
            },
            as_json=bool(args.json),
        )
        return 0

    if args.command == "similar-performers":
        connection = connect_database(args.db)
        try:
            version = FeatureStore(connection).current_version()
            if version is None:
                version = FeatureBuilder(connection).build().feature_version
            store = FeatureStore(connection)
            matches = store.similar_performers(
                version,
                str(args.performer_id),
                count=int(args.count),
                block_weights=dict(DEFAULT_CONFIG.feature.performer_block_weights),
            )
            names = {
                str(row["performer_id"]): str(row["name"] or row["performer_id"])
                for row in connection.execute("SELECT performer_id, name FROM source_performer")
            }
        finally:
            connection.close()
        _print_result(
            {
                "feature_version": version,
                "performer_id": str(args.performer_id),
                "matches": [
                    {
                        "performer_id": performer_id,
                        "name": names.get(performer_id, performer_id),
                        "similarity": result.similarity,
                        "blocks": result.block_similarities,
                        "block_weights": result.block_weights,
                    }
                    for performer_id, result in matches
                ],
            },
            as_json=bool(args.json),
        )
        return 0

    if args.command == "explain":
        connection = connect_database(args.db)
        try:
            model_id = RecommendationModelStore(connection).current_model_id()
            if model_id is None:
                raise RuntimeError("no published model; run build-model first")
            ReasonGraphStore(connection).ensure(model_id)
            explanation = ExplanationService(connection).explain_scene(model_id, str(args.scene_id))
            score = (
                RecommendationModelStore(connection)
                .scores(model_id, {str(args.scene_id)})
                .get(str(args.scene_id))
            )
            if score is None:
                raise RuntimeError(f"unknown scene in current model: {args.scene_id}")
        finally:
            connection.close()
        payload = {
            "model_id": model_id,
            "scene_id": str(args.scene_id),
            "summary": explanation.summary,
            "score": asdict(score),
            "selected_reasons": [asdict(reason) for reason in explanation.selected_reasons],
            "reasons": [asdict(reason) for reason in explanation.all_reasons],
        }
        if args.json:
            print(json.dumps(payload, sort_keys=True))
        else:
            print(explanation.summary)
        return 0

    if args.command == "report":
        connection = connect_database(args.db)
        try:
            report_result = ReportGenerator(connection).generate(
                args.output,
                count=int(args.count),
                redacted=bool(args.redacted),
                stash_url=args.stash_url,
            )
        finally:
            connection.close()
        _print_result(
            {
                "output": str(report_result.output),
                "model_id": report_result.model_id,
                "lane_counts": report_result.lane_counts,
                "redacted": report_result.redacted,
            },
            as_json=bool(args.json),
        )
        return 0

    if args.command == "db":
        if args.db_command == "backup":
            connection = connect_database(args.db, readonly=True)
            try:
                destination = backup_database(
                    connection,
                    args.destination,
                    overwrite=bool(args.overwrite),
                )
            finally:
                connection.close()
            _print_result({"backup": str(destination)}, as_json=bool(args.json))
            return 0
        if args.db_command == "gc":
            if args.vacuum and not args.apply:
                parser.error("db gc --vacuum requires --apply")
            connection = connect_database(args.db)
            try:
                MigrationRunner(connection).migrate(applied_at_ms=time.time_ns() // 1_000_000)
                retention = prune_snapshots(connection, limit=None, dry_run=not bool(args.apply))
                if args.vacuum:
                    connection.execute("VACUUM")
            finally:
                connection.close()
            gc_payload: dict[str, object] = asdict(retention)
            gc_payload["dry_run"] = not bool(args.apply)
            gc_payload["vacuumed"] = bool(args.vacuum)
            _print_result(gc_payload, as_json=bool(args.json))
            return 0

        connection = connect_database(args.db)
        try:
            runner = MigrationRunner(connection)
            if args.db_command == "migrate":
                migration_status = runner.migrate(applied_at_ms=time.time_ns() // 1_000_000)
            else:
                migration_status = runner.status()
        finally:
            connection.close()
        _print_result(_status_payload(migration_status), as_json=bool(args.json))
        return 0

    parser.print_help()
    return 0


def main() -> None:
    """Console-script entry point."""
    raise SystemExit(run())
