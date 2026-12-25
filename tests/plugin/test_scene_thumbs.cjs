const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");

// Thumbs outside the lanes: press to give, press again to take back, and the
// scene page's details bar doesn't toggle.
const messages = [];
const context = {
  React: {
    createElement: (type, props, ...children) => ({ type, props: props || {}, children: children.flat() }),
    useState: (initial) => [initial, (value) => messages.push(value)],
  },
  Button: "button", FontAwesomeIcon: "icon", faThumbsUp: "up", faThumbsDown: "down",
};
vm.createContext(context);
vm.runInContext(source.slice(source.indexOf("  const SCENE_THUMBS ="), source.indexOf("  function ScenePageThumbs(")), context);

(async () => {
  const sent = [];
  let stopped = 0;
  const event = { preventDefault() { stopped++; }, stopPropagation() { stopped++; } };
  const buttons = (thumb, onSet = (value) => sent.push(value)) =>
    context.SceneThumbs({ thumb, onSet }).children.filter((node) => node.type === "button");
  assert.deepEqual(buttons(undefined).map((node) => node.props["aria-pressed"]).join(), "false,false");
  await buttons(undefined)[0].props.onClick(event);
  assert.equal(stopped, 2);
  const liked = buttons("thumb_up");
  assert.deepEqual(liked.map((node) => node.props["aria-pressed"]).join(), "true,false");
  await liked[0].props.onClick(event);
  await liked[1].props.onClick(event);
  assert.deepEqual(sent, ["thumb_up", null, "thumb_down"]);
  await buttons(null, async () => { throw new Error("offline"); })[0].props.onClick(event);
  assert.ok(messages.includes("offline"), "a failure is shown");
  assert.equal(messages.at(-1), false, "and the buttons work again");
  console.log("PASS: scene thumbs");
})().catch((error) => { console.error(error); process.exit(1); });
