const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");
const css = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.css"), "utf8");

// Curator takes Stash's look: dark on plain Stash, light under a light theme.
let background = "rgb(32, 43, 51)";
const context = { Number, document: { body: {} }, getComputedStyle: () => ({ backgroundColor: background }) };
vm.createContext(context);
vm.runInContext(source.slice(source.indexOf("  function stashTheme("), source.indexOf("  const WALL_STORAGE_KEY")), context);
assert.equal(context.stashTheme(), "dark");
background = "rgb(245, 248, 250)";
assert.equal(context.stashTheme(), "light");
background = "rgba(0, 0, 0, 0)";
assert.equal(context.stashTheme(), "dark", "a transparent page says nothing");
context.getComputedStyle = () => { throw new Error("no layout"); };
assert.equal(context.stashTheme(), "dark");

// A browser's own choice wins; choosing Stash's look again follows Stash.
const toggle = source.slice(source.indexOf("    function toggleTheme()"), source.indexOf("    const [cardSize] = useCardSize();"));
assert.match(toggle, /next === stashTheme\(\)\) window\.localStorage\.removeItem\(THEME_STORAGE_KEY\)/);

// Without theme variables the page uses a deeper shade of Stash's blue-grey.
assert.match(css, /--curator-bg: var\(--bg-0, var\(--st-ink, var\(--bs-body-bg, #161e24\)\)\);/);
assert.match(css, /--curator-surface: [^;]*#243039\)+;/);
