// Scene hooks (optional, off by default): a one-line hook for a scene's
// card, the premise as a friend would sum it up ("The maid who has never
// once picked up a mop."). A small local language model (Llama 3.2 3B,
// "Built with Llama") writes it from the scene's title and description
// alone, so a hook is written once per scene and kept until those change.
// Only scenes in the lanes get one. Nothing leaves the machine: the model
// runs in llama.cpp's server, started for a batch on localhost and stopped
// after it.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sceneHooksTask = "scene-hooks"
	// sceneHookWriter names the model and prompt; a new one rewrites hooks.
	sceneHookWriter = "llama-3.2-3b-q4km/v4"
	// sceneHookLanePositions: scenes this far down any lane get a hook.
	sceneHookLanePositions = 40
	// sceneHookAhead: past the furthest card seen in a lane, hooks are
	// written this many positions further, so the next screen has them.
	sceneHookAhead = 20
	// sceneHookHorizonMax caps how deep a lane's horizon goes.
	sceneHookHorizonMax = 400
	// sceneHookMinDetails: a shorter description has no premise to hook.
	sceneHookMinDetails = 60
	// sceneHookTries: tries per scene until one passes the checks.
	sceneHookTries = 4
	// sceneHookContext: tokens of context for hooks and scene takes.
	sceneHookContext = 1024
	// sceneHookMaxWords keeps a hook to one line on a card.
	sceneHookMaxWords = 16
)

// sceneHookModel: Llama 3.2 3B Instruct, Q4_K_M, as published by bartowski
// (pinned revision; the checksum is what counts).
var sceneHookModel = mlFile{
	name:   "Llama-3.2-3B-Instruct-Q4_K_M.gguf",
	urls:   []string{"https://huggingface.co/bartowski/Llama-3.2-3B-Instruct-GGUF/resolve/5ab33fa94d1d04e903623ae72c95d1696f09f9e8/Llama-3.2-3B-Instruct-Q4_K_M.gguf"},
	sha256: "6c1a2b41161032677be168d354123594c0e6e67d2b9227c84f296ad037c728ff",
	size:   2019377696,
}

// llamaServers: llama.cpp's server (b13132), one static binary per
// platform, so it runs on glibc and on musl (Stash's Docker image) alike.
// scripts/build_llama_server.sh builds it; it lives on its own release
// (tag llama-server-<llama.cpp tag>), never replaced, so the pin holds.
var llamaServers = map[string]mlFile{
	"linux-x64": {
		name:   "llama-server",
		urls:   []string{"https://github.com/mrx-31415/stash-curator/releases/download/llama-server-b13132/llama-server-linux-x64"},
		sha256: "6746a6a1ac8482cef7f1d9a00f0df987807be7b78cb46a9e62539cb15c393cff",
		size:   17054520,
		exec:   true,
	},
	"linux-arm64": {
		name:   "llama-server",
		urls:   []string{"https://github.com/mrx-31415/stash-curator/releases/download/llama-server-b13132/llama-server-linux-arm64"},
		sha256: "a8cdded32f5ba8110d6c2b5379d74aa3d3715bfb0fda81bcf25a6b5cad3560e9",
		size:   15494032,
		exec:   true,
	},
	// Windows and macOS use llama.cpp's own release archives, unpacked flat:
	// the server needs the libraries beside it (and Macs get Metal).
	"windows-x64": {
		name:    "llama-b13132-bin-win-cpu-x64.zip",
		urls:    []string{"https://github.com/ggml-org/llama.cpp/releases/download/b13132/llama-b13132-bin-win-cpu-x64.zip"},
		sha256:  "a6e7c6fc3473e09dd2af53cb6a1ee5db97278afa27e8e423d88098e698819938",
		size:    25646806,
		all:     true,
		library: "llama-server.exe",
	},
	"darwin-arm64": {
		name:    "llama-b13132-bin-macos-arm64.tar.gz",
		urls:    []string{"https://github.com/ggml-org/llama.cpp/releases/download/b13132/llama-b13132-bin-macos-arm64.tar.gz"},
		sha256:  "32af61fb235f2cced4a291977c425926884e6f2dc59bdd72017fa8285cabe7db",
		size:    17266103,
		all:     true,
		library: "llama-server",
	},
	"darwin-x64": {
		name:    "llama-b13132-bin-macos-x64.tar.gz",
		urls:    []string{"https://github.com/ggml-org/llama.cpp/releases/download/b13132/llama-b13132-bin-macos-x64.tar.gz"},
		sha256:  "74bfdbd08e8443ed6773c5027c9b2b9b71a5c557da68e95fffae665fa7d7cc34",
		size:    12840545,
		all:     true,
		library: "llama-server",
	},
}

func init() {
	// Development: serve the files from elsewhere (sha256 and size still apply).
	if override := os.Getenv("CURATOR_LLAMA_SERVER_URL"); override != "" {
		if f, ok := llamaServers[llamaPlatformKey()]; ok {
			f.urls = []string{override}
			llamaServers[llamaPlatformKey()] = f
		}
	}
	if override := os.Getenv("CURATOR_HOOK_MODEL_URL"); override != "" {
		sceneHookModel.urls = []string{override}
	}
}

// bundledLlamaServer returns the plugin's own copy of the server
// (llama/llama-server in the plugin folder) when it matches the pin, or "".
func bundledLlamaServer(pluginDir string, f mlFile) string {
	path := filepath.Join(pluginDir, "llama", f.name)
	data, err := os.ReadFile(path)
	if err != nil || int64(len(data)) != f.size {
		return ""
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != f.sha256 {
		return ""
	}
	return path
}

// llamaPlatformKey names the server build for this machine, or "".
func llamaPlatformKey() string {
	key := runtime.GOOS + "-" + map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if _, ok := llamaServers[key]; !ok {
		return ""
	}
	return key
}

// llamaCPUFlags are the instructions the linux-x64 server is built with
// (scripts/build_llama_server.sh). Without them it dies on its first model
// load. A build without them would run, but far too slowly to be useful.
var llamaCPUFlags = []string{"avx", "avx2", "bmi2", "f16c", "fma"}

// sceneHooksUnsupported says why this machine can't write hooks, or "".
func sceneHooksUnsupported() string {
	key := llamaPlatformKey()
	if key == "" {
		return "Scene hooks need llama.cpp, which has no build for this platform yet."
	}
	if key == "linux-x64" {
		// Unreadable: let the server try.
		if info, err := os.ReadFile("/proc/cpuinfo"); err == nil {
			return cpuUnsupported(string(info))
		}
	}
	return ""
}

func cpuUnsupported(cpuinfo string) string {
	for line := range strings.Lines(cpuinfo) {
		name, value, _ := strings.Cut(line, ":")
		if strings.TrimSpace(name) != "flags" {
			continue
		}
		flags := strings.Fields(value)
		for _, flag := range llamaCPUFlags {
			if !slices.Contains(flags, flag) {
				return "This computer's processor can't run the language model: it has no " + strings.ToUpper(flag) +
					" support, which many Celeron, Pentium and Atom processors lack."
			}
		}
		return ""
	}
	return ""
}

// sceneHookSettings reads the scene hook settings from the sidecar config.
func sceneHookSettings(db dbx) (enabled bool, threads int, err error) {
	config, err := sidecarConfig(db)
	if err != nil {
		return false, 0, err
	}
	cfg := config.get("config")
	threads = 2
	if value := cfg.get("scene_hook_threads"); value.kind == jNum {
		threads = int(pythonInt(value))
	}
	return cfg.get("scene_hooks").truthy(), min(max(threads, 1), 8), nil
}

// sceneHookSource is what a hook is written from.
type sceneHookSource struct {
	id, title, details, hash string
	names                    []string // performers' names: never in a hook
}

// sceneHookHash keys a hook to the text it was written from.
func sceneHookHash(title, details string) string {
	sum := sha256.Sum256([]byte(sceneHookWriter + "\n" + title + "\n" + details))
	return hex.EncodeToString(sum[:8])
}

// sceneHookTodo lists lane scenes whose hook is missing or was written from
// other text or by another writer, by best lane position first.
func sceneHookTodo(db dbx) ([]sceneHookSource, error) {
	modelID, err := currentModelID(db)
	if err != nil || modelID == "" {
		return nil, err
	}
	rows, err := db.Query(`
SELECT s.scene_id, coalesce(s.title, ''), coalesce(s.details, ''), coalesce(h.details_hash, ''), coalesce(h.hook, '')
FROM (SELECT scene_id, min(position) AS best FROM model_lane_order o
      WHERE model_id = ? AND position < max(?, coalesce((SELECT h.position + ? FROM scene_hook_horizon h
        WHERE h.model_id = o.model_id AND h.lane = o.lane), 0))
      GROUP BY scene_id) o
JOIN source_scene s ON s.scene_id = o.scene_id
LEFT JOIN scene_hook h ON h.scene_id = o.scene_id
ORDER BY o.best, s.scene_id`, modelID, sceneHookLanePositions, sceneHookAhead)
	if err != nil {
		return nil, err
	}
	var todo []sceneHookSource
	var kept []string // stored hooks, rechecked below: the checks may be newer
	for rows.Next() {
		var src sceneHookSource
		var stored, hook string
		if err := rows.Scan(&src.id, &src.title, &src.details, &stored, &hook); err != nil {
			rows.Close()
			return nil, err
		}
		src.hash = sceneHookHash(src.title, src.details)
		if stored != src.hash || hook != "" {
			todo = append(todo, src)
			kept = append(kept, map[bool]string{true: hook, false: ""}[stored == src.hash])
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Performer names, read after the rows above are closed (one connection).
	for k := range todo {
		names, err := db.Query(`SELECT p.name FROM scene_performer sp
JOIN source_performer p ON p.performer_id = sp.performer_id WHERE sp.scene_id = ?`, todo[k].id)
		if err != nil {
			return nil, err
		}
		for names.Next() {
			var name string
			if names.Scan(&name) == nil {
				todo[k].names = append(todo[k].names, name)
			}
		}
		names.Close()
	}
	// A current hook stays unless it fails today's checks.
	out := todo[:0]
	for k, src := range todo {
		if kept[k] == "" || sceneHookClean(kept[k], src) == "" {
			out = append(out, src)
		}
	}
	return out, nil
}

// ensureSceneHooks queues the hook task when the setting is on and lane
// scenes lack a hook. It runs as an automatic job, so browsing defers it,
// and at most once every half hour.
func ensureSceneHooks(pluginDir string, payload, settings jVal, db dbx) {
	enabled, _, err := sceneHookSettings(db)
	if err != nil || !enabled || sceneHooksUnsupported() != "" {
		return
	}
	// One job at a time; after a failed run, wait half an hour before trying
	// again; after a finished one, a few minutes (scrolling on may have moved
	// the horizon, and a rebuilt model brings new picks).
	if recent, err := scanExists(db, `SELECT 1 FROM curator_job WHERE job_type=? AND (state IN ('queued','running')
OR (state='failed' AND started_at_ms>?) OR started_at_ms>?)`,
		sceneHooksTask, nowMs()-30*60_000, nowMs()-3*60_000); err != nil || recent {
		return
	}
	hooks, err := sceneHookTodo(db)
	if err != nil {
		return
	}
	if len(hooks) == 0 {
		if takes, err := sceneTakeTodo(db); err != nil || len(takes) == 0 {
			// Only performer takes are left: worth a job when they fit in memory.
			if due, err := performerTakeCheckDue(db); err != nil || !due {
				return
			}
			performers, err := performerTakeTodo(db)
			markPerformerTakeChecked(db)
			if err != nil || len(performers) == 0 {
				return
			}
			if ok, free := performerTakeMemoryOK(); !ok {
				notePerformerTakeRun(db, "memory", nil, 0, free, 0)
				infoLog(fmt.Sprintf("Performer notes wait: %.1f GB free, the model needs %.1f GB (next look in 30 minutes)", float64(free)/1e9, float64(performerTakeMinFree)/1e9))
				return
			}
		}
	}
	// A copy of payload whose args say automatic (jVal objects share slices).
	args := jvObj()
	for _, pair := range payload.get("args").obj {
		args.set(pair.key, pair.val)
	}
	args.set("automatic", jvBool(true))
	automatic := jvObj()
	for _, pair := range payload.obj {
		automatic.set(pair.key, pair.val)
	}
	automatic.set("args", args)
	if _, err := runTaskBody(pluginDir, automatic, sceneHooksTask, settings); err != nil {
		warnLog(fmt.Sprintf("Could not start writing scene hooks: %v", err))
	}
}

// taskSceneHooks writes hooks for the lane scenes that need one.
func taskSceneHooks(db dbx, pluginDir string, payload jVal) (jVal, error) {
	enabled, threads, err := sceneHookSettings(db)
	if err != nil {
		return jvNull(), err
	}
	if !enabled {
		return jvObj(jvKey("scene_hooks", jvBool(false))), nil
	}
	if reason := sceneHooksUnsupported(); reason != "" {
		return jvNull(), errors.New(reason)
	}
	key := llamaPlatformKey()
	todo, err := sceneHookTodo(db)
	if err != nil {
		return jvNull(), err
	}
	takeTodo, err := sceneTakeTodo(db)
	if err != nil {
		return jvNull(), err
	}
	performerTodo, err := performerTakeTodo(db)
	if err != nil {
		return jvNull(), err
	}
	if len(todo) == 0 && len(takeTodo) == 0 && len(performerTodo) == 0 {
		return jvObj(jvKey("written", jvInt(0))), nil
	}
	// Scenes with too short a description get an empty hook without the model.
	var write []sceneHookSource
	var empty []sceneHookSource
	for _, src := range todo {
		if len(strings.TrimSpace(src.details)) < sceneHookMinDetails {
			empty = append(empty, src)
		} else {
			write = append(write, src)
		}
	}
	if err := storeSceneHooks(db, empty, make([]string, len(empty))); err != nil {
		return jvNull(), err
	}
	if len(write) == 0 && len(takeTodo) == 0 && len(performerTodo) == 0 {
		return jvObj(jvKey("written", jvInt(0)), jvKey("no_premise", jvInt(int64(len(empty))))), nil
	}
	base, headers := stashConnection(payload)
	store := mlStoreDir(pluginDir, stashPluginsPath(base, headers))
	server := llamaServers[key]
	infoLog("Getting the hook model")
	progressLog(0.01)
	total := server.size + sceneHookModel.size
	shown := 0.0
	downloaded := func(received int64) { // one progress line per percent
		if fraction := 0.01 + 0.3*float64(received)/float64(total); fraction-shown >= 0.003 {
			shown = fraction
			progressLog(fraction)
		}
	}
	serverPath := bundledLlamaServer(pluginDir, server)
	if serverPath == "" {
		serverPath, err = mlEnsure(store, server, downloaded)
		if err != nil {
			return jvNull(), err
		}
	}
	modelPath, err := mlEnsure(store, sceneHookModel, func(received int64) { downloaded(server.size + received) })
	if err != nil {
		return jvNull(), err
	}
	_ = mlNote(store, "stash-curator", server, sceneHookModel)
	progressLog(0.32)
	infoLog(fmt.Sprintf("Writing hooks for %d scenes and takes for %d top picks", len(write), len(takeTodo)))
	// Hooks and takes share the bar by how many there are; performer takes,
	// a minute or two each, get the last third when there are any.
	sceneEnd := 0.99
	if len(performerTodo) > 0 {
		sceneEnd = 0.66
	}
	sceneSpan := sceneEnd - 0.32
	hookShare := sceneSpan
	if len(write)+len(takeTodo) > 0 {
		hookShare = sceneSpan * float64(len(write)) / float64(len(write)+len(takeTodo))
	}
	// Only performer takes to write: the hook model isn't needed.
	var writer *llamaServer
	if len(write)+len(takeTodo) > 0 {
		writer, err = startLlamaServer(serverPath, modelPath, threads, sceneHookContext)
		if err != nil {
			return jvNull(), err
		}
	}
	defer writer.stop()
	used, err := currentSceneHookPhrases(db)
	if err != nil {
		return jvNull(), err
	}
	started := time.Now()
	written, none := 0, 0
	var batch []sceneHookSource
	var hooks []string
	for k, src := range write {
		hook, err := writer.hook(src, used)
		if err != nil {
			return jvNull(), fmt.Errorf("scene %s: %w", src.id, err)
		}
		if hook == "" {
			none++
		} else {
			written++
		}
		batch, hooks = append(batch, src), append(hooks, hook)
		if len(batch) >= 10 || k == len(write)-1 {
			if err := storeSceneHooks(db, batch, hooks); err != nil {
				return jvNull(), err
			}
			batch, hooks = batch[:0], hooks[:0]
		}
		progressLog(0.32 + hookShare*float64(k+1)/float64(len(write)))
	}
	if len(write) > 0 {
		infoLog(fmt.Sprintf("Wrote %d hooks (%d scenes had no clean one) in %.0f s", written, none, time.Since(started).Seconds()))
	}
	started = time.Now()
	takes, noTake, err := writeSceneTakes(db, writer, takeTodo, func(k, n int) {
		progressLog(0.32 + hookShare + (sceneSpan-hookShare)*float64(k)/float64(n))
	})
	if err != nil {
		return jvNull(), err
	}
	if len(takeTodo) > 0 {
		infoLog(fmt.Sprintf("Wrote %d takes (%d picks had no clean one) in %.0f s", takes, noTake, time.Since(started).Seconds()))
	}
	result := jvObj(
		jvKey("written", jvInt(int64(written))),
		jvKey("no_hook", jvInt(int64(none))),
		jvKey("no_premise", jvInt(int64(len(empty)))),
		jvKey("takes", jvInt(int64(takes))),
		jvKey("no_take", jvInt(int64(noTake))),
	)
	if len(performerTodo) == 0 {
		return result, nil
	}
	// Performer takes run on a bigger model: one server at a time.
	writer.stop()
	ids := make([]string, len(performerTodo))
	for k, src := range performerTodo {
		ids[k] = src.id
	}
	details := performerStashDetails(base, headers, ids)
	for k := range performerTodo {
		detail, known := details[performerTodo[k].id]
		performerTodo[k].career, performerTodo[k].tpdbID, performerTodo[k].tpdbFailed = detail.career, detail.tpdbID, !known
	}
	if facts, err := performerFactSettings(db); err != nil {
		return jvNull(), err
	} else if facts {
		if performerTodo, err = addPerformerBiographies(db, base, headers, performerTodo); err != nil {
			return jvNull(), err
		}
		if len(performerTodo) == 0 {
			return result, nil
		}
	}
	if ok, free := performerTakeMemoryOK(); !ok {
		infoLog(fmt.Sprintf("Skipped performer notes: %.1f GB free, the model needs %.1f GB", float64(free)/1e9, float64(performerTakeMinFree)/1e9))
		notePerformerTakeRun(db, "memory", nil, 0, free, 0)
		result.set("performer_takes_skipped", jvStr("low_memory"))
		return result, nil
	}
	ids = ids[:0]
	for _, src := range performerTodo {
		ids = append(ids, src.id)
	}
	notePerformerTakeRun(db, "model", ids, 0, 0, 0)
	infoLog("Getting the performer notes model")
	performerModel, err := mlEnsure(store, performerTakeModel, nil)
	if err != nil {
		return jvNull(), err
	}
	_ = mlNote(store, "stash-curator", server, sceneHookModel, performerTakeModel)
	big, err := startLlamaServer(serverPath, performerModel, threads, performerTakeContext)
	if err != nil {
		return jvNull(), err
	}
	defer big.stop()
	started = time.Now()
	performers, noPerformer, err := writePerformerTakes(db, big, performerTodo, func(k, n int) {
		progressLog(sceneEnd + (0.99-sceneEnd)*float64(k)/float64(n))
	})
	if err != nil {
		return jvNull(), err
	}
	infoLog(fmt.Sprintf("Wrote notes on %d performers (nothing usable for %d) in %.0f s", performers, noPerformer, time.Since(started).Seconds()))
	result.set("performer_takes", jvInt(int64(performers)))
	result.set("no_performer_take", jvInt(int64(noPerformer)))
	return result, nil
}

// storeSceneHooks saves hooks ("" = none) keyed to the text they came from.
func storeSceneHooks(db dbx, sources []sceneHookSource, hooks []string) error {
	if len(sources) == 0 {
		return nil
	}
	return withTxn(db, func(conn *sql.Conn) error {
		for k, src := range sources {
			var hook any
			if hooks[k] != "" {
				hook = hooks[k]
			}
			if _, err := conn.ExecContext(context.Background(), `INSERT INTO scene_hook
(scene_id, details_hash, hook, writer, written_at_ms) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(scene_id) DO UPDATE SET details_hash=excluded.details_hash, hook=excluded.hook,
writer=excluded.writer, written_at_ms=excluded.written_at_ms`,
				src.id, src.hash, hook, sceneHookWriter, nowMs()); err != nil {
				return err
			}
		}
		return nil
	})
}

// llamaServer is a running llama.cpp server on a localhost port.
type llamaServer struct {
	cmd     *exec.Cmd
	base    string
	done    chan struct{} // closed once the process has exited
	exitErr error         // set before done closes
	timeout time.Duration // per request; 0 means three minutes
}

// liveLlamaServers: the servers this process started and has not stopped.
// A cancelled job ends the worker with os.Exit, which skips the task's
// deferred stop, so the exit paths stop these first (stopLlamaServers).
var liveLlamaServers = struct {
	sync.Mutex
	set map[*llamaServer]struct{}
}{set: map[*llamaServer]struct{}{}}

// trackLlamaServer starts cmd and registers it until it exits.
func trackLlamaServer(cmd *exec.Cmd) (*llamaServer, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	server := &llamaServer{cmd: cmd, done: make(chan struct{})}
	liveLlamaServers.Lock()
	liveLlamaServers.set[server] = struct{}{}
	liveLlamaServers.Unlock()
	go func() {
		server.exitErr = cmd.Wait()
		liveLlamaServers.Lock()
		delete(liveLlamaServers.set, server)
		liveLlamaServers.Unlock()
		close(server.done)
	}()
	return server, nil
}

// stopLlamaServers stops every server this process still runs; called
// right before the worker exits.
func stopLlamaServers() {
	liveLlamaServers.Lock()
	servers := make([]*llamaServer, 0, len(liveLlamaServers.set))
	for server := range liveLlamaServers.set {
		servers = append(servers, server)
	}
	liveLlamaServers.Unlock()
	for _, server := range servers {
		server.stop()
	}
}

// llamaServerArgs: one slot, a context of contextSize tokens, batches of
// 512 (a larger batch mostly buys memory), no repacked copy of the weights
// (the model stays a mapped file the system can page out), and no prompt
// cache. Every prompt is new, so cached prompts are never reused; by
// default they pile up to gigabytes over a long run.
func llamaServerArgs(modelPath string, port, threads, contextSize int) []string {
	return []string{"-m", modelPath, "--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"-t", strconv.Itoa(threads), "-c", strconv.Itoa(contextSize), "-b", "512", "-ub", "512",
		"-np", "1", "--no-repack", "--cache-ram", "0", "--jinja", "--no-webui", "--log-disable"}
}

// startLlamaServer runs the server for one batch at low priority.
func startLlamaServer(serverPath, modelPath string, threads, contextSize int) (*llamaServer, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	cmd := exec.Command(serverPath, llamaServerArgs(modelPath, port, threads, contextSize)...)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	cmd.SysProcAttr = llamaSysProcAttr()
	// A server left by a process that was killed before it could stop it.
	stopStaleLlamaServers(serverPath)
	server, err := trackLlamaServer(cmd)
	if err != nil {
		return nil, fmt.Errorf("could not start llama.cpp: %w", err)
	}
	lowerPriority(cmd.Process.Pid)
	server.base = fmt.Sprintf("http://127.0.0.1:%d", port)
	// A one-line hook takes seconds; a performer take reads ~1,500 tokens and
	// writes a paragraph, minutes on a two-thread server.
	if contextSize > sceneHookContext {
		server.timeout = 15 * time.Minute
	}
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-server.done:
			return nil, fmt.Errorf("llama.cpp stopped while loading the model: %v", server.exitErr)
		case <-time.After(500 * time.Millisecond):
		}
		resp, err := http.Get(server.base + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return server, nil
			}
		}
	}
	server.stop()
	return nil, errors.New("llama.cpp did not load the model within 3 minutes")
}

func (s *llamaServer) stop() {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return
	}
	// Windows has no interrupt to send: the server is killed there.
	if err := s.cmd.Process.Signal(os.Interrupt); err != nil {
		_ = s.cmd.Process.Kill()
	}
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.done
	}
}

const sceneHookVoice = `You write one-line hooks for scenes in the user's own legal adult video library, shown on the scene's card.
A hook captures the scene's premise as a wry, warm, human observation, the way a friend would sum it up. It finds the one funny or telling thing in the setup.
Rules:
- One line, at most 14 words.
- Use only what the title and description say. Add nothing.
- It must make sense on its own to someone who hasn't seen the scene: clear beats clever, no riddles.
- Not a summary, not a list of outfits or places, not a plot recap.
- Suggestive, not explicit: no sex acts, body parts, body fluids or how it ends. Hint at what happens; never spell it out.
- Say it plainly, in your own words; avoid stock phrases like "turns into", "unexpected", "unorthodox" or "very personal".
- Everyone is an adult: never call anyone a boy, kid, teen or child.
- No names at all, no "you", no reasons, no hype, no "enough said" style closers, no remarks about the title or description.
- Keep the focus on her; "he" is fine, but don't make the line about him.
- If there is no real premise, reply with just: none`

// sceneHookShots are worked examples: none of them from a real library.
var sceneHookShots = [][2]string{
	{"TITLE: Late Shift\nDESCRIPTION: Mia is a manager who keeps her new assistant after hours to go over his report, again. The office empties out.", "The manager whose report reviews somehow always run past closing."},
	{"TITLE: Garden Party\nDESCRIPTION: Ana's parents are away, so she throws a party. She ends up hiding from her guests in the pool house.", "Throws a party, then spends it hiding in the pool house."},
	{"TITLE: Room Service\nDESCRIPTION: Lena is a hotel maid who walks in on a guest, and instead of leaving she locks the door and they fuck until he cums on her face.", "Housekeeping, but she decides the room needs a different kind of service."},
	{"TITLE: Ana Vale 4\nDESCRIPTION: Ana Vale is back and hotter than ever in this all-new scene.", "none"},
}

var sceneHookSpace = regexp.MustCompile(`\s+`)

// hook asks for a hook up to sceneHookTries times and returns the first
// that passes sceneHookClean without leaning on a phrase other hooks already
// use often; failing that, the least repetitive clean one ("" when none is
// clean).
func (s *llamaServer) hook(src sceneHookSource, used *sceneHookPhraseCounts) (string, error) {
	details := sceneHookSpace.ReplaceAllString(strings.TrimSpace(src.details), " ")
	if len(details) > 600 {
		details = details[:600]
	}
	messages := []map[string]string{{"role": "system", "content": sceneHookVoice}}
	for _, shot := range sceneHookShots {
		messages = append(messages, map[string]string{"role": "user", "content": shot[0]}, map[string]string{"role": "assistant", "content": shot[1]})
	}
	messages = append(messages, map[string]string{"role": "user", "content": "TITLE: " + src.title + "\nDESCRIPTION: " + details})
	best, bestRepeats := "", 0
	for try := 0; try < sceneHookTries; try++ {
		text, err := s.chat(messages, int64(try+1)*7919+int64(len(src.id)))
		if err != nil {
			return "", err
		}
		if hook := sceneHookClean(text, src); hook != "" {
			repeats := used.repeats(hook)
			if repeats == 0 {
				used.add(hook)
				return hook, nil
			}
			if best == "" || repeats < bestRepeats {
				best, bestRepeats = hook, repeats
			}
			continue // leans on a phrase other hooks already use: ask again
		}
		if best == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "none") {
			return "", nil // the model sees no premise: asking again won't find one
		}
	}
	if best != "" {
		used.add(best) // the least repetitive of the tries beats no hook
	}
	return best, nil
}

func (s *llamaServer) chat(messages []map[string]string, seed int64) (string, error) {
	return s.chatWith(messages, seed, 40)
}

func (s *llamaServer) chatWith(messages []map[string]string, seed int64, maxTokens int) (string, error) {
	return s.complete(map[string]any{
		"messages": messages, "temperature": 0.8, "top_p": 0.9, "max_tokens": maxTokens, "seed": seed,
	})
}

// complete asks for one answer to a whole chat request.
func (s *llamaServer) complete(request map[string]any) (string, error) {
	body, _ := json.Marshal(request)
	timeout := s.timeout
	if timeout == 0 {
		timeout = 3 * time.Minute
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Post(s.base+"/v1/chat/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("llama.cpp answered HTTP %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", errors.New("llama.cpp returned no answer")
	}
	return out.Choices[0].Message.Content, nil
}

var (
	sceneHookExplicit = regexp.MustCompile(`(?i)\b(cum\w*|facial|cock|dick|pussy|anal|blow ?jobs?|fuck\w*|creampie|squirt\w*|tits|boob\w*|orgasm\w*|sperm|load|deepthroat\w*|sloppy|messy|rail\w*|pound\w*|suck\w*|phallus|stains?|face[- ]?fu\w*|horny|naked|nud\w+|breasts?|oral|bbc|bwc|gang ?bang\w*|dp|screw\w*)\b`)
	// Everyone in the library is an adult; a hook never suggests otherwise.
	sceneHookMinor = regexp.MustCompile(`(?i)(\d+[- ]years?[- ]old|\b(?:boys?|little girls?|young girls?|kids?|child\w*|minors?|underage|teen(?:s|age\w*)?|schoolgirls?|babysit\w*)\b)`)
	// Stock phrases: fine now and then, mechanical on every card; see sceneHookPhrases.
	sceneHookStock = regexp.MustCompile(`(?i)\b(unorthodox|unexpected\w*|unconventional|unlikel\w+|very personal|personal (touch|turn|one|lesson|session)|intimate\w*|turns? into|turned into|takes? an? [\w, -]*turn|(a|the) (very |whole )?different kind|new kind of|things get|a little too|a whole lot|sparks?)\b`)
	// The model declining, or talking about itself, is not a hook.
	sceneHookRefusal = regexp.MustCompile(`(?i)^(i |i'|i’|sorry|as an ai|i cannot|unfortunately)`)
	// A hook is about the scene, not about its text.
	sceneHookMeta = regexp.MustCompile(`(?i)\b(title|description|scene|video|you\w*)\b`)
	sceneHookHim  = map[string]bool{"he": true, "him": true, "his": true}
	// Words that bring her into a line that says "he".
	sceneHookHer     = map[string]bool{}
	sceneHookCapital = regexp.MustCompile(`\b[A-Z][a-z]{2,}\b`)
	sceneHookWord    = regexp.MustCompile(`[A-Za-z]+`)
	// Capitalised words that start sentences, not names.
	sceneHookNotNames = map[string]bool{}
)

func init() {
	for _, w := range strings.Fields("she her herself woman women girl girls wife wives mom stepmom lady ladies stepsister stepsisters girlfriend bride blonde brunette redhead nurse seductress cougar cougars maid mistress actress stepdaughter daughter sister aunt milf housewife secretary babe queen princess") {
		sceneHookHer[w] = true
	}
	for _, w := range strings.Fields("The She They This That But And When While After Before Once Then What Why How Who Her His Their Its Our Your You Are Was Were Today Now One Two Three Not All Every Some Just") {
		sceneHookNotNames[w] = true
	}
}

// sceneHookClean returns the hook on the first line of text, or "" when it
// breaks a rule the prompt asks for: too long, explicit, or naming anyone
// (a performer, or a word the description only ever capitalises).
func sceneHookClean(text string, src sceneHookSource) string {
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(text), "\n", 2)[0])
	line = strings.Trim(line, "\"“”' ")
	if line == "" || strings.HasPrefix(strings.ToLower(line), "none") {
		return ""
	}
	if len(strings.Fields(line)) > sceneHookMaxWords || sceneHookExplicit.MatchString(line) ||
		sceneHookMinor.MatchString(line) || sceneHookMeta.MatchString(line) || sceneHookRefusal.MatchString(line) {
		return ""
	}
	// About him alone: "he" without her.
	him, her := false, false
	for _, word := range sceneHookWord.FindAllString(strings.ToLower(line), -1) {
		him = him || sceneHookHim[word]
		her = her || sceneHookHer[word]
	}
	if him && !her {
		return ""
	}
	names := map[string]bool{}
	for _, name := range src.names {
		for _, part := range strings.Fields(name) {
			if len(part) > 2 {
				names[part] = true
			}
		}
	}
	text = src.title + " " + src.details
	written := map[string]bool{} // words the text also writes in lower case
	for _, word := range sceneHookWord.FindAllString(text, -1) {
		if word == strings.ToLower(word) {
			written[word] = true
		}
	}
	for _, word := range sceneHookCapital.FindAllString(text, -1) {
		if !sceneHookNotNames[word] && !written[strings.ToLower(word)] {
			names[word] = true
		}
	}
	for _, word := range sceneHookWord.FindAllString(line, -1) {
		if names[word] {
			return ""
		}
	}
	return line
}

// opGetSceneHooks returns the stored hooks for scene_ids (up to 200) that
// are still current for each scene's title and description.
func opGetSceneHooks(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_scene_hooks", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		ids := payload.get("args").get("scene_ids")
		if ids.kind != jArr || len(ids.arr) > 200 {
			return jvNull(), errors.New("scene_ids must be a list of at most 200 ids")
		}
		enabled, _, err := sceneHookSettings(db)
		if err != nil {
			return jvNull(), err
		}
		hooks, takes := jvObj(), jvObj()
		if enabled {
			ids2 := make([]string, len(ids.arr))
			for k, item := range ids.arr {
				ids2[k] = item.asString()
			}
			current, err := currentSceneHooks(db, ids2)
			if err != nil {
				return jvNull(), err
			}
			if err := noteSceneHookHorizon(db, ids2); err != nil {
				warnLog(fmt.Sprintf("Could not note how far the lanes were scrolled: %v", err))
			}
			currentTakes, err := currentSceneTakes(db, ids2)
			if err != nil {
				return jvNull(), err
			}
			for _, id := range ids2 {
				if take, ok := currentTakes[id]; ok {
					takes.set(id, jvStr(take))
				}
			}
			for _, id := range ids2 {
				if hook, ok := current[id]; ok {
					hooks.set(id, jvStr(hook))
				}
			}
		}
		return jvObj(
			jvKey("schema_version", jvInt(apiSchemaVersion)),
			jvKey("enabled", jvBool(enabled)),
			jvKey("supported", jvBool(sceneHooksUnsupported() == "")),
			jvKey("hooks", hooks),
			jvKey("takes", takes),
		), nil
	})
}

// noteSceneHookHorizon records, per lane, the furthest position among the
// scenes a page asked hooks for, so the writer can stay ahead of scrolling.
func noteSceneHookHorizon(db dbx, ids []string) error {
	modelID, err := currentModelID(db)
	if err != nil || modelID == "" || len(ids) == 0 {
		return err
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := []any{modelID}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := db.Query(`SELECT lane, max(position) FROM model_lane_order
WHERE model_id = ? AND scene_id IN (`+marks+`) GROUP BY lane`, args...)
	if err != nil {
		return err
	}
	deepest := map[string]int64{}
	for rows.Next() {
		var lane string
		var position int64
		if err := rows.Scan(&lane, &position); err != nil {
			rows.Close()
			return err
		}
		if position+sceneHookAhead > sceneHookLanePositions {
			deepest[lane] = min(position, sceneHookHorizonMax)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(deepest) == 0 {
		return err
	}
	return withTxn(db, func(conn *sql.Conn) error {
		for lane, position := range deepest {
			if _, err := conn.ExecContext(context.Background(), `INSERT INTO scene_hook_horizon(model_id, lane, position, seen_at_ms)
VALUES (?, ?, ?, ?) ON CONFLICT(model_id, lane) DO UPDATE SET position=excluded.position, seen_at_ms=excluded.seen_at_ms
WHERE excluded.position > scene_hook_horizon.position`, modelID, lane, position, nowMs()); err != nil {
				return err
			}
		}
		return nil
	})
}

// currentSceneHooks returns the stored hooks of ids that are still current
// for each scene's title and description (and the writer).
func currentSceneHooks(db dbx, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		var title, details, hash string
		var hook sql.NullString
		err := db.QueryRow(`SELECT coalesce(s.title, ''), coalesce(s.details, ''), h.details_hash, h.hook
FROM scene_hook h JOIN source_scene s ON s.scene_id = h.scene_id WHERE h.scene_id = ?`, id).Scan(&title, &details, &hash, &hook)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		if hook.Valid && hash == sceneHookHash(title, details) {
			out[id] = hook.String
		}
	}
	return out, nil
}

// sceneHookPhraseCounts counts the phrases hooks use, so one phrase doesn't
// end up on card after card: a known stock phrase, or any three words in a
// row. A phrase is fine until about one hook in forty uses it.
type sceneHookPhraseCounts struct {
	count map[string]int
	hooks int
}

func sceneHookPhrases(hook string) []string {
	lower := strings.ToLower(hook)
	var out []string
	for _, m := range sceneHookStock.FindAllString(lower, -1) {
		out = append(out, m)
	}
	words := sceneHookWord.FindAllString(lower, -1)
	for k := 0; k+3 <= len(words); k++ {
		out = append(out, strings.Join(words[k:k+3], " "))
	}
	return out
}

func (c *sceneHookPhraseCounts) add(hook string) {
	if c.count == nil {
		c.count = map[string]int{}
	}
	c.hooks++
	for _, p := range sceneHookPhrases(hook) {
		c.count[p]++
	}
}

// repeats counts the phrases of hook that are already common.
func (c *sceneHookPhraseCounts) repeats(hook string) int {
	limit := max(2, c.hooks/40)
	n := 0
	for _, p := range sceneHookPhrases(hook) {
		if c.count[p] >= limit {
			n++
		}
	}
	return n
}

// currentSceneHookPhrases counts the phrases of the hooks already written by
// this writer.
func currentSceneHookPhrases(db dbx) (*sceneHookPhraseCounts, error) {
	used := &sceneHookPhraseCounts{}
	rows, err := db.Query(`SELECT hook FROM scene_hook WHERE hook IS NOT NULL AND writer = ?`, sceneHookWriter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hook string
		if err := rows.Scan(&hook); err != nil {
			return nil, err
		}
		used.add(hook)
	}
	return used, rows.Err()
}
