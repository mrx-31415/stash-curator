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
  useState: (value) => { states.push(value); return [value, () => {}]; },
  useEffect: (effect) => { effects.push(effect); },
};
const context = { React, FontAwesomeIcon: "icon", faVolumeHigh: "on", faVolumeXmark: "off", Boolean, Set };
vm.createContext(context);
vm.runInContext(source.slice(source.indexOf("  function keepPreviewMuted("), source.indexOf("  // Example clip size")), context);
const { keepPreviewMuted, PreviewSoundButton } = context;
const previewSound = vm.runInContext("previewSound", context);

function video() {
  const listeners = {};
  return {
    muted: false, defaultMuted: false, plays: 0,
    addEventListener(name, listener) { (listeners[name] ||= []).push(listener); },
    fire(name) { (listeners[name] || []).forEach((listener) => listener()); },
    play() { this.plays++; return Promise.resolve(); },
  };
}
function render(clip) {
  refs = []; states = []; effects = [];
  mounted = { parentElement: { querySelector: () => clip } };
  const element = PreviewSoundButton();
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
assert.equal(previewSound.node, first);
assert.equal(first.muted, false);
assert.equal(first.plays, 1, "a paused clip starts playing");
first.fire("play");
first.fire("volumechange");
assert.equal(first.muted, false);
assert.equal(render(first).props["aria-pressed"], true);
assert.equal(render(first).props.className, "curator-preview-sound is-on");

// Sound on another clip mutes the first.
click(render(second));
assert.equal(previewSound.node, second);
assert.equal(first.muted, true);
assert.equal(second.muted, false);
first.fire("volumechange");
assert.equal(first.muted, true);

// Clicking again mutes it; a clip that leaves takes its sound with it.
click(render(second));
assert.equal(previewSound.node, null);
assert.equal(second.muted, true);
click(render(first));
cleanups.forEach((cleanup) => cleanup());
assert.equal(previewSound.node, null);
assert.equal(first.muted, true);

// Every clip area offers the speaker.
for (const anchor of ["function MatchupClip(", "function TagQuestionMedia(", "function SceneReasons(", "function PreviewTile("]) {
  const start = source.indexOf(anchor);
  const body = source.slice(start, source.indexOf("\n  }\n", start));
  assert.match(body, /React\.createElement\(PreviewSoundButton\)/, anchor);
}
console.log("PASS: preview sound");
