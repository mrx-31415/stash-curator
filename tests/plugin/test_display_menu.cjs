const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

// One Display menu on every page: view choices plus the card size, which is
// shared through storage and a window event so Recommendations and Find agree.
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");
const storage = new Map();
const listeners = new Map();
let state = [];
let cursor = 0;
let calm = false;
const context = {
  window: {
    localStorage: { getItem: (key) => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, String(value)) },
    addEventListener: (name, fn) => listeners.set(name, fn),
    removeEventListener: (name) => listeners.delete(name),
    dispatchEvent: (event) => listeners.get(event.type)?.(event),
  },
  Event: class { constructor(type) { this.type = type; } },
  React: {
    createElement: (type, props, ...children) => ({ type, props: props || {}, children: children.flat() }),
    useState(initial) {
      const index = cursor++;
      if (!(index in state)) state[index] = typeof initial === "function" ? initial() : initial;
      return [state[index], (value) => { state[index] = value; }];
    },
    useEffect: (fn) => fn(),
    useRef: (value) => ({ current: value }),
  },
  FontAwesomeIcon: "icon", faThLarge: "th",
  requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame: () => {},
  reducedMotion: () => calm,
  Number, String,
};
// The constants come from the plugin itself: the storage key was once used
// without being defined, which silently broke saving the size.
vm.runInNewContext(source.slice(source.indexOf("  // The width of every grid cell (rem)"), source.indexOf("  const CARD_SIZE_STORAGE_KEY")) + source.slice(source.indexOf("  const CARD_SIZE_STORAGE_KEY"), source.indexOf("\n", source.indexOf("  const CARD_SIZE_STORAGE_KEY"))), context);
vm.runInContext("globalThis.CARD_SIZE_STORAGE_KEY = CARD_SIZE_STORAGE_KEY; globalThis.CARD_SIZE_DEFAULT = CARD_SIZE_DEFAULT;", context);
const labels = source.indexOf("  // Shown names;");
vm.runInNewContext(source.slice(labels, source.indexOf("\n", source.indexOf("  function viewLabel(")) + 1), context);
assert.equal(context.viewLabel("sleek"), "Gallery");
assert.equal(context.viewLabel("cards"), "Detailed");
vm.runInNewContext(source.slice(source.indexOf("  // Display preferences, shared"), source.indexOf("  // Which Sleek cards are on screen")), context);
vm.runInNewContext(source.slice(source.indexOf("  // Card size: one width for every grid and view"), source.indexOf("  function ThumbnailTile(")), context);
const render = (fn) => { cursor = 0; return fn(); };

assert.equal(context.readCardSize(), 14, "the default size");
storage.set(context.CARD_SIZE_STORAGE_KEY, "99");
assert.equal(context.readCardSize(), 14, "an out-of-range value falls back");

// The menu always ends with the size slider.
const menu = context.DisplayMenu({ view: "sleek", diversityEnabled: null, children: ["selector"] });
const options = menu.children.find((node) => node.props?.className === "curator-display-options");
assert.equal(options.children.at(-1).type, context.DisplaySize);
assert.match(JSON.stringify(menu.children[0]), /Gallery/);

// Moving the slider stores the size and tells the other pages.
let heard = 0;
const slider = render(() => context.DisplaySize());
listeners.set("stash-curator:card-size", () => { heard += 1; });
slider.children.find((node) => node.type === "input").props.onChange({ target: { value: "18" } });
assert.equal(storage.get(context.CARD_SIZE_STORAGE_KEY), "18");
assert.equal(heard, 1);
assert.equal(context.readCardSize(), 18);

// Motion applies to Gallery and Detailed; Gallery adds Text and Hover; the
// slideshow's Slides and Pace show only while Slideshow is on.
const rows = (view) => {
  const shown = render(() => context.DisplayMenu({ view, diversityEnabled: null, children: [] }));
  return shown.children.find((node) => node.props?.className === "curator-display-options").children
    .filter((node) => node && node.type === context.DisplayChoice).map((node) => node.props.name).join();
};
assert.equal(rows("sleek"), "text,motion,hover");
assert.equal(rows("cards"), "motion");
assert.equal(rows("deck"), "");
storage.set("stash-curator:motion:v1", "slideshow");
state = [];
assert.equal(rows("sleek"), "text,motion,slides,pace,hover");
assert.equal(rows("cards"), "motion,slides,pace");
// With the device asking for reduced motion, the chosen Motion still runs
// and the menu says why the slides no longer fade.
const note = () => JSON.stringify(render(() => context.DisplayMenu({ view: "sleek", diversityEnabled: null, children: [] }))).includes("reduced motion");
assert.equal(note(), false);
calm = true;
assert.equal(note(), true);
// On a phone the size picks the column count: 1 at the largest, 4 at the smallest.
assert.equal([10, 11, 12, 13, 14, 19, 20, 24].map((size) => context.phoneColumns(size)).join(), "4,4,3,3,2,2,1,1");
console.log("Display menu size checks passed");
