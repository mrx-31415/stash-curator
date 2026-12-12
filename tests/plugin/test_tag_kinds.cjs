const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");
const context = {};
vm.runInNewContext(source.slice(source.indexOf("  const TAG_KIND_INFO = {"), source.indexOf("  function TagKinds(")), context);
const { tagKindReason, tagKindLabel, tagKindShare, tagKindGuess } = vm.runInNewContext("({ tagKindReason, tagKindLabel, tagKindShare, tagKindGuess })", context);

// To check holds only Curator's guesses on enough scenes, not the user's choices.
const tag = (over) => ({ chosen: false, scene_count: 200, share: 0.01, reason: "default", ...over });
assert.ok(tagKindGuess(tag({})));
assert.ok(tagKindGuess(tag({ reason: "name describes the performer" })));
assert.ok(!tagKindGuess(tag({ reason: "StashDB: Themes" })));
assert.ok(!tagKindGuess(tag({ chosen: true })));
assert.ok(!tagKindGuess(tag({ scene_count: 3 })));
assert.ok(!tagKindGuess(tag({ share: 0.0005 })));

// Every reason the core gives reads as plain words, never the raw key.
const cases = {
  default: "Not on StashDB, so Curator guessed a theme",
  "Curator default: theme": "On Curator's list of acts that set a theme",
  "StashDB: Age Group": "StashDB category Age Group",
  "StashDB: about the performer": "StashDB says it describes the performer",
  "name describes the performer": "Its name describes the performer",
  "parent Uniform (StashDB: Clothing)": "Sits under Uniform (StashDB Clothing)",
  "parent Outfits": "Sits under Outfits",
  "bracketed name": "Bracketed name, like a workflow tag",
  "Ignored tags setting": "In the Ignored tags setting",
  "name rule [Technical:": "Name starts like [Technical:",
};
for (const [reason, text] of Object.entries(cases)) assert.equal(tagKindReason(reason), text, reason);

// The core's kind list has a label and a hint for each kind.
const info = vm.runInNewContext("TAG_KIND_INFO", context);
for (const kind of ["theme", "act", "clothing", "look", "technical", "ignore"]) {
  assert.ok(info[kind] && info[kind].label && info[kind].hint, kind);
}
assert.equal(tagKindLabel("look"), "Performer look");
assert.equal(tagKindShare(0.4), "40%");
assert.equal(tagKindShare(0.012), "1.2%");
assert.equal(tagKindShare(0.0001), "<0.1%");

// Manage lists the page, and the map's island tags link into it.
assert.match(source, /value: "tag_kinds",\n\s+label: "Tag kinds",/);
assert.match(source, /tag_kinds: \(\) => React\.createElement\(TagKinds, \{ initialQuery: new URLSearchParams\(window\.location\.search\)\.get\("tag"\) \|\| "" \}\)/);
assert.match(source, /view=manage&section=tag_kinds&tag=\$\{encodeURIComponent\(tag\.name\)\}/);

// Same tags sits under Manage too, and old Curate links still reach it.
assert.match(source, /value: "same_tags",\n\s+label: "Same tags",\n\s+icon: faClone,\n\s+maintenance: true,/);
assert.match(source, /requestedView === "curate" && route\.get\("section"\) === "same_tags"/);

// A right guess can be kept with one tap, which takes it off To check.
assert.match(source, /tagKindGuess\(tag\) && React\.createElement\(Button, \{[\s\S]{0,300}onClick: \(\) => choose\(tag, tag\.kind\)/);
