---
title: Privacy and data safety
permalink: /privacy/
---

# Privacy and data safety

Curator is local-first. A separate plugin-owned SQLite database stores the Stash
metadata needed for recommendations, viewing and feedback events, tag preferences,
performer matchup answers,
scene reasons (Why these? answers), recommendation history, shortlists, StashDB
scenes you hid from Find and why, StashDB performers you marked as not for you,
model versions, and explanation evidence. A missing tag you name in Why these? is stored
only in Curator's database; Curator never adds it to the scene in Stash. The
browser keeps retry queues for playback events, tag/term answers, and scene reasons. Scene feedback
is submitted directly; check its confirmation or error before moving on. Comments in ranking
plugins read your played scenes and performer details from Stash and Curator's own scores; the
browser keeps only which comment lines it has shown, so they don't repeat. Comments on Curator's page read
the same data plus scenes added since your last visit; the browser also keeps the time
of your last visit, which days you visited in the last two weeks (for greetings and streaks), and
which kinds of comment each lane has made during the current visit.

## Stash and StashDB boundaries

Stash GraphQL remains authoritative for your library. Normal sync and recommendation
work is read-only. Curator's sole intentional change to your library is an explicit
Prune action that adds or removes the configured tag; it never deletes media. Curator
also saves its own plugin settings in Stash: the ones you change in its Settings
panel, and the home page For You row's default the first time it loads. To place
its home page rows, it adds and removes its own entries in Stash's home page
layout, the list that **Customize** edits.

StashDB discovery is optional and uses the StashDB connection and API key configured
in Stash. Using external discovery or refreshing its cache sends read-only metadata
searches for tags, performers, studios, and scenes; typing in a Studios or performer
picker there sends that text as a name search. Search seeds can reflect your preferences;
StashDB therefore sees which metadata is requested. Scoring happens locally. Viewing
history, feedback, learned weights, local URLs, and the preference model are not
uploaded to StashDB. Optional scheduled Expand refreshes contact StashDB without an
open browser tab.

Whisparr is a separate optional integration and receives only an item you
explicitly send with **Send to Whisparr**; it is never sent automatically.
Curator records the StashDB ids of scenes it has sent, in the local database only,
to mark them in Find.
Sent scenes are monitored by default, so Whisparr downloads a release it finds later
on its own; the **Monitor scenes sent to Whisparr** setting turns this off. With
**Rolling Whisparr search** on (the default), the background worker later asks
Whisparr to search for scenes you sent, a few at a time, until Whisparr has them or
the give-up window ends; these requests carry only Whisparr's own ids for those
scenes. With it off, sending a scene requests one release search, controlled by the
**Search Whisparr immediately** setting.
Opening **Find → Whisparr** reads Whisparr's scene list and download queue and
compares them with your library inside Curator; nothing from your library is sent to
Whisparr. Other searches, monitoring changes, and removals happen only when you
choose them, and a removal never deletes files.

## Scene hooks (optional)

**Scene hooks** is off by default. Turned on, Curator downloads llama.cpp's server
(13–26 MB: on Linux from Curator's GitHub releases, on Windows and macOS llama.cpp's
own release archive) and the Llama 3.2 3B model (about 2 GB, from
Hugging Face) once, both checked against pinned checksums, into a shared folder beside Stash's plugins. It runs them on this
machine, on localhost only, to write a one-line hook from a scene's title and
description, and Curator's take on the top picks (from the description, the women in
the scene, and the performer or theme your profile ranks highest for it). Nothing about your library, viewing or taste is sent anywhere; the
download requests name only the files. Hooks are stored in Curator's database and
removed with it.

**Performer notes** (off by default, needs Scene hooks) downloads a second model the
same way: Qwen3 4B Instruct 2507 (about 2.5 GB, Apache 2.0, from Hugging Face,
pinned checksum). It runs locally on the same terms and writes a plain
three-sentence bio from their scenes in your library (co-stars, tags, studios) and
their details in Stash. The career years come from your own Stash. Notes stay in
Curator's database; this release never writes them to Stash.

**Did you know** (off by default, needs Performer notes) asks ThePornDB for the
biography of each performer Curator writes notes on, by their ThePornDB ID and with
the API key you set up in Stash. ThePornDB can therefore see which performers those
are. Nothing about your scenes, plays or matchups is sent. The local model picks the
facts; sentences about legal names, family, relationships or health are left out
before it reads the text.

## Retention and diagnostics

Curator keeps the current and previous published model snapshots and the feature
versions they use. After each model update it deletes every older model and feature
file in the `curator-derived` folder next to the sidecar, plus files left behind by
interrupted builds once they are six hours old. Source cache, durable feedback, and event history are
retained because they rebuild the model. Profiling retains the latest 200 operation
and task traces; trace details omit SQL parameters and GraphQL variables. Disable
profiling when finished and clear saved traces explicitly when no longer needed.

Failed requests to Stash or a Stash-box are written in full to Stash's log, or to
`data/curator-daemon.log` for background tasks. `data/curator-network-failures.jsonl` keeps
the latest 20 failures: time, server name, query name, failure kind and HTTP status, with no
address, URL or response body. The **Diagnostics** report includes those entries and
a connection check, which describes Stash's address only as loopback, private, public, or a
host name and lists the names of any proxy variables, never their values.

Databases, backups, and exported reports can reveal library titles, viewing history,
and preferences. Treat them as private files. Before sharing diagnostic material,
check it for personal data, server addresses, and credentials.

<a id="pausing-and-forgetting-viewing"></a>

## Choosing which viewing counts

**Manage → Viewing history** lists every play Curator knows about: player sessions
and Stash's play history, joined into one row per watch, newest first. Each row says
whether it counts toward your recommendations. **Don't count** stops one play
counting, and **Count** makes it count again. You can also select several plays, or
choose a whole period (the last hour, today or the last 7 days). Curator deletes
nothing: a choice only marks plays, so it can always be undone, and Stash's own play
history is never changed. A choice for one play stands until you change that play,
even inside a pause or a period choice. A play that does not count teaches Curator
nothing: no signal, no performer or studio play count, no Expand seed, and its scene is
treated as unwatched. Recommendations follow after the next model update.

**Pause learning from viewing** (on that page, or Settings → Plugins → Stash Curator)
marks every new play, on every device, as not counted while it is on. The plays are
still recorded, so **Count them** on the Viewing history page counts a pause's plays
later. Thumbs, tag answers and dismissals always count. The `forget_viewing`
operation (for example `{"hours": 48}`) is the same as choosing a period: it marks
the plays in it as not counted.

**Incognito** is a separate plugin from the same plugin source for viewing you want no
record of at all. It adds a switch to Stash's navbar, beside Settings. While it is on,
this browser records no plays anywhere. Stash's player saves no resume point, play
duration or play count. Curator records nothing it would learn from implicitly: no
lane views, and no player session that was open while it was on, including a scene
opened from a lane but not played. Thumbs, dismissals and answers still count.
The switch belongs to the browser and stays on across reloads until you turn it off.
It does not cover other browsers or devices, and adding a play by hand on a scene's
History tab still counts.

## Backups, reset, and uninstall

The default sidecar is `{pluginDir}/data/curator.sqlite3`. Configure another path
before first use if plugin lifecycle operations may replace that directory. The
working SQLite database must stay on **local** storage, not NFS/SMB shares. Set
**Sidecar database path** to an absolute file path, including the filename, in a
writable local directory. For Docker, the path must exist inside the container and
use persistent storage. Changing the setting does not move existing data.

The **Backup Curator data** task creates a timestamped SQLite backup via SQLite's
backup API (a consistent
snapshot even in WAL mode) — that copy is the right thing to keep on a network share,
configured with the **Backup directory** setting. Copy it somewhere safe before
updates or uninstalling.

The Curator **Backups** view can restore a recognized backup. It first creates a
safety copy of the current sidecar, then invalidates the current recommendation
model; run **Rebuild recommendation model** after restoring.

**Download** in the same view saves a backup to your browser as a plain SQLite file,
which is useful for debugging when the sidecar lives on storage you cannot reach
directly. Create a fresh backup first to capture the current state. The file holds the
same library and viewing data as the sidecar, so treat it accordingly. Model and
feature tables live in separate derived artifacts and are not included.

Removing Curator leaves Stash-owned entities and history intact. Applied Prune tags
remain in Stash until you remove them. Deleting the sidecar discards Curator's learned
state and cannot be undone without a backup; it is never a migration repair step.
