# 006: One place that decides what a tag means

Status: step 1 implemented (resolver, overrides, ignored tags in roles, map weights); step 2 (Tags page) next

## Why

Curator decides in several separate places what a tag is for: whether it
describes the scene, the performer, or nothing worth learning from. The rules
live in Go code, embedded JSON and one free-text setting. None of it is visible
to the user, and only part of it can be changed. The taste map added a third
set of rules (left-out categories, a list of "theme acts", a clothing weight)
next to the existing tag roles.

The goal: one resolver that gives every tag one role, with defaults the user can
see and override, and every feature reading the same answer.

## Audit: what decides a tag's meaning today

### 1. Tag roles (the main mechanism)

`resolveTagRole` (`core/featurebuild.go`, mirrored in the Python oracle) gives
every tag one role during the feature build and stores it in `tag_role` with
the reason. Order:

1. Fixed name rules: prefix `[Workflow:` → `workflow_administrative`, prefix
   `[Technical:` → `quality_technical`, exact `[Curator: Ignore]` → `ignored`.
2. StashDB category (`stashdb_category_roles.json`): the 12 PEOPLE body
   categories (Ass, Body Type, Breasts, Face, Genitals, Hair Color, Hair Style,
   Height, Piercings, Race, Skin Tone, Tattoos) → `performer_attribute`; every
   other category → `content` (including Acts, Finishers, Clothing, Age Group,
   Shot Type, Misc).
3. Name regexes (hair colours, eye colours, ethnicity words, "big tits",
   "natural tits", tattoos, "athletic", "bubble butt", "trimmed") →
   `performer_attribute`.
4. Any other `[Bracketed]` name → `workflow_administrative`.
5. Everything else → `content`.

Readers of `tag_role`:

| Feature | Uses |
|---|---|
| Recommendation model (`sceneFeatures`) | `content` only; `performer_attribute` only once answered (trait family) |
| Your taste summary (`taste_summary.go`) | `content` only |
| Tag sentiment / taste profile (`history.go`) | role + a separate "describes performer" flag |
| Scene / external tag choices (`frontend.go`) | any classified tag; one list filters to `content` |
| Same tags groups (`taggroups.go`) | `content` + `performer_attribute` |
| Tag matchups (`tagmatchup.go`) | `content` + `performer_attribute`, flagged describes |
| Taste map (`tasteislands.go`) | `content` only, then its own rules (section 4) |
| Performer map | taste map's scene vectors for the light theme part |

### 2. "Describes the performer" (display only)

`performerDescribingTagIDs` (`taxonomy_resolve.go`, `stashdb_performer_tags.json`)
marks a tag as about the performer when its StashDB category is in the PEOPLE
group (except Clothing) or it is one of 82 listed nationality tags. It is
display-only: page chat and the taste profile use it to word things as a look.
It overlaps with, but differs from, the `performer_attribute` role: Age Group
and nationalities describe the performer here but are `content` for the model.

### 3. Ignored tags setting

Plugin setting **Ignored tags**: comma-separated exact names, stored as
`curator_config.ignored_tags`, in the model fingerprint. Honoured by the
recommendation model and the taste map. **Not** honoured by Your taste, tag
questions, tag matchups, Same tags or page chat: an ignored tag still shows up
and can be asked about there.

### 4. Taste map rules (`tasteislands.go`)

- Leave out tags whose StashDB category, or a local parent's name, is Acts,
  Finishers, Shot Type, Surfaces or Misc.
- Except a hard-coded list of ten "theme acts" (Massage, Nuru Massage, Nuru,
  Striptease, Twerking, Bondage, Washing, Yoga, Cleaning, Dancing), all of which
  StashDB files under Acts.
- Clothing counts at weight 0.6.
- Naming puts Clothing, Orientation and Age Group words last.

### 5. Other per-feature tag treatment

- Expand (StashDB discovery) maps local tags to StashDB ids at confidence ≥ 0.9
  and probes with the rarest mapped tags; no role filter beyond the feature set.
- Tag matchups show the StashDB category on each side.

## Problems found

1. Three overlapping notions of "about the performer": the `performer_attribute`
   role, the display-only describes flag, and the taste map's own exclusions.
   Age Group and nationality fall between them.
2. "Content" is too wide for some features: acts and finishers are content for
   the model (right) but noise for the map (hence its own rules).
3. The Ignored tags setting is applied in two features out of seven.
4. No user can see why a tag is treated as it is, and only "ignore" can be
   changed, by typing an exact name.
5. Rules that read like data (the theme-act list, the regexes, the nationality
   list) live in code or embedded JSON.

## Proposed design

One resolver, one role per tag, a reason, and a user override.

| Role | Model | Taste map islands | Performer map | Your taste / chat / questions |
|---|---|---|---|---|
| Theme (setting, story, role, mood) | yes | yes | lightly | yes |
| Act (acts, finishers, positions, surfaces) | yes | no | no | yes |
| Clothing | yes | lightly | no | yes |
| Performer look (body, hair, ethnicity, age group, nationality) | when answered | no | yes | worded as a look |
| Technical (shot type, video info, workflow tags) | no | no | no | no |
| Ignore | no | no | no | no |

- Defaults keep today's sources: fixed name rules, StashDB category, name
  regexes. The ten theme acts become visible default rules ("Curator default:
  theme").
- A user override per tag wins over every default; stored in the sidecar (new
  migration), part of the build fingerprint, so a change rebuilds what depends
  on it.
- The Ignored tags setting migrates to Ignore overrides; the setting goes away.
- The describes flag is replaced by the Performer look role.

### Steps

1. Resolver with the new roles and overrides, every reader switched to it, the
   setting migrated. No new UI; the map and recommendations should come out the
   same except where problem 3 changes them. Python oracle updated in step.
2. A Tags page (Curate): tags grouped by role with scene counts and the reason,
   a role picker per tag, reset to default. Shortcuts from tag chips elsewhere
   (island panel: "Don't use for islands").

## Decisions on the open questions

- Age Group tags (Young Woman, MILF, ...) default to **Performer look**.
- Acts: ordinary acts (positions and the like) should count less than they do
  today, but some acts are divisive (gagging, feet) and carry real taste. So no
  flat lower weight: a separate offline experiment tests a lower Act weight
  against keeping divisive acts at full weight, judged on answers and a
  time-split, before anything ships. Not part of step 1.
- Catch-all tags on a large share of the library: no default rule. The Tags
  page shows each tag's share of the library so they are easy to spot, and the
  user can set them to Ignore.

## Step 1 as built

- `core/tagkinds.go` + `core/tag_kinds.json`: `resolveTagKinds` (order: your
  choice, Ignored tags, fixed name rules, default theme list, own StashDB
  category, StashDB about-the-performer tags, look name rules, nearest parent's
  category or a parent named like a category, bracketed names, theme).
  Overrides live in `application_meta['tag_kind_overrides']`; ops
  `get_tag_kinds` / `set_tag_kind`.
- Recommendations: default roles are unchanged. A user's choice maps to a role
  (theme/act/clothing → content, look → performer_attribute, technical →
  quality_technical, ignore → ignored), and Ignored tags now become role
  `ignored`, so every `tag_role` reader honours both. Mirrored in the Python
  oracle; choices are part of the feature fingerprint.
- Age Group defaults to Performer look for the map only; for recommendations it
  keeps its old role (content) unless chosen otherwise. Changing that is a model
  change and goes with the Act-weight experiment.
- Taste map weights: theme 1, clothing 0.6, look 0.4, others 0. Looks never name
  islands, and count as half a tag towards seeding. On a real library
  against the previous map: neighbours sharing a theme 0.798 →
  0.822, sharing a look 0.570 → 0.636, look-dominated islands 20 → 21, open sea
  13% → 15%. Look weight 0.3 scored 0.831 / 0.619; 0.5 scored 0.801 / 0.652.
- The performer map's scene part uses the same weights without looks.
