# Curator for Alcova

The same recommendation model as Curator for Stash, as a plugin that fills the lists on Alcova's page *For you*.

- `plugin.toml` is the manifest. `scripts/build_plugin.py` packs it with the core, one archive for each platform:
  `dist/curator-alcova-<system>-<processor>.zip`, and writes `dist/curator-alcova.toml`, the list Alcova installs it from.
  A release has them all. Turn it on under Settings, Plugins. Each person then asks for lists on *For you*.
- `core/alcova.go` talks with Alcova and builds the lists. Alcova hands it a copy of what one person sees and did
  (Alcova's `docs/v1/plugin-recommendations.md`). It asks nothing of Stash, StashDB or any other site.
- Each person has a sidecar database of their own in the plugin's store. Alcova deletes it when they say no.

What a favourite or a rating means here: a favourite scene without a rating counts as one rated highest. A favourite tag
is "like" on Curator's seven steps, and a rated tag takes the step nearest its rating.

`core/alcova_insights.go` turns the summary of Insights into blocks that Alcova draws, as the page *Insights* (Alcova's
`docs/v1/plugin-pages.md`).

Not here yet: matchups, moods, Expand and the taste and performer maps.
