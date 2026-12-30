// Raw-plugin backend transport: stdin JSON → dispatch → stdout JSON.
//
// Mirrors plugin/backend.py's wire contract exactly: one JSON object on
// stdin, one {"output": ...} object on stdout on success, {"error": ...} on
// failure with a non-zero exit status, and stderr progress markers of the
// form \x01{level}\x02{message} (level "p" for progress, "i"/"w"/"e" for
// log lines). Every operation, task mode, and the entity-sync hook mode runs
// natively in the binary; unknown operations and task modes error with the
// Python backend's exact messages.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// resolvePluginDir mirrors backend.py's PLUGIN_DIR: argv[1] resolved to a
// real path, or the directory of the running binary when absent.
func resolvePluginDir(arg string) string {
	if arg != "" {
		return realpath(arg)
	}
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return realpath(filepath.Dir(exe))
}

// realpath approximates Python's Path.resolve(): absolute + symlinks resolved.
func realpath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return filepath.Clean(abs)
}

// writeError emits {"error": <message>} and exits 1, matching backend.py's
// failure path (str(error) plus SystemExit(1)).
func writeError(message string) {
	fmt.Printf(`{"error":%s}`+"\n", marshalJSONString(message))
	os.Exit(1)
}

func marshalJSONString(s string) string {
	var b strings.Builder
	writeJSONString(&b, s)
	return b.String()
}

func runBackend(pluginDir, mode string) {
	pluginDir = resolvePluginDir(pluginDir)
	tpdbCachePath = filepath.Join(pluginDir, "data", "theporndb-identities.json")
	setNetworkFailureDir(pluginDir)
	if mode == "daemon" {
		// Worker mode is not a Stash request: no stdin protocol, no output.
		// The daemon exits on its own after an idle period.
		runDaemon(pluginDir)
		return
	}
	payloadBytes, err := io.ReadAll(os.Stdin)
	if err != nil {
		writeError("could not read plugin input: " + err.Error())
	}
	payload, err := parseJSON(payloadBytes)
	if err != nil {
		writeError(err.Error())
	}
	if payload.kind != jObj {
		writeError("plugin input must be an object")
	}

	if mode != "" {
		if mode == "entity-sync" {
			// Stash entity hooks run inline in the mutation path and must
			// never take the task path: no curator_job row, no
			// single-running-job guard, no model build. The hook result is
			// written like any other output.
			writeOutput(runEntityHook(pluginDir, payload))
			return
		}
		// Task modes run under the _profiled "task" lifecycle.
		output, err := runTask(pluginDir, payload, mode)
		if err != nil {
			writeError(err.Error())
		}
		writeOutput(output)
		return
	}
	output, err := dispatch(pluginDir, payload)
	if err != nil {
		writeError(err.Error())
	}
	writeOutput(output)
}

// writeOutput emits {"output": <value>}\n, matching backend.py's success
// path (json.dumps({"output": output}, separators=(",", ":"))).
func writeOutput(output jVal) {
	var b strings.Builder
	b.WriteString(`{"output":`)
	output.writeJSON(&b)
	b.WriteString("}\n")
	if _, err := os.Stdout.WriteString(b.String()); err != nil {
		fail("write output: %v", err)
	}
}

// taskModeNative reports whether the binary serves a task mode natively;
// unknown modes error like Python's "unknown Curator task" (runTaskMode).
func taskModeNative(mode string) bool {
	switch mode {
	case "backup", "compact", "vacuum", "prepare", "sync-plays", "expand-refresh", "expand-rebuild", localMatchTask, fileQualityTask, sceneHooksTask,
		"build", "force-build", "update-model", "sync-build", "full-sync-build", whisparrSearchTask, laneGroupsTask:
		return true
	}
	return false
}

// dispatch implements backend.py's dispatch(): every operation the frontend
// or Stash can invoke runs natively; an unknown operation errors with
// Python's exact message.
func dispatch(pluginDir string, payload jVal) (jVal, error) {
	args := payload.get("args")
	operation := "health"
	if args.kind == jObj {
		// Python: str((payload.get("args") or {}).get("operation") or "health")
		if op := args.get("operation"); op.truthy() {
			operation = op.asString()
		}
	}
	switch operation {
	case "page_activity":
		path := filepath.Join(workerStateDataDir(pluginDir), "curator-page-active")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return jvNull(), err
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			return jvNull(), err
		}
		return jvObj(jvKey("ok", jvBool(true))), nil
	case "health":
		return opHealth(pluginDir, payload)
	case "get_status":
		return opGetStatus(pluginDir, payload)
	case "restart_worker":
		return opRestartWorker(pluginDir, payload)
	case "round_trip":
		return opRoundTrip(pluginDir, payload)
	case "get_mood_counts":
		return opGetMoodCounts(pluginDir, payload)
	case "get_config":
		return opGetConfig(pluginDir, payload)
	case "get_job_status":
		return opGetJobStatus(pluginDir, payload)
	case "get_slate":
		return opGetSlate(pluginDir, payload)
	case "get_lane_scene_page":
		return opGetLaneScenePage(pluginDir, payload)
	case "get_slates":
		return opGetSlates(pluginDir, payload)
	case "get_score_review":
		return opGetScoreReview(pluginDir, payload)
	case "get_similar":
		return opGetSimilar(pluginDir, payload)
	case "get_explanation":
		return opGetExplanation(pluginDir, payload)
	case "get_recommendation_history":
		return opGetRecommendationHistory(pluginDir, payload)
	case "get_shortlist":
		return opGetShortlist(pluginDir, payload)
	case "get_feedback_history":
		return opGetFeedbackHistory(pluginDir, payload)
	case "get_taste_profile":
		return opGetTasteProfile(pluginDir, payload)
	case "get_taste_summary":
		return opGetTasteSummary(pluginDir, payload)
	case "get_taste_map":
		return opGetTasteMap(pluginDir, payload)
	case "get_scene_hooks":
		return opGetSceneHooks(pluginDir, payload)
	case "get_performer_take_progress":
		return opGetPerformerTakeProgress(pluginDir, payload)
	case "get_performer_take":
		return opGetPerformerTake(pluginDir, payload)
	case "hide_performer_fact":
		return opHidePerformerFact(pluginDir, payload)
	case "rewrite_performer_take":
		return opRewritePerformerTake(pluginDir, payload)
	case "get_performer_map":
		return opGetPerformerMap(pluginDir, payload)
	case "get_connection_check":
		return opGetConnectionCheck(pluginDir, payload)
	case "get_diagnostics":
		return opGetDiagnostics(pluginDir, payload)
	case "get_impression_measurement":
		return opGetImpressionMeasurement(pluginDir, payload)
	case "get_expand":
		return opGetExpand(pluginDir, payload)
	case "get_performer_hunt":
		return opGetPerformerHunt(pluginDir, payload)
	case "get_stashdb_performer_search":
		return opGetStashdbPerformerSearch(pluginDir, payload)
	case "get_stashdb_studio_search":
		return opGetStashdbStudioSearch(pluginDir, payload)
	case "get_external_similar":
		return opGetExternalSimilar(pluginDir, payload)
	case "send_whisparr":
		return opSendWhisparr(pluginDir, payload)
	case "get_home_recap":
		return opGetHomeRecap(pluginDir, payload)
	case "get_whisparr_overview":
		return opGetWhisparrOverview(pluginDir, payload)
	case "whisparr_action":
		return opWhisparrAction(pluginDir, payload)
	case "list_backups", "create_backup", "restore_backup", "delete_backup", "download_backup":
		return opBackupControl(pluginDir, payload)
	case "save_answers":
		return opSaveAnswers(pluginDir, payload)
	case "update_shortlist":
		return opUpdateShortlist(pluginDir, payload)
	case "update_external_dismissal":
		return opUpdateExternalDismissal(pluginDir, payload)
	case "get_external_dismissals":
		return opGetExternalDismissals(pluginDir, payload)
	case "update_external_performer_dislike":
		return opUpdateExternalPerformerDislike(pluginDir, payload)
	case "get_external_performer_dislikes":
		return opGetExternalPerformerDislikes(pluginDir, payload)
	case "submit_external_scene_reasons":
		return opSubmitExternalSceneReasons(pluginDir, payload)
	case "submit_feedback":
		return opSubmitFeedback(pluginDir, payload)
	case "get_scene_thumbs":
		return opGetSceneThumbs(pluginDir, payload)
	case "set_scene_thumb":
		return opSetSceneThumb(pluginDir, payload)
	case "correct_feedback":
		return opCorrectFeedback(pluginDir, payload)
	case "get_scene_reason_candidates":
		return opGetSceneReasonCandidates(pluginDir, payload)
	case "submit_scene_reasons":
		return opSubmitSceneReasons(pluginDir, payload)
	case "submit_tag_preferences":
		return opSubmitTagPreferences(pluginDir, payload)
	case "submit_events":
		return opSubmitEvents(pluginDir, payload)
	case "forget_viewing":
		return opForgetViewing(pluginDir, payload)
	case "get_viewing_history":
		return opGetViewingHistory(pluginDir, payload)
	case "set_viewing_choice":
		return opSetViewingChoice(pluginDir, payload)
	case "undo_viewing_choice":
		return opUndoViewingChoice(pluginDir, payload)
	case "update_config":
		return opUpdateConfig(pluginDir, payload)
	case "get_prune_candidates":
		return opGetPruneCandidates(pluginDir, payload)
	case "dismiss_prune_candidate":
		return opDismissPruneCandidate(pluginDir, payload)
	case "set_prune_tag":
		return opSetPruneTag(pluginDir, payload)
	case "list_profiles":
		return opListProfiles(pluginDir, payload)
	case "get_profile":
		return opGetProfile(pluginDir, payload)
	case "clear_profiles":
		return opClearProfiles(pluginDir, payload)
	case "list_pprof_files":
		return opListPprofFiles(pluginDir, payload)
	case "get_pprof_file":
		return opGetPprofFile(pluginDir, payload)
	case "get_pprof_summary":
		return opGetPprofSummary(pluginDir, payload)
	case "clear_pprof_files":
		return opClearPprofFiles(pluginDir, payload)
	case "get_external_tag_choices":
		return opGetExternalTagChoices(pluginDir, payload)
	case "get_external_tag_search":
		return opGetExternalTagSearch(pluginDir, payload)
	case "get_scene_tag_choices":
		return opGetSceneTagChoices(pluginDir, payload)
	case "get_inspector_entity":
		return opGetInspectorEntity(pluginDir, payload)
	case "get_studio_affinities":
		return opGetStudioAffinities(pluginDir, payload)
	case "get_performer_affinities":
		return opGetPerformerAffinities(pluginDir, payload)
	case "get_scene_affinities", "get_scene_affinity_page":
		return opGetSceneAffinities(pluginDir, payload)
	case "get_tag_questions":
		return opGetTagQuestions(pluginDir, payload)
	case "get_tag_kinds":
		return opGetTagKinds(pluginDir, payload)
	case "set_tag_kind":
		return opSetTagKind(pluginDir, payload)
	case "get_tag_groups":
		return opGetTagGroups(pluginDir, payload)
	case "set_tag_group":
		return opSetTagGroup(pluginDir, payload)
	case "split_tag_group":
		return opSplitTagGroup(pluginDir, payload)
	case "not_same_tags":
		return opNotSameTags(pluginDir, payload)
	case "get_performer_matchups":
		return opGetPerformerMatchups(pluginDir, payload)
	case "submit_performer_matchup":
		return opSubmitPerformerMatchup(pluginDir, payload)
	case "undo_performer_matchup":
		return opUndoPerformerMatchup(pluginDir, payload)
	case "list_performer_matchups":
		return opListPerformerMatchups(pluginDir, payload)
	case "get_matchup_roster":
		return opGetMatchupRoster(pluginDir, payload)
	case "get_performer_ladder":
		return opGetPerformerLadder(pluginDir, payload)
	case "list_rating_writes":
		return opListRatingWrites(pluginDir, payload)
	case "record_rating_writes":
		return opRecordRatingWrites(pluginDir, payload)
	case "clear_rating_writes":
		return opClearRatingWrites(pluginDir, payload)
	case "get_studio_matchups":
		return opGetStudioMatchups(pluginDir, payload)
	case "submit_studio_matchup":
		return opSubmitStudioMatchup(pluginDir, payload)
	case "undo_studio_matchup":
		return opUndoStudioMatchup(pluginDir, payload)
	case "list_studio_matchups":
		return opListStudioMatchups(pluginDir, payload)
	case "get_tag_matchups":
		return opGetTagMatchups(pluginDir, payload)
	case "submit_tag_matchup":
		return opSubmitTagMatchup(pluginDir, payload)
	case "undo_tag_matchup":
		return opUndoTagMatchup(pluginDir, payload)
	case "list_tag_matchups":
		return opListTagMatchups(pluginDir, payload)
	case "set_tag_matchup_skip":
		return opSetTagMatchupSkip(pluginDir, payload)
	case "set_tag_matchup_line":
		return opSetTagMatchupLine(pluginDir, payload)
	case "record_tournament":
		return opRecordTournament(pluginDir, payload)
	case "get_matchup_record":
		return opGetMatchupRecord(pluginDir, payload)
	case "clear_matchups":
		return opClearMatchups(pluginDir, payload)
	case "get_answer_review":
		return opGetAnswerReview(pluginDir, payload)
	case "get_curation_impact":
		return opGetCurationImpact(pluginDir, payload)
	case "submit_impact_correction":
		return opSubmitImpactCorrection(pluginDir, payload)
	case "reset":
		return opReset(pluginDir, payload)
	case "cancel_job":
		return opCancelJob(pluginDir, payload)
	default:
		return jvNull(), fmt.Errorf("unknown Curator API operation: %s", operation)
	}
}
