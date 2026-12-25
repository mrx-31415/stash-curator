const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");

// A hook-light React: one component instance at a time, effects run at once.
// The button's ref already points at the rendered button, as after a commit.
let refs, states, effects, cleanups, mounted;
const React = {
  createElement: (type, props, ...children) => ({ type, props: props || {}, children }),
  useRef: (value) => { refs.push({ current: refs.length === 0 ? mounted : value }); return refs[refs.length - 1]; },
  useState: (initial) => {
    const value = typeof initial === "function" ? initial() : initial;
    states.push(value);
    return [value, () => {}];
  },
  useEffect: (effect) => { effects.push(effect); },
};
let saved;
let savedOneLane;
const localStorage = {
  getItem: (key) => (key === "curator-preview-audio" ? saved : savedOneLane),
  setItem(key, value) { if (key === "curator-preview-audio") saved = value; else savedOneLane = value; },
};
const context = { React, localStorage, FontAwesomeIcon: "icon", faVolumeHigh: "on", faVolumeXmark: "off", Boolean, Set };
vm.createContext(context);
vm.runInContext(source.slice(source.indexOf("  function keepPreviewMuted("), source.indexOf("  // Example clip size")), context);
const { keepPreviewMuted, PreviewSoundButton } = context;
const previewSound = vm.runInContext("previewSound", context);

function video() {
  const listeners = {};
  return {
    muted: false, defaultMuted: false, plays: 0,
    addEventListener(name, listener) { (listeners[name] ||= []).push(listener); },
    removeEventListener(name, listener) { listeners[name] = (listeners[name] || []).filter((fn) => fn !== listener); },
    fire(name, pointerType = "mouse") { (listeners[name] || []).forEach((listener) => listener({ pointerType })); },
    play() { this.plays++; return Promise.resolve(); },
    load() { this.loads = (this.loads || 0) + 1; },
  };
}
function render(clip, slot) {
  refs = []; states = []; effects = [];
  mounted = { parentElement: { ...video(), querySelector: () => clip } };
  const element = PreviewSoundButton({ slot });
  cleanups = effects.map((effect) => effect()).filter(Boolean);
  return element;
}
const click = (element) => element.props.onClick({ preventDefault() { this.prevented = true; }, stopPropagation() {} });

// Clips start and stay silent, even when something outside unmutes them.
const first = video(), second = video();
keepPreviewMuted(first);
keepPreviewMuted(second);
assert.equal(first.muted, true);
first.muted = false;
first.fire("volumechange");
assert.equal(first.muted, true);

// The speaker gives one clip sound; Stash's SFW switch can't take it away.
let button = render(first);
assert.equal(button.props["aria-pressed"], false);
click(button);
assert.deepEqual([...previewSound.active.keys()], [first]);
assert.equal(first.muted, false);
assert.equal(first.plays, 1, "a paused clip starts playing");
first.fire("play");
first.fire("volumechange");
assert.equal(first.muted, false);
assert.equal(render(first).props["aria-pressed"], true);
assert.equal(render(first).props.className, "curator-preview-sound is-on");

// Sound on another clip mutes the first.
click(render(second));
assert.deepEqual([...previewSound.active.keys()], [second]);
assert.equal(first.muted, true);
assert.equal(second.muted, false);
first.fire("volumechange");
assert.equal(first.muted, true);

// Clicking again mutes it; a clip that leaves takes its sound with it.
click(render(second));
assert.equal(previewSound.active.size, 0);
assert.equal(second.muted, true);
click(render(first));
cleanups.forEach((cleanup) => cleanup());
assert.equal(previewSound.active.size, 0);
assert.equal(first.muted, true);

// Remember follows the next round until the user mutes a clip.
context.SettingsField = "field";
vm.runInContext(source.slice(source.indexOf("  function PreviewAudioSetting("), source.indexOf("  function RouletteAnimationSetting(")), context);
const choose = context.PreviewAudioSetting().props.onSave;
const oneLane = context.PreviewLanesSetting().props.onSave;
choose("remember");
click(render(first));
assert.equal(saved, "remember,preview");
cleanups.forEach((cleanup) => cleanup());
second.paused = true;
render(second);
assert.equal(second.muted, true);
second.paused = false;
second.fire("playing");
assert.deepEqual([...previewSound.active.keys()], [second]);
render(first);
assert.equal(first.muted, true);
click(render(second));
assert.equal(saved, "remember");
render(first);
assert.equal(previewSound.active.size, 0);

// Each lane restores independently, even if the right clip loads first.
click(render(first, "left"));
const removeFirst = cleanups;
click(render(second, "right"));
assert.equal(saved, "remember,left,right");
first.fire("volumechange");
assert.equal(first.muted, false);
assert.equal(second.muted, false);
removeFirst.forEach((cleanup) => cleanup());
assert.equal(second.muted, false);
cleanups.forEach((cleanup) => cleanup());
// Taps the clips hear about, and whether the browser still counts the last one.
const taps = {};
context.navigator = { userActivation: { isActive: false } };
context.document = { addEventListener(name, listener) { taps[name] = listener; } };
let intersect;
context.IntersectionObserver = class {
  constructor(callback) { intersect = callback; }
  observe() {}
};
React.useCallback = (fn) => fn;
vm.runInContext(source.slice(source.indexOf("  const matchupClipVisibility"), source.indexOf("  // Stash answers a marker preview")), context);
const next = [video(), video(), video()];
next.forEach((clip, index) => {
  const slot = index === 2 ? "right" : "left";
  render(clip, slot);
  const card = context.MatchupClip({ example: index, slot });
  card.children.find((child) => child.type === "video").props.ref(clip);
});
const visible = (index, intersectionRatio) => ({ target: next[index], intersectionRatio, isIntersecting: true });
intersect([visible(2, 1), visible(0, 1), visible(1, 0.1)]);
assert.deepEqual(next.map((clip) => clip.muted), [false, true, false]);
intersect([visible(1, 0.8), visible(0, 0.2)]);
assert.deepEqual(next.map((clip) => clip.muted), [true, false, false]);
intersect([visible(0, 1), visible(1, 0)]);
assert.deepEqual(next.map((clip) => clip.muted), [false, true, false]);
click(render(next[0], "left"));
assert.equal(saved, "remember,right");
intersect([visible(0, 0), visible(1, 1)]);
assert.deepEqual(next.map((clip) => clip.muted), [true, true, false]);

choose("hover");
assert.equal(next[2].muted, true);
render(first, "left");
const left = mounted.parentElement;
left.fire("pointerenter", "touch");
assert.equal(first.muted, true);
left.fire("pointerenter");
assert.equal(first.muted, false);
render(second, "right");
const right = mounted.parentElement;
right.fire("pointerenter");
left.fire("pointerleave");
assert.deepEqual([...previewSound.active.keys()], [second]);
right.fire("pointerleave");
assert.equal(second.muted, true);
cleanups.forEach((cleanup) => cleanup());
right.fire("pointerenter");
assert.equal(previewSound.active.size, 0);

// A sideways swipe picks the lane sound follows; a page scroll doesn't.
vm.runInContext(source.slice(source.indexOf("  function matchupSwipe("), source.indexOf("  function MatchupSide(")), context);
const lanes = { left: context.matchupSwipe("left"), right: context.matchupSwipe("right") };
function swipe(slot, clip, dx, dy) {
  const at = (x, y) => ({
    touches: [{ clientX: x, clientY: y }],
    target: { closest: () => ({ querySelector: () => clip }) },
    currentTarget: { querySelectorAll: () => [clip] },
  });
  lanes[slot].onTouchStart(at(100, 100));
  lanes[slot].onTouchMove(at(100 + dx, 100 + dy));
}
const aloud = () => next.map((clip) => !clip.muted);
oneLane(true);
assert.equal(savedOneLane, "true");
intersect([visible(0, 1), visible(1, 0), visible(2, 1)]);
swipe("left", next[0], 5, 60);
assert.deepEqual(aloud(), [false, false, false]);
swipe("left", next[0], -60, 5);
assert.deepEqual(aloud(), [true, false, false]);
intersect([visible(1, 1), visible(0, 0)]);
assert.deepEqual(aloud(), [false, true, false], "sound follows the swipe");
swipe("right", next[2], -60, 5);
assert.deepEqual(aloud(), [false, false, true], "the other lane takes over");
intersect([visible(0, 1), visible(1, 0)]);
assert.deepEqual(aloud(), [false, false, true]);
// A silenced lane stays silent until its speaker or the other lane is used.
click(render(next[2], "right"));
swipe("right", next[2], -60, 5);
assert.deepEqual(aloud(), [false, false, false]);
click(render(next[2], "right"));
assert.deepEqual(aloud(), [false, false, true]);
click(render(next[0], "left"));
assert.deepEqual(aloud(), [true, false, false], "one speaker at a time");
// With independent lanes, swiping one leaves the other playing.
oneLane(false);
assert.deepEqual(aloud(), [false, false, false]);
swipe("left", next[0], -60, 5);
swipe("right", next[2], -60, 5);
assert.deepEqual(aloud(), [true, false, true]);
click(render(next[0], "left"));
swipe("left", next[0], -60, 5);
swipe("right", next[2], -60, 5);
assert.deepEqual(aloud(), [false, false, true], "a silenced lane stays silent on its own");

// The setting covers the speakers in the other modes too.
choose("muted");
click(render(next[0], "left"));
click(render(next[2], "right"));
assert.deepEqual(aloud(), [true, false, true]);
oneLane(true);
click(render(next[0], "left"));
click(render(next[2], "right"));
assert.deepEqual(aloud(), [false, false, true]);
oneLane(false);
choose("remember");
click(render(next[0], "left"));
click(render(next[2], "right"));
assert.equal(saved, "remember,left,right");
oneLane(true);
assert.equal(saved, "remember", "neither lane is favoured");
click(render(next[0], "left"));
click(render(next[2], "right"));
assert.equal(saved, "remember,right");
assert.deepEqual(aloud(), [false, false, true]);
oneLane(false);

// The other modes ignore swipes.
for (const mode of ["muted", "remember"]) {
  choose(mode);
  swipe("left", next[0], -60, 5);
  assert.deepEqual(aloud(), [false, false, false]);
}

// A copy prefetched while a clip is shown doesn't replace its source: that
// restarts the clip and drops its sound. The next card does use the copy.
{
  let count = 0;
  const shown = [], revoked = [];
  context.URL = { createObjectURL: () => `blob:${count++}`, revokeObjectURL: (url) => revoked.push(url) };
  context.document = { querySelectorAll: () => shown.map((src) => ({ getAttribute: () => src })) };
  const plainState = React.useState;
  const mount = () => {
    const kept = [];
    return () => {
      let at = 0;
      React.useState = (initial) => {
        const slot = at++;
        if (!(slot in kept)) kept[slot] = typeof initial === "function" ? initial() : initial;
        return [kept[slot], () => {}];
      };
      const card = context.MatchupClip({ example: "7", slot: "left" });
      React.useState = plainState;
      return card.children.find((child) => child.type === "video").props.src;
    };
  };
  const card = mount();
  assert.equal(card(), "/scene/7/preview");
  context.keepMatchupClip("/scene/7/preview", {});
  assert.equal(card(), "/scene/7/preview", "the source stays while shown");
  assert.equal(mount()(), "blob:0");

  // Letting old copies go spares the ones a card still shows.
  shown.push("blob:0");
  for (let id = 100; id < 160; id++) context.keepMatchupClip(`/scene/${id}/preview`, {});
  assert.ok(!revoked.includes("blob:0"));
  assert.equal(mount()(), "blob:0");
  assert.equal(count - revoked.length, 48);
}

// Some phones only let a clip sound if it was loaded or played shortly after a
// tap. A tap unlocks every clip, also those not swiped to yet.
{
  const { matchupClipUnlock, activation } = vm.runInContext("({ matchupClipUnlock, activation: navigator.userActivation })", context);
  const onScreen = { ...video(), paused: false }, offScreen = { ...video(), paused: true };
  matchupClipUnlock.register(onScreen);
  matchupClipUnlock.register(offScreen);
  taps.pointerup();
  assert.deepEqual([onScreen.plays, offScreen.loads], [0, undefined], "a swipe is not a tap");
  activation.isActive = true;
  taps.pointerup();
  taps.click();
  assert.deepEqual([onScreen.plays, onScreen.loads], [1, undefined], "a playing clip is not restarted");
  assert.deepEqual([offScreen.plays, offScreen.loads], [0, 1], "each clip is unlocked once");
  // The next round's clips appear while the tap that picked still counts.
  const nextRound = { ...video(), paused: true };
  matchupClipUnlock.register(nextRound);
  assert.equal(nextRound.loads, 1);
  // A clip that left the page is let go.
  activation.isActive = false;
  const gone = { ...video(), paused: true };
  matchupClipUnlock.register(gone)();
  activation.isActive = true;
  taps.pointerup();
  assert.equal(gone.loads, undefined);
}

// Every clip area offers the speaker.
for (const anchor of ["function MatchupClip(", "function TagQuestionMedia(", "function SceneReasons(", "function PreviewTile("]) {
  const start = source.indexOf(anchor);
  const body = source.slice(start, source.indexOf("\n  }\n", start));
  assert.match(body, anchor.includes("MatchupClip") ? /PreviewSoundButton, \{ slot \}/ : /React\.createElement\(PreviewSoundButton\)/, anchor);
}
console.log("PASS: preview sound");
