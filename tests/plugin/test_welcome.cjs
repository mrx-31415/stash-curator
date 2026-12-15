const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");
const store = new Map();
const context = {
  React: {
    createElement: (type, props, ...children) => ({ type, props: props || {}, children: children.flat() }),
    useState: (initial) => [typeof initial === "function" ? initial() : initial, () => {}],
    useEffect: () => {}, useRef: (value) => ({ current: value }), useMemo: (fn) => fn(), useCallback: (fn) => fn,
  },
  localStorage: { getItem: (key) => store.get(key) ?? null, setItem: (key, value) => store.set(key, String(value)) },
  reducedMotion: () => true, Date, Math, Number, String, Array,
  Button: "Button", FontAwesomeIcon: "icon", faPlay: "play", faClone: "clone", faMoon: "moon", faSun: "sun", faThumbsUp: "up", faThumbsDown: "down",
  laneByValue: new Map([["best_bets", { label: "Best Bets" }]]), formatAppealValue: (value) => Number(value).toFixed(2), clamp01: (value) => Math.max(0, Math.min(1, Number(value) || 0)),
  useQualifiedImpression: () => {}, rememberRecommendationOrigin: () => {}, announcePageChatHover: () => {}, keepPreviewMuted: () => {},
  CARD_LEAVE_MS: 340, CARD_ENTER_STAGGER_MAX: 11, MovementBadge: "MovementBadge",
  formatTimeAgo: () => "3 days ago", cardReason: () => ({ teaser: "Matches your preference for Outdoor." }), useSceneHook: () => "", useSceneTake: () => "",
  operation: async () => ({}),
};
vm.runInNewContext(source.slice(source.indexOf("  // Welcome back: what is new since the last visit"), source.indexOf("  // Placeholder cards that shimmer while a lane loads")), context);
const text = (node) => typeof node === "string" || typeof node === "number" ? String(node) : (node?.children || []).map(text).join("");
const all = (node) => (node && typeof node === "object" ? [node, ...(node.children || []).flatMap(all)] : []);
const expand = (node) => {
  if (!node || typeof node !== "object") return node;
  if (typeof node.type === "function") return expand(node.type(node.props));
  return { ...node, children: node.children.map(expand) };
};

// Minutes per local day, Curator sessions only, oldest day first.
const now = new Date(2026, 10, 27, 20, 0).getTime();
const today = new Date(2026, 10, 27).getTime();
const days = context.recapDays([
  { started_at_ms: today + 3600000, seconds: 600, curator: true },
  { started_at_ms: today + 7200000, seconds: 300, curator: true },
  { started_at_ms: today - 86400000 + 1000, seconds: 1200, curator: true },
  { started_at_ms: today + 1000, seconds: 9999, curator: false },
  { started_at_ms: today - 30 * 86400000, seconds: 600, curator: true },
], now);
assert.equal(days.length, 7);
assert.equal(days[6].minutes, 15);
assert.equal(days[5].minutes, 20);
assert.equal(days.slice(0, 5).reduce((sum, day) => sum + day.minutes, 0), 0, "older sessions fall outside the week");

// Tiles only for what changed.
const tiles = context.welcomeTiles({ new_scenes: 3, whisparr_landed: 0, model_updates: 1 });
assert.deepEqual(tiles.map((tile) => tile.key).join(), "new,model");
assert.equal(context.welcomeTiles(null).length, 0);
// The week key is the local Monday.
assert.equal(new Date(Number(context.recapWeekKey(now))).getDay(), 1);

// The previous visit is read once per page load and replaced with now.
store.set("stash-curator:last-visit:v1", String(now - 3 * 86400000));
assert.equal(context.welcomePrevious(), now - 3 * 86400000);
assert.ok(Number(store.get("stash-curator:last-visit:v1")) > Date.now() - 5000);
assert.equal(context.welcomePrevious(), now - 3 * 86400000, "a remount keeps the first reading");

// The recap reads as a sentence, charts the week and lists what was learned.
const recap = { picks_watched: 6, rated_well: 4, sessions: [], best_find: { scene_id: "9", title: "New find", studio: "Studio C" }, learned: { feedback: 3, answers: 9, tags: [{ tag_id: "1", name: "Outdoor", value: 1 }, { tag_id: "2", name: "Long take", value: -0.5 }] } };
const view = expand(context.WeeklyRecap({ recap, now, onHide: () => {} }));
assert.match(text(view), /You watched 6 Curator picks and rated 4 of them well\./);
assert.match(text(view), /Best find: New find from Studio C/);
assert.match(text(view), /Curator learned 12 things/);
const chips = all(view).filter((node) => /curator-recap-chip /.test(node.props?.className || ""));
assert.deepEqual(chips.map((chip) => chip.props.className.split(" ")[1]).join(), "is-up,is-down");
assert.equal(all(view).filter((node) => node.props?.className === "curator-recap-day").length, 7);

// Tonight's pick is the single top scene with a reason; nothing to page through.
const items = [{ scene_id: "1" }, { scene_id: "2" }];
const scenes = new Map([["1", { title: "First", studio: { name: "Studio A" } }]]);
const pick = context.TonightsPick({ item: items[0], scenes });
assert.match(text(pick), /First/);
assert.match(text(pick), /Matches your preference for Outdoor\./);
assert.doesNotMatch(text(pick), / of \d/);
assert.ok(!all(pick).some((node) => /Deal again/.test(text(node))));
assert.ok(all(pick).some((node) => /\bscene-card\b/.test(node.props?.className || "")), "the image follows the SFW card contract");
const section = all(pick).find((node) => /\bcard-section\b/.test(node.props?.className || ""));
assert.ok(!all(section).some((node) => node.props?.href && /\bbtn\b/.test(node.props.className || "")), "controls stay outside the SFW-blurred card-section");
assert.equal(pick.props.style.gridColumn, "span 1", "one column until the grid has been measured");
assert.equal(context.TonightsPick({ item: items[0], scenes, sleek: true }).props.style.gridRow, undefined, "two rows only once the sleek grid has three columns");

// Sleek cards: text on the image, reactions outside the SFW-blurred section,
// and the performers ready to replace the meta line on hover.
const sleekScene = { title: "Golden Hour", date: "2026-11-14", studio: { name: "Studio N" }, performers: [{ name: "Performer A" }, { name: "Performer B" }], files: [{ duration: 2040 }], resume_time: 510, paths: { screenshot: "/shot.jpg", preview: "/preview.mp4" } };
const sleekCard = expand(context.SleekCard({ item: { scene_id: "7", source_lane: "best_bets", appeal: 0.87, impression_id: "i" }, scene: sleekScene, slate: {} }));
assert.ok(all(sleekCard).some((node) => node.props?.className === "curator-sleek-actions-more"), "desktop hover offers the details sheet too");
assert.match(sleekCard.props.className, /\bscene-card\b/);
assert.ok(all(sleekCard).some((node) => node.props?.className === "scene-card-image"));
const sleekSection = all(sleekCard).find((node) => /\bcard-section\b/.test(node.props?.className || ""));
assert.ok(all(sleekSection).some((node) => node.props?.className === "card-section-title" && text(node) === "Golden Hour"));
assert.ok(!all(sleekSection).some((node) => node.type === "Button"), "reactions stay outside the SFW-blurred card-section");
const reactions = expand(all(sleekCard).find((node) => node.props?.className === "curator-sleek-actions"));
assert.deepEqual(all(reactions).filter((node) => node.type === "Button").map((node) => node.props["aria-label"]), ["Useful", "Not for me", "Not now"]);
assert.match(text(sleekSection), /Studio N · .*2026 · 34 min/);
assert.match(text(sleekSection), /Performer A, Performer B/);
// The reason waits in the lane chip (a Why button), not in a row of the card.
assert.doesNotMatch(text(sleekSection), /Matches your preference for Outdoor\./);
const whyChip = all(sleekCard).find((node) => node.props?.className === "curator-sleek-badge-why");
assert.match(whyChip.props["aria-label"], /Why this\? Matches your preference for Outdoor\./);
assert.match(text(whyChip), /Best Bets/);
assert.equal(all(sleekSection).find((node) => node.props?.className === "curator-sleek-names").children.join(""), "Performer A, Performer B");
// A written take (why the scene is good) takes the reason's place in the chip.
context.useSceneTake = () => "Performer A plays the host with real warmth.";
const takenCard = expand(context.SleekCard({ item: { scene_id: "7", source_lane: "best_bets", appeal: 0.87, impression_id: "i" }, scene: sleekScene, slate: {} }));
const takenChip = all(takenCard).find((node) => node.props?.className === "curator-sleek-badge-why");
assert.match(takenChip.props["aria-label"], /Why this\? Performer A plays the host with real warmth\./);
context.useSceneTake = () => "";
assert.equal(all(sleekCard).find((node) => node.props?.className === "curator-sleek-progress").props.style.width, "25%");
// Find's frame keeps the meta line and gives the performers their own line.
const kept = expand(context.SleekFrame({ title: "T", meta: "Studio X · Oct 3, 2026", people: "Performer A", keepMeta: true }));
const keptLines = all(kept).filter((node) => /curator-sleek-meta/.test(node.props?.className || ""));
assert.deepEqual(keptLines.map((node) => [node.props.className, text(node)]), [["curator-sleek-meta is-kept", "Studio X · Oct 3, 2026"], ["curator-sleek-meta curator-sleek-people", "Performer A"]]);

// Welcome back is one line: since-last-visit counts, the week (collapsed),
// and the pick only where there is no card grid.
vm.runInContext(`welcomeSession.recap = ${JSON.stringify({ now_ms: now, since: { new_scenes: 38, whisparr_landed: 4, model_updates: 0 }, ...recap })}; welcomeSession.fetchedAt = Date.now();`, context);
store.set("stash-curator:recap-hidden-week:v1", "");
const line = (props) => expand(context.WelcomeBack({ items, scenes, ...props }));
const cardsView = line({});
const strip = all(cardsView).find((node) => node.props?.className === "curator-welcome-line");
assert.ok(strip, "one welcome line");
assert.match(text(strip), /Welcome back\. Since 3 days ago:/);
assert.match(text(strip), /38 new scenes/);
assert.match(text(strip), /4 from Whisparr/);
assert.match(text(strip), /This week: 6 picks, 4 rated well/);
assert.ok(!all(cardsView).some((node) => /curator-recap /.test(`${node.props?.className} `)), "the full recap waits for a click");
assert.ok(!/First/.test(text(cardsView)), "the card grid carries the pick");
assert.match(text(line({ pick: true })), /pick: First/);
