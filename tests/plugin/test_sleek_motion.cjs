const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

// Slideshow reads Stash's sprite sheet through its thumbnails VTT, picks
// frames from across the scene, and animates only cards that are on screen.
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");
let observed = null;
const context = {
  window: {
    localStorage: { getItem: () => null, setItem: () => {} },
    IntersectionObserver: class { constructor(fn) { observed = fn; } observe() {} unobserve() {} },
    addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {},
  },
  Event: class {},
  React: { useState: (v) => [typeof v === "function" ? v() : v, () => {}], useEffect: () => {}, useMemo: (fn) => fn() },
  Math, Number, String, WALL_CAP: 2,
};
vm.runInNewContext(source.slice(source.indexOf("  // Display preferences, shared"), source.indexOf("  function SleekFrame({")), context);

// A 3 × 2 sheet of 160 × 90 frames, as Stash writes it.
const vtt = ["WEBVTT", ""];
for (let i = 0; i < 6; i += 1) vtt.push(`00:00:0${i}.000 --> 00:00:0${i + 1}.000`, `abc_sprite.jpg#xywh=${(i % 3) * 160},${Math.floor(i / 3) * 90},160,90`, "");
const sheet = context.parseSpriteVtt(vtt.join("\n"));
assert.equal(sheet.frames.length, 6);
assert.equal(sheet.width, 480);
assert.equal(sheet.height, 180);
assert.equal(context.parseSpriteVtt("WEBVTT\n"), null, "no sprite, no slideshow");

// The last frame sits in the bottom-right corner of the sheet.
const style = context.spriteFrameStyle({ ...sheet, image: "/s.jpg" }, sheet.frames[5]);
assert.equal(style.backgroundSize, "300% 200%");
assert.equal(style.backgroundPosition, "100% 100%");
assert.equal(style.aspectRatio, "160 / 90");

// Six frames spread across a long scene, skipping the very start and end.
const long = { frames: Array.from({ length: 81 }, (_, i) => ({ i })) };
const picked = context.slideshowFrames(long).map((frame) => frame.i);
assert.equal(picked.length, 6);
assert.ok(picked[0] > 0 && picked.at(-1) < 80, picked.join());
assert.equal([...picked].sort((a, b) => a - b).join(), picked.join(), "in scene order");

// One observer for all cards: each hears only about itself.
const seen = new Map();
const a = {}; const b = {};
const sleekVisibility = vm.runInContext("sleekVisibility", context);
sleekVisibility.register(a, (value) => seen.set("a", value));
sleekVisibility.register(b, (value) => seen.set("b", value));
observed([{ target: a, isIntersecting: true }, { target: b, isIntersecting: false }]);
assert.equal(JSON.stringify([...seen]), JSON.stringify([["a", true], ["b", false]]));
// Motion "All" plays at most WALL_CAP previews; a waiting card starts when
// a playing one leaves the screen.
const videoSlots = vm.runInContext("videoSlots", context);
const granted = [];
const releases = [0, 1, 2].map((i) => videoSlots.request(() => granted.push(i)));
assert.equal(granted.join(), "0,1");
assert.equal(videoSlots.waiting, 1);
releases[0]();
assert.equal(granted.join(), "0,1,2", "the waiting card takes the freed slot");
releases[1](); releases[2]();
assert.equal(videoSlots.playing, 0);

// Pace defaults to medium; unknown stored values fall back.
assert.equal(context.readDisplayPref("pace"), "medium");
assert.equal(context.readDisplayPref("slides"), "fade");
assert.equal(context.readDisplayPref("text"), "card");
// Preview frames: one moment per 0.75 s clip, taken from the clip's middle
// (or its start, for Live, which then plays the clip).
const moments = context.previewMoments(9.27);
assert.equal(moments.length, 12);
assert.ok(Math.abs(moments[0].start - 9.27 / 24) < 1e-9);
assert.ok(Math.abs(moments.at(-1).end - 9.27) < 1e-9);
assert.equal(context.previewMoments(9.27, true)[0].start, 0);
assert.equal(context.previewMoments(NaN).length, 0);
assert.equal(context.previewMoments(0.2).length, 1, "a very short preview still has one moment");
console.log("Sleek slideshow checks passed");
