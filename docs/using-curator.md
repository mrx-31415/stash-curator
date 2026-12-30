---
title: Using Curator
permalink: /using-curator/
---

# Using Curator

Start in **Recommendations** after the first sync and model build. Use **Find** for
related or external scenes, **Curate** to teach your preferences, and **Manage** for
history, Prune, tasks, backups, and settings.

The screenshots show an isolated demo with fictional metadata and Blender film
excerpts. [Film credits and licenses]({{ '/' | relative_url }}#tour).

## Choose a lane

<figure class="capture guide-capture">
  <img src="{{ '/assets/showcase-tour-poster.jpg' | relative_url }}" alt="For You recommendations with scene cards below the seven lane choices" width="960" height="675" loading="lazy">
  <figcaption>For You is one of seven recommendation lanes.</figcaption>
</figure>

| Lane | Best used for |
| --- | --- |
| **For You** | A varied everyday mix of dependable matches, revisits, and a little discovery |
| **Best Bets** | Strong unseen matches supported by corroborating signals or reliable direct feedback |
| **New Arrivals** | Your best matches among the scenes added to your library most recently |
| **Revisit** | Scenes you previously enjoyed, shown again after enough time away |
| **Stretch** | Mostly familiar recommendations, with one confirmed tag or studio named as the challenge |
| **Blind Spots** | Studios or tags you've barely watched, corroborated by more than one signal |
| **Dormant** | A performer, studio, or tag you used to watch a lot, parked for a while |

Cards are arranged as a slate. Curator avoids adjacent performer repetition and
softly varies studios and content, so the page is not merely the top 20 scores.
Previous and Next continue through that same ranked sequence, preserving earlier
variety decisions. Open the **Display** menu (it shows the current view and order,
such as **Gallery · Balanced**) to switch between varied and score-first order. This also updates
**Disable recommendation variety** in Curator's plugin settings. Paging uses the
current model; new feedback, plays, filters, or a model update can change the results.
Use the lane filters to narrow the selection. The same menu picks the view:
**Gallery** (the default) for image-first cards, or **Detailed** for feedback and
explanations in full. The menu's **Size** slider sets the card width for every
view and every Curator page, so switching views keeps the layout.
**Motion** applies to both: **Still** (screenshots), **Slideshow** (each card shows
moments from across its scene, taken from the scene's preview video), or **All**
(every visible card plays its muted preview). Slideshow and All share a limit of 20
previews open at once; further Slideshow cards use the smaller frames of the sprite
sheet Stash generates for its scrubber. With Slideshow, **Slides** picks **Fade**
(crossfade with a slight zoom), **Pan** (a slow drift across each moment), **Cut**
(hard cuts) or **Live** (each moment plays its short clip, then fades to the next),
and **Pace** picks **Slow**, **Medium** or **Fast**. On a Detailed card the motion stops on hover, where
Stash's own preview takes over.
Gallery also has **Text**: **On card**, or **On hover** for just the image until you
point at it (the former Thumbnails view; with Motion **All** it is the former Wall).
**Hover** chooses whether hovering a Gallery card plays its preview or lets you
**Scrub**: move the pointer across the card to skim through the preview, which
samples the whole scene. Scenes without a generated preview use the sprite frames
for both; Stash-box results in Find stay still. If your device asks for reduced
motion, the Motion you choose still runs, but slides change without fading, zooming
or panning. A Thumbnails or Wall choice saved by an earlier version opens as
Gallery with those settings.

Gallery cards put the title, one line of studio, date and length, and Curator's
reason on the image, with the lane and score in the top corners. When cards are small,
a resting card shows only the title and one line, with the lane as a coloured dot;
the reason appears on hover. On hover the
preview plays, the studio line turns into the performers, and the score turns into
three buttons: Useful, Not for me and Not now, followed by **⋯**. Click the reason to
see why Curator picked the scene. **⋯** opens a sheet with the details, Why this?,
your star rating, Play, and the same three reactions; on touch screens it is always
shown. With Text **On hover**, the ⋯ button stays, so touch screens still reach the
details. The selected recommendation view is remembered in this browser.
Curator follows available theme colors and surfaces. With Sticky enabled, external
scene cards also use its studio/date row, performer names, and tag pills. Other
themes keep Curator's usual metadata layout. After updating, run **Refresh Expand
cache** once to fetch studio logos for existing discovery results.
Stash UI opens Curator in its embedded classic interface; Curator inherits that
interface's colors and fonts. Stash UI's standalone lists and player do not run
Stash's component hooks, so Curator's native card and detail-page additions appear
in classic Stash only.
Cards keep Appeal visible; selection evidence and lane rank are under **Why this?**.
After a model update, the first visit to a lane page notes how many scenes your
feedback moved, and those scenes' cards carry a small up or down arrow with the
change in Appeal; hover it to see which answer moved it. This shows once per update,
for updates in the last week, and **What changed** opens the full Impact report.
For endless scrolling, enable **Virtual endless scrolling** under
**Manage → Settings → Page settings**, alongside **Results per page** (or Curator's plugin settings).
It is off by default. Both recommendation views then load the next ranked page
about four screen heights before the bottom, one request at a time. Cards use the
browser's offscreen rendering support and stay mounted, preserving expanded panels and feedback
state; loaded cards still occupy memory. Returning from another Stash page restores
your position and nearby loaded batches in the same tab. Deep lists retain up to
12 nearby batches; earlier results load as you scroll upward. Storage size limits
can retain fewer batches. Changing filters,
moods, or choosing **New picks** starts a fresh list. **Results per page** controls
the fetch size; **Load more** also lets you load explicitly or retry a failed request.
While a lane loads, placeholder cards hold its place. An empty lane says why it is
empty and offers **Try For You instead**, alongside **Rebuild model**.

Use **New picks** for a fresh draw from the lane's strongest
recommendations. Higher-ranked scenes have better odds, while scenes you saw
on screen recently have lower odds for a while. Scenes are never permanently
removed by rotation: their odds recover over the configured rotation cooldown
(7 days by default). A play or thumbs-up does not count as an ignored view.
Returning to the page keeps the current draw; a new local day or a new model
refreshes it. Refreshing the same lane twice in one tab also draws again; a
single refresh keeps the current cards in place.

### Welcome back and your week

The top of **For You** greets you after time away with one line. If you have been
gone a couple of hours or more, it counts what is new since your last visit in this
browser: scenes added to your library, how many of them arrived from Whisparr, and
model updates to your picks. Each count opens the matching page.

The same line shows **This week**: Curator picks you watched and how many you liked:
a thumbs up, or a Stash rating of 70 or higher (3.5 stars). Click it for **Your week with Curator**: the
minutes you watched from Curator each day, your best find (a pick from a studio you
had not played before), and what you taught Curator through feedback and tag
answers. Hide the line with **×**; the weekly summary stays hidden until next week.

Your top pick leads the grid as a wide card with its reason, framed in all the
lane colours. All of this
is read from Curator's own data and never leaves your machine.

In the first ten days of a month, **Your <month>, rewound** offers a short story
about the month before: picks watched and time spent, your studio of the month, your
best discovery, how your taste moved (from Insights), Curator's hit rate (picks you
liked, against the month before), how much of your watching was new to you, and
a first pick for the new month. Cards move on by themselves (use the arrows or
**Pause**; with reduced motion they wait for you). It shows once per month until
you watch or dismiss it.

### Curator's comments

Now and then Curator leaves a short chat bubble at the top of the
Recommendations page. On a new visit it says hello, using how long you were away, a run of
days in a row, scenes added since your last visit (and a regular of yours among
them), or the time of day; reloading the page doesn't greet you again. Switching
lanes or choosing **New picks** gets a line about what's on the shelf: the top
pick, a performer or studio that keeps turning up, how many you've never played,
the typical running time, the newest arrival or the scene you replay most. The
first time you open a lane during a visit, Curator may introduce it. When you rest
the pointer on a card, it can add a note about that scene: where you stopped
last time, how often you've played it, a performer you watch a lot, or one
you've never watched. Every comment is based on your own history, and when
nothing true fits, Curator says nothing. Bubbles use only empty space, beside
the header tabs or the heading, so no buttons or cards are ever covered; on a
phone or a narrow window, where that space is too small, the bubble gets its own
line under the heading. Hover notes appear only beside the heading area.

Curator also comments on **Insights** and on Stash's own scene and performer
pages. On Insights it picks out something from your taste summary, such as a tag
that is rising or fading, one you seek out more than your library holds, or a
performer you haven't watched in a while. Resting the pointer on a tag row shows
that tag's peak quarter. On a scene page it gives its hunch about the scene and
the reasons for it, two at a time where your history allows: a performer you
watch often together with a tag you watch, a recent run of scenes like it, or the
closest scene you have replayed. How sure it sounds follows the scene's score:
confident for a strong match, measured for a middling one, and hesitant for a
low one, where it names what you like in the scene and what usually puts you
off. It also explains a rest or a Not now. On a performer page it talks about
your history with them: what sets the scenes you pick apart from the rest (a
tag, a co-star or a studio, never a tag that only describes who is in the
scene), your most replayed scene of theirs, a streak, a long gap, how many of
their scenes are still unplayed, or the performer they resemble when you
haven't watched them yet. Names in a comment link to their Stash page. On these pages the
bubble sits beside the performer's name, or in a space kept under Curator's row
on scene pages and on phones, so Stash's own layout never shifts. With the SFW
Switch on, bubbles are blurred until you hover over them.

Pick how Curator sounds under **Curator's voice** in **Manage → Settings → Page
settings** (or `chatVoice` in Stash's plugin settings): Friend (the default),
Clerk, Connoisseur, Wit, Minimalist, Detective, Captain, Butler, or Classic, the
original voice. Each says the same things its own way, in its comments and in
ranking plugins. Every voice greets you with the time of day when it isn't late,
and now and then says something rarer than usual. Curator also remembers a little
from the same visit: a scene it suggested earlier can come up again on another
lane, and a performer who won a recent ranking session can come up on a lane or
on their own page. A thumbs up, thumbs down, **Not now** or **Never show** on a
lane card gets a short reply, and a lane can point out its oldest or best-rated
scene.

Use the **×** on a bubble to dismiss it. The first time you do this during a
visit, Curator asks whether to stay quiet for the rest of the visit or turn
comments off. **Hide Curator's comments** in **Manage → Settings → Page
settings** (or Stash's plugin settings) turns them on and off.

### Lanes on the Stash home page

Curator adds lane rows to Stash's home page. **For You** is on by default;
turn each lane's row on or off under **Manage → Settings → Home page** or with
the **Home page … row** switches in Stash's plugin settings. A lane you turn on
appears at the top. Use **Customize** at the bottom of the home page to drag
Curator's rows among Stash's own, labeled **Curator: For You** and so on;
deleting one there turns its lane off. Each row is the lane's current first
page, marked with the lane's icon. **View All** opens the lane as a Stash scene
list sorted by **Curator Lane Picks** (see the **Curator Lane** filter below);
**View in Curator** opens the lane's own page with the same picks. Scenes you see in a home row count as
viewed for rotation, just as they do on the lane's own page. Turning every row off leaves Stash's home page
unchanged. If you remove Curator, its saved rows draw nothing; delete them in
**Customize** to tidy the list.

## Play a lane

Choose a recommendation lane and your filters or mood, then click **Play lane**.
Curator queues the current picks followed by the next best scenes from the same
lane, up to 100 in total, and opens them in Stash's normal scene queue. Use the
player's next and previous buttons, the **Queue** tab, or Stash's `p n` and `p p`
shortcuts to move through it. Stash's **Continue** setting decides whether the
next scene starts on its own. Filters and mood are fixed when the queue starts;
click **Play lane** again for a fresh batch.

With [DirtyMultiscreen](https://discourse.stashapp.cc/t/20573)
installed, its button in Stash's header plays the lane you're looking at, in
Curator's order. It gets the scenes on the page; with endless scrolling, all those
loaded so far.

### Play a lane in other apps

Apps that connect to Stash can't see Curator's lanes, but many can show Stash's groups.
Under **Manage → Settings → Stash groups**, pick a lane, optionally a mood, and click
**Add group**. Curator creates a group such as **Curator: For You** or **Curator: Best
Bets · Together** and fills it with the lane's top scenes, best first: 50 by default, up
to 200. The group gets a cover with the lane
and the mood; set another in Stash and Curator leaves it.

The groups follow the model: after a model update Curator adds new picks, takes out
scenes that left the lane, and renumbers the rest. Because each change edits a scene in
Stash, this happens at most every 6 hours; **Sync now** does it at once. Stash runs
every plugin's scene hooks for each edited scene, so a first sync of a large group can
take a few minutes. Edited scenes get a new "updated" date in Stash. Their other groups, tags and details stay as they are,
and Curator doesn't learn anything from groups.

Curator replaces changes you make to these groups. To keep one as it is, rename it in
Stash: it is yours from then on, and Curator makes a new one. **Remove** deletes the
group (never its scenes), and so does the next sync after you delete its mood.

## Roulette

Choose a recommendation lane and filters or mood, then click **Roulette** to spin
for a scene. Higher-ranked contenders have slightly better odds. Thumbnails lift
from the lane, gather into a circle, and move into a close view of the wheel.
Contenders outside the current view enter from the edges. Large 16:9 cards travel
around a brass-trimmed wheel with a ticking pointer. The
winning card gets a brief outline pulse before expanding into Stash's native
player as the wheel and table fade into its black background; **Next**, or reaching the end of the
scene, folds it back into the wheel and spins again. **Back** folds the current
video into the wheel, takes a short turn to the previous pick, and expands it at
its saved playback position.

For a simpler experience, turn off **Animate roulette** in **Manage → Settings →
Playback**, or open the gear menu inside Roulette. Both switches control the same
preference, saved in this browser. Changes apply to the next pick. With animation
off, Roulette selects immediately and uses a brief fade into the native player,
without the wheel or its sound effects. Next, Back, continuous picks, and scene
actions work in both modes. Animation is on by default; the browser's reduced
motion preference still takes precedence.

Gold light and inward-moving rings gather around the pointer during a spin,
followed by a brief expanding outline when the winner lands. With sound enabled,
a recorded card shuffle and a quiet air sweep follow the cards into the circle.
The same layered, recorded sweep continues beneath the card clicks
right up to the actual landing;
a recorded mechanical clunk, double heartbeat, and quiet harmonic glow resolve
the selection. A soft room tail fades beneath the reveal, alongside a whoosh. Mute, Exit, and
moving to another pick stop the remaining tail.
The controls use dark glass surfaces with a gold **Next** button, colored feedback
confirmation, native rating controls, and a small droplet burst when an O is saved.
Ratings, feedback, O, Open scene, Back, and Next share the top bar with the player
options, leaving the picture and Stash's seek bar clear.
Pointer clicks return focus to playback, so Space and arrow keys keep using
Stash's native playback shortcuts. Rating inputs and open menus retain their
editing focus; keyboard navigation to toolbar buttons retains normal button actions.

The session keeps its original lane settings and fetches more qualifying scenes
as needed. Once every eligible scene has been selected, it automatically fetches
a fresh round and continues. Scenes do not repeat within a round; when alternatives
exist, the next round avoids immediately repeating the last pick. Spent tiles stay
visible as context; replacements enter after the wheel starts moving. There is no
fixed session length or total counter. If no scenes qualify, use **Retry** later.

**Mute** silences both the scene and Roulette effects immediately and is remembered
locally. **Fullscreen** includes Roulette's controls;
**Exit** or Escape closes the session and returns focus to its launch button.
While watching, **Useful** and **Not for me** save Curator feedback. The normal
Stash rating control and **O counter** update the selected scene directly.
**Open scene ↗** pauses playback and opens the full scene page in another tab,
keeping your Roulette session and position. Playback uses Stash's native activity
tracking: watch duration and resume position are saved when tracking is enabled,
and play count follows Stash's configured minimum watched percentage.
Roulette's controls and title fade after a short period of inactivity while video
is playing. Move the pointer, touch the player, or use the keyboard to reveal them.
They stay visible while paused, loading, or showing an error, and remain usable
when focused with the keyboard.
Reduced-motion preferences replace spinning and reshaping with a direct reveal.
An unavailable scene or failed request offers retry and navigation controls.

## Inspect and teach

Open **Why this?** for a plain-language reason and score tree. It separates durable
Appeal from Current Fit, shows confidence, and names positive or negative evidence.
The score tree shows the evidence behind the summary. Each evidence row has a bar
that pushes the scene up (right of the centre line) or pulls it down (left), sized
against the strongest reason. A row about a tag has **−** and **+** buttons: each
press moves your answer for that tag one step along the Tag sentiment scale and saves
it like any other Tag sentiment answer, so the change reaches your picks with the
next model update.

Use thumbs up or down for direct feedback. The detail menu also supports **Not now**,
**Never show**, **Mark for pruning**, and **Metadata is wrong**. Check the card's
confirmation or error after submitting feedback. Accepted feedback contributes to a
batched model update, so one action may not change the next recommendation immediately.
When a reaction hides a card on a lane page, a note at the bottom of the page
offers **Undo** for a few seconds; it reverses that feedback and brings the scene
back. Use **Manage → Feedback history** to undo or replace an older answer. **Not now**
temporarily hides a scene without recording dislike; **Metadata is wrong** excludes
its current metadata from training.

To correct a tag belief directly, use [Curate → Tag sentiment](#tag-sentiment).

The **Rate tags** action on recommendation and Library Similar cards lets you
rate the scene's tags with the sentiment controls, including **Never** and **Clear**.
Card rating actions open a wider slider panel, with one aligned label header and
one compact row per tag. Each row shows the current answer and **Clear**.
The panel shows the full list and scrolls with the page, with **Collapse** at the bottom.
On phones, shorter sliders show just the two end labels; the current answer stays
visible on the right. Long tag names are shortened to keep each rating on one row.
**Never (block)** excludes matching content; it is stronger than dislike.

After a thumbs up or thumbs down, Curator offers an optional, dismissible follow-up:
**What made it work?** or **What put you off?** It shows the same chips as
[Why these?](#why-these): the scene's performers, its most telling tags in that
direction, the studio, **Just this scene**, and **Something not tagged…**. Tap any that
apply and press **Done**; they are saved as a scene reason. After a thumbs down,
**Metadata is wrong** tells Curator not to learn from the scene's current metadata
instead. **Skip** or × closes it; the thumb itself is already saved either way.

### Affinity on detail pages

Scene and performer pages show one collapsed Curator bar below the ratings and
O-count controls. The bar keeps affinity or Appeal, confidence, and **Similar**
visible; performers also have **Performer Hunt**. Click the triangle or use the
keyboard to expand the details. The bar stays in place when expanded.

Under **Manage → Settings → Page settings → Detail page controls**, choose
**Large** (default) for the full-width bar, **Small** for compact icons and a score
inside the existing toolbar, or **Off** to hide these page controls. In Small mode,
expanding moves the details below the toolbar; collapsing returns the icons to it.

On a scene page the bar also has Curator's **thumbs up** and **thumbs down**, so you can
say what you thought after watching. The lit one is your answer; press it again to take
it back, or press the other to change it.

Performer details separate scene evidence, favorite/rating, and similar-performer
inference. They name the similar performers used by the published model and link
to up to eight scenes with the strongest learning evidence. Those scenes are model
inputs, not necessarily explicit performer likes or dislikes.

Scene details separate long-term Appeal from Current Fit, show direct history, and
name contributing content features, performers, studios, and fit adjustments.
Expand **Why this score?** for the explanation or **Scenes behind this estimate**
for related-scene evidence when available. Individual input signals do not add
directly to Appeal because the model applies family weights and score bounds.
Missing evidence is distinct from a learned neutral preference; confidence describes
evidence strength, not the probability of enjoyment.

## Curate

Curate brings together Performer matchups (with its Ladder tab), Tag matchups, Tag questions, Tag sentiment, and Impact. Pair picks have
been retired; answers you gave earlier stay in **Manage → Feedback history** but no
longer change recommendations.

Clips in matchups, Tag questions, Why these?, and the preview wall start muted.
Click or tap a clip's speaker to hear it. In matchups you can listen to both
lanes at once, one clip per lane. Elsewhere, only one clip plays aloud.
Under **Manage → Settings → Playback → Preview audio**, choose **Remember** to
keep your choices in this browser. Sound follows each lane as you swipe through
a performer's clips and move to the next round. **Follow pointer or
swipe** plays only the clip under the pointer. On touch screens, swipe sideways
through a matchup lane to hear it; sound stays with that lane as you keep swiping
and move to the next round. Tap its speaker to silence it. In every mode, turn on
**Play audio from one matchup lane at a time** to have one lane mute the other.
If your browser blocks sound, click the speaker to start it. Clips only have
sound when Stash generated its previews with audio (**Settings → System →
Preview generation**).
On a phone, tap anywhere on the page once before the first swipe: browsers
keep pages silent until you do.

Some previews say little about who or what you're comparing, such as a
compilation's. Under **Manage → Settings → Matchup clips**, pick the tags whose
scenes performer, studio and tag matchups leave out of their clips. Child tags
count too. It only changes the clips: the same performers, studios and tags come
up, and your ladders and recommendations stay as they are. When every scene has one
of these tags, their clips are shown anyway.

To skip performers like that instead, turn on **Leave out performers with only
these scenes**. They no longer come up in performer matchups, tournaments or
**Fill the ladder**. They keep their place on your ladder, and you can still ask
for them by name.

### Performer matchups

Performer matchups ranks the performers in your recommendations by asking which
of two you would rather watch. Each card shows the performer's portrait, their
current place on your ladder, a short line about how often they appear in your
library and recommendations, and muted preview clips of their scenes (**S**, **M**
and **L** set the clip size, as in Tag questions). Press **Pick** on a card or the
**←** and **→** keys, **About the same** or **↓** for a tie, **Skip** or **S** to
pass, and **Undo** or **U** to take back the last answer. Every answer is saved as
you pick.

Curator chooses pairs where an answer would change most: performers who appear
often in For You but whose place is uncertain, including favourites you rarely
watch, and pairs whose places are close. Pairs of co-stars are mixed in; for them,
the loser of the answer keeps less of the credit for the scenes they share. Answered
pairs are not asked again.

To place someone in particular, **Climb** with them: type their name in **Pick a
climber** or click their row on the ladder. They climb from their place, taking on
the performers above them (one, two, then four places up) until they lose, then
Curator narrows in on their rung; someone new starts in the middle. About seven
picks place someone on a ladder of a hundred, and co-stars can come up too.
A bar above the pair shows who is climbing and how far they have come;
**Stop** ends the run, **Skip** asks a neighbour instead, and **Undo** steps the run
back too. At the end a note says where they now are on the ladder and who is right
below them.

The ladder follows your answers: it starts from what Curator has learned, then
moves each performer you have answered about to the place that agrees with the most
of their answers, so a pick shows on it right away. Recommendations take answers in
more gently, as a bounded adjustment next to what you watch (see below).

With **Names** on, the ladder also shows each performer's Stash rating (★) and
favourite (♥), whoever set them: you, or a ranking plugin. When enough of the
ladder is rated, performers whose place is far from what Stash says are outlined,
and **Check against Stash** above the pair places each of them in turn, biggest gap
first.

The chips next to **Your top 100 N% ranked** pick the mode. **Curator's picks** asks the
pairs Curator chooses; every other mode first opens a short setup in place of the
cards, showing who it would ask about, with a **Start** button:

- **Hold the crown**: your top performer (or anyone you crown instead) defends their place against ten dark
  horses they haven't met yet, from anywhere on your ladder: favourites, high Stash
  ratings, performers with lots of scenes, or ones you've barely ranked. The most
  dangerous comes last. A challenger who wins takes the crown and the card, and
  faces whoever is left that they haven't met. The end card says who held it and
  who took it.
- **Tournament**: 8, 16 or 32 performers (the top of your ladder, dark horses, or
  a random draw) knock each other out until one is left. **From: Whole library**
  draws from everyone Fill the ladder includes instead, performers you've never
  answered about too, placed where Curator expects them, so a tournament can be a
  way to meet new faces. Every tournament you play is kept, and its winner gets a
  🏆 on the Ladder tab. Round one pairs
  neighbours on your ladder, so every match is a close call, and each winner meets
  the winner next to them. A pair you have answered before is decided by that
  answer without asking again (marked ↺). The tree shows under the pair while you
  play, the current match outlined, and on the end card with the winner, which
  offers **Another tournament**; Hold the crown's end card offers **Another
  crown** the same way.
- **Quick round**: 60 seconds of pairs of performers you know (ones you've ranked,
  Stash favourites and rated ones, and your top performers), within Who, for points. A
  pick scores 100 and "Both the same" 50, plus up to 50 for answering within four
  seconds of the cards landing. Quick picks in a row build a combo, and the combo
  multiplies the points: 3 is **🔥 Hot ×2**, 6 **🔥 On fire ×3**, 10 **⚡
  Unstoppable ×4**. "Both the same", a slow pick or a skip breaks it; **🤷 Don't
  know** (↑) passes on a pair without an answer and keeps the combo. When Curator's
  own pairs run out, it asks close neighbours on your ladder, so the round never
  stalls. The end card shows your score, answers and best combo, and **New high
  score!** when you beat your best on that page (remembered in this browser), with
  **Another round**. Every answer counts like any other.
- **New faces**: a run of placements for performers you haven't answered about
  yet, most scenes in your library first.
- **Fill the ladder**: ranks your whole library, not only the performers that shape
  your picks. Everyone within **Who** with enough scenes (1, 3, 5 or 10+) comes up
  in turn: the least answered first, then the ones you haven't seen in a while.
  Two styles: **Pairs** (the default) puts two who still need answers against
  each other, near each other on your ladder (newcomers start where Curator's
  learned taste puts them), and about one pick in five matches one against
  someone 10 to 40 places above or below; every pick counts for both, so it
  covers the library in about half the picks. Pairs keeps one performer until
  they're ranked, so their dots fill, green for a win, red for a loss and yellow for
  about the same (**🎯 One at a time**); **🔀 Mix it up**
  puts two new faces up every pick instead, still the least answered first.
  **Climb each** gives one performer
  at a time a Climb run against their neighbours, 25 at a time, and the end card
  offers **Keep filling**. The setup shows how much of the library is ranked (say
  312 of 1,136), counting someone as ranked after the ladder's ranked number (above), and the
  chip shows the share while you play. **Include performers with scenes** leaves out performers with
  fewer scenes in your library. With **Sync ladder to Stash ratings** on, the whole ranking
  goes to Stash. Studio matchups have it too, using the studio page's minimum
  number of scenes.
- **Climb** suggests who to send up the ladder (favourites or high ratings low on
  your ladder, new faces, then the least answered) and has a search box for anyone
  in your library.
- **Who** limits every mode, and Curator's own pairs: everyone, favourites, the
  rest, or performers rated in Stash, narrowed further by a performer tag, a scene
  tag (performers in scenes with it) or a studio. All of them must match.
  Performers outside it are dimmed on the ladder.

Everything works from the keyboard (or a controller that sends keys): **1**–**7**
pick a mode (the number is on each chip), **W** opens Who, **/** jumps to the
search box, **Enter** starts a setup or goes on after a result, and **Esc** closes a
setup or a result, or stops a run. In a setup the arrow keys move between its
choices: **←** / **→** on a row of options picks the previous or next one. **L**
opens the Ladder tab and **M** comes back.

The ladder beside the question (a strip above it on a narrow screen) lists every
performer you have answered about, highest first. **Names** widens it, and **Whole**
or **Around pair** sets how much of it shows. After each pick the ladder re-sorts,
a chip says whether the answer was expected or moved someone, and the portraits fly
back to their rungs. The progress strip, **Your top 100 N% ranked**, has one
cell per performer; a cell fills a step per answer and is full once the performer
is ranked, in the same green as Fill the ladder's bar. Fill the ladder's **Your library is N% ranked** counts every performer in your library instead, so the two differ. Only matchups count: your viewing tells Curator how much you like someone,
not where they rank, so a well-watched favourite starts empty like anyone else.

**Ranked** means a performer (or studio) has had enough matchups for their place to
hold: 5 by default. **Ranked after** beside the strip's legend, on the Ladder tabs, in
Fill the ladder's setup and as **Matchups to be ranked** in Settings all change the
same number (1, 3, 5, 10 or 20), for every browser. It decides when a cell is full,
what Fill the ladder counts as done, who Curator stops treating as open when it picks
pairs, and who gets a Stash rating from the sync below.
Curator's comments react to each pick in your chosen chat voice.

Answers become a small, bounded adjustment to each performer's learned affinity,
fitted across all your answers so that beating a strong performer counts for more
than beating a weak one. Every five answers Curator updates recommendations, as
with Tag questions. **Review your answers** lists your answers with **Remove**, and
Why these? names matchups among a performer's evidence.

### Your ladder

The **Ladder** tab of Performer matchups (or **All ›** above the ladder beside the
pair) lists every performer on your matchup ladder, in order, with
how many answers and scenes each has and their Stash rating and favourite. Search,
filter (answered about, ranked, favourites, rated by you, rated by Curator) and
sort it (also by win rate); **Climb** goes back to the matchups and starts a climb
for that performer. Each row shows the performer's record, wins–losses(–about the
same) and the share won, and 🏆 for tournaments won; tap the record for the
head-to-head: how they did against each opponent, most met first, and the
tournament finals they reached. The dots before it are their latest 10 results,
oldest first: green won, red lost, yellow about the same, and empty for matchups
still to go before they are ranked. Studios have the same.
A run you left half way waits on the Matchups tab. Keys: **/** searches, **W**
opens Write, **Esc** or **M** goes back.

**Write to Stash ratings…** turns the ladder into Stash ratings, so you can sort and
filter performers in Stash itself: your #1 gets 100 (5 stars) and the last 20 (1
star), evenly by place. Choose the performers you've answered about or the whole
ladder, and whether to keep ratings set elsewhere (only unrated performers get one)
or replace them. A preview lists what changes before anything is written.
**★ To Stash** beside **All ›** on the Matchups tab's ladder opens the same panel.

After you've written once, the Ladder tab says when Stash's ratings have fallen
behind your answers, with **Update** to catch them up. To have that happen by itself,
turn on **Sync ladder to Stash ratings** in Settings: a few seconds
after your last pick, Curator writes the ratings of the performers you've answered
about whose place changed, keeping ratings you set elsewhere. Only ranked performers
get a rating, so nobody is rated off a pick or two, and the 5-to-1 stars are spread
over them. **Matchups before a rating syncs** in Settings can set another number
instead; the write panel's first choice follows it. A performer below it gets no
rating from Curator, and one Curator rated before (when the number was lower) gets
their earlier rating back, unless it was changed in Stash since.

Curator remembers every rating it replaces. **Restore earlier ratings…** puts them
back (or makes a performer unrated again), except where the rating was changed in
Stash since Curator wrote it. While Stash holds a rating Curator wrote, the model
keeps reading the rating from before, so writing the ladder never feeds back into
your recommendations; the ladder shows Curator's ratings in blue next to yours.

**Start over…** on the Ladder tab deletes every performer matchup answer, so the
ladder is built again from scratch. Nothing else goes: viewing history, Stash
ratings, studio and tag answers stay, and Restore can still put back ratings
Curator wrote. Your recommendations lose what those answers taught them. The
studio Ladder tab has the same for studio answers.

### Studio matchups

**Curate → Studio matchups** asks which of two studios you would rather watch, with
clips from each studio's scenes (your For You picks first). It works like Performer
matchups: **🎲 Curator's picks**, **🧗 Climb**, **👑 Hold the crown**, **🏆 Tournament**
and **⚡ Quick round** (keys **1**–**5**), a **🪜 Ladder** tab with your studio ladder,
and Climb from any studio on it.

Only studios with enough scenes to judge come up: **Studios with 10+ scenes** next to
the modes changes the minimum (1, 5, 10, 25 or 50), so a studio with one possibly
mismatched scene never meets one with hundreds. Your answers feed the studio part of
each scene's score, on top of what your viewing and Stash favourites already say. That
part is capped, so a studio can lift or lower a scene but never outweighs the rest.

### Tag matchups

**Curate → Tag matchups** asks which of two tags draws you more, with clips that have
one tag but not the other, and keeps a ladder of tags with a "not for me" line. The
chips next to the progress pick how pairs are chosen (keys **1**–**3**), and
**⚡ Quick round** (key **4**) runs 60 seconds of them:

- **Related pairs** (the default): only tags of the same kind, by StashDB category
  (two acts, two body types) or a shared parent tag. About one pair in five is a
  bridge across groups, marked "across groups", asked only where it decides
  something: a tag near your "not for me" line, or two groups' leaders (your top act
  against your top hair colour).
- **Any pair**: Curator's choice from all tags, the ones whose order would change
  your recommendations most.
- **Within a group**: a round inside one category (Hair, Acts, Locations) or among
  the children of one tag; pick a group or search for a parent tag.

The **🪜 Ladder** tab (or **All ›** above the ladder, or **L**) shows your tags **By
group**, each in the order your picks give it with the line marked where it crosses
the group; **All**, the one order the line cuts, with **Line below** on every tag;
and **Don't care**, the tags you took off, to bring back. Groups sit against each
other by what you watch and the bridge pairs; that only matters for which side of
the line a tag is on.

On a tag card, **Q** (left) and **E** (right) mean Don't care, and **Shift+←** /
**Shift+→** move the "not for me" line at that card (Not for me / Still for me).

### Tag questions

**⚡ Quick round** (next to New questions) runs 60 seconds of them with one tap
each: **👎 Less of it** (←), **👍 More of it** (→), **🤷 Don't know** (↑, keeps the
combo) or **Skip** (S), scored the same
way as a matchup quick round, with its own high score. Every answer counts like a
normal one.

Tag questions asks about the few tags where one answer would change your
recommendations most: tags common in what For You would show you, about which
Curator has little evidence or a confident guess worth checking. A guess is asked
as "Curator thinks you like this. Right?": **Yes** picks the matching slight step,
or pick another point on the scale. Each question shows the tag's Stash description, a
short reason, and up to six muted preview clips. Clips from scene markers carrying
the tag come first, labelled **Marker**, because they show the moment itself; the
rest are previews of scenes from your recommendations. **S**, **M** and **L** above
the clips set their size (Medium by default; Large shows two per row across the page),
remembered in this browser. Pick a point on the sentiment scale, check it, and press **Next**, or
press **Skip**; a skipped tag stays hidden in this browser for 30 days. Answers are
ordinary Tag sentiment answers, so you can review or clear them there (**See all
tags**). The questions keep coming until none are left that would change much: the
queue tops itself up in the background, and every five answers Curator updates
recommendations and reorders the remaining questions, so a tag your earlier answers
already settled is not asked next. Every answer is saved on **Next**, so you can stop
at any point. A ring beside the question count fills with each answer and shows how
many are left before the next update; while that update runs, a note says so.
**Apply my answers now** runs a model update straight away.

**Review my answers** goes through your own answers that most disagree with what
your viewing alone suggests, ranked by the size of the gap and how confident the
viewing evidence is. Answers with little viewing evidence are not compared. Each card
shows your answer, what viewing points to, and when you answered. **Keep** marks
it checked in this browser until you change it (or for 180 days), another point on
the scale plus **Save change** replaces it, and **Clear answer** plus **Save change**
removes it so viewing decides that tag again.

### Why these?

Why these? asks about one scene at a time. **Hits** shows the scenes you have played
that Curator rates highest and asks what makes them work for you; **Misses** shows the
scenes Curator rates lowest and asks what puts you off. Each card has a muted preview
(open it to see the scene) and chips to tap: up to three performers, the four tags on
the scene that say most about it in that direction, the studio, and **Just this
scene**. **Something not tagged…** finds a tag the scene shows but is not tagged with.
If Curator has it backwards, **I don't actually like it** (Hits) or **Actually, I'd
watch this** (Misses) turns the question around. Press **Next** once something is
picked, or **Skip**; a skipped scene stays hidden in this browser for 30 days.

Each tapped performer, tag, or studio is evidence for it in the next model update, a
quarter as strong as a direct tag answer, so a reason that comes up across several
scenes adds up. A missing tag counts as that tag. A turned-around question is a mild
correction for the scene itself, about a slight like or dislike rather than a thumb, and
Curator learns from it that much (without adding the scene to Prune review). **Just this scene** also counts for the scene itself,
in the answer's direction, but Curator learns nothing about its tags, performers, or
studio from it. Answered scenes are not asked again.

### Tag sentiment

**Moods** narrow every recommendation lane without changing your learned taste. A
mood hides scenes with any of its **Excluded tags** and, when it has **Included
tags**, shows only scenes with all of them, or with any of them when you choose
**Match any**. A tag's descendants count as the tag.
A mood can also set a range for **Performer age**, **Length** and **Resolution**. Age is
how old a performer was when the scene was made; one performer in the range is enough,
and you can choose whose age counts. Scenes missing a birthdate, scene date or file
details are kept, and the line under the ranges says how many there are.
Create, rename, delete, and edit moods under
**Manage → Settings → Recommendations → Moods**. Search and select tags as
in Performer Hunt; changes save automatically. Choose one mood or **Off** in the
recommendation dropdown; **Manage moods…** opens these settings.
The active mood defaults to Off and is remembered in a cookie in the current browser.
Mood definitions are shared, and edits apply on each browser's next recommendation refresh.
Deleting the active mood returns the browser to Off. Existing Mood mode exclusions
become a mood called **Together**, preserving the browser's previous On/Off choice.
An empty lane keeps the mood enforced. This filter applies to recommendations;
Similar, discovery, and ordinary Stash browsing keep their existing behavior.

Review tag beliefs and answer with a fixed sentiment from strong dislike to strong like.
The scale has seven steps: strong dislike, dislike, slight dislike, neutral, slight
like, like, and strong like. On a phone the labels above the tag questions slider are tilted to fit.
A direct answer is strong evidence rather than a hard exclusion. The separate
**Never** setting blocks matching content. **Neutral** is an explicit near-zero
preference, while **Clear answer** removes your direct answer or block and returns
the tag to behavior-derived inference. A tag you have not answered starts from its
nearest answered parent tag's answer (the mean, if several), at half the weight of a
direct answer; answering the tag itself replaces that. Never blocks are not passed
down this way. Answers are queued locally during transient failures. Direct answers affect
tag fit but do not count as separate behavioral corroboration. Search includes classified
local tags, including performer attributes and tags that currently appear on zero scenes,
so preferences can be declared before that content enters the library. An answer on a
performer attribute (a hair colour, a body type) other than **Neutral** counts toward a
scene's score like a content tag answer, but such tags never decide which scenes count
as similar or what Stretch offers.

### Impact

Impact compares model builds so you can see how your feedback changed preferences
and recommendations. Use **Manage** for tasks, backups, feedback history,
diagnostics, and settings.

## Insights

**Insights → Your taste** sums up what Curator already knows about you. It adds
no new modelling, and nothing leaves your Stash:

- **What you watch most**: tags the model is confident you like, ordered by
  how many of your watched scenes carry them. Each has a line showing its share of
  your watching per quarter. A tick marks the tags you rated yourself.
- **What sets you apart**: tags whose share of what you watch differs most
  from their share of your library. One list shows tags you watch far more of
  than your library holds (on at least 1.5% of what you watch); the other shows
  common library tags you mostly pass over. Each row shows both shares and their
  ratio.
- **Lately**: tags whose share of your watching changed most in the last 90 days.
- **Then and never**: performers, studios and tags you used to watch a lot (the
  Dormant lane's evidence), and the tags you like least.
- **In your words**: what you pick most often in Why these?
- **Rediscovered**: scenes you came back to after six months or more.

Windows end at your latest recorded play, not today. When the SFW Switch is on,
every card is blurred until you hover it.

**Insights → Taste map** draws your whole library as a chart. Every scene is a
dot, placed so alike scenes sit together, and the scenes you've watched glow.
Groups of alike scenes form coloured islands, each named by the tags that set it
apart, such as *Doctor & Hospital*; two tags that split an island between them read
as *A or B*. Tap an island to see the tags that are more common there than across
your library, with the share of its scenes that carry each, how much of it you've
watched compared with your average, the unwatched scenes that fit you best,
and **Explore**, which plays 12 of them as a Stash queue. Tabs below the map
list **Islands to explore** (islands you've watched less of than most, best fit
first), **All islands**, and performers with 10 or more scenes on the map by how
spread out those scenes are: **Most spread out** (scenes on many islands, 1.00 is as
scattered as your whole library) and **Most focused** (scenes in one place: a niche,
or one studio's way of tagging).

Use the search box on the map to find a scene or performer. Stash does the
matching, so titles, names and aliases all work. The map flies to the scene,
rings it and opens its island. Pick a performer, in the search or a spread list, to
light up all of their scenes at once; the panel then shows their scenes, watched
and not, the islands that hold most of them, and **Play** for the unwatched ones.

Scenes are placed by their descriptive tags: themes, roles, places and relations count
fully, clothing and how performers look count more lightly, and acts, finishers and
shot types don't count. So a MILF teacher scene sits near other teacher scenes, but a
little apart from young-student ones. Island names only use what a scene is about,
never looks. Curator works out what each tag is from its StashDB category; a few
activities StashDB files under acts count as themes, because they say what a scene is
about: massage, nuru, striptease, twerking, bondage, washing, yoga, cleaning and
dancing. Related tags count partly as each other. The tags of scenes with similar
descriptions help place it a little, which matters most for scenes with few tags; the
studio doesn't, so an island is a theme rather than one studio's tagging habits. Only
scenes with at least three such tags (a look counts as half) form islands; the rest
are placed beside the scenes they resemble and join an island when most of those
agree. Scenes that fit no island stay in the open sea; hovering one says which islands
it sits between, or that it has too few descriptive tags to place, which tagging it in
Stash fixes. Tags in the **Ignored tags** setting are left out of the map, and of Your
taste, tag questions and matchups too; add a tag there if it splits islands without
saying anything about the scenes, such as one your tagging adds to only some scenes
even though it fits nearly all of them.

The map is rebuilt during **Sync and build recommendations** when tags, studios
or descriptions have changed (seconds, even for libraries of tens of thousands of scenes). What you've
watched is read fresh every time you open it.

**Insights → Performer map** does the same for performers: every woman with
three or more scenes is a dot, placed by her looks and, more lightly, by the
kind of scenes she's in. The looks come from Stash's performer fields: age at
the time of her scenes, height, measurements (cup, waist, bust to hip),
natural or enhanced, ethnicity, hair, eyes and tattoos. Alike performers form
groups named by what they share, such as *Top hourglass · Age ≈38 · Enhanced*.
Natural and enhanced performers never share a group. Tap a group to see how
its looks are mixed, the performers you know best there, the unwatched ones
whose scenes fit you best, and **Explore**, which plays one unwatched scene from
each. Search works as on the taste map. Performers with missing fields are
placed by what is filled in.

## Find

Find opens on Expand. Connect StashDB and refresh its candidate cache to see external
leads; Similar also works with scenes already in your library.

Choose **Gallery** or **Detailed** from the **Display** menu in Expand,
Similar, Performer Hunt, or Shortlist; it is the same menu, with the same Size slider,
as in Recommendations. Find remembers this choice separately from Recommendations. Gallery, the
default, is the same card as in Recommendations, with the studio in the top-left chip
and the release date under the title. **Not interested** (👎) and **Send to Whisparr**
are one click away: on hover they appear as buttons along the bottom of the card, and on
touch screens as round buttons on its right edge. Shortlist sits top right on hover. The **⋯** sheet adds the scene's tags with Rate tags, and links to
Stash-box and to your library copy. A second chip says whether the scene is in your
library, already sent to Whisparr, shortlisted, a popularity wildcard, or one you hid
earlier; a scene in Whisparr also has its Whisparr button lit (it can still resend).
In Gallery, performers and the mixed Shortlist show as image tiles; switch to
Detailed for match details in full. External results and performers show still
images.

Expand scenes, StashDB Similar scenes, and Performer Hunt also offer **Deck**. Deck shows
one scene at a time so you can work through candidates quickly. It follows the view's
filters and sort and always leaves out dismissed scenes. Tap the card to see its
description, all of its tags, and a Stash-box link.

| Action | Touch | Keyboard |
|---|---|---|
| **Not interested** | Swipe left | Tap ← |
| **Not interested**, then say what put you off | Swipe left and hold until the bar fills | Hold ←, or Shift+← |
| **Shortlist** | Swipe right | Tap → |
| **Send to Whisparr** | Swipe right and hold until the bar fills | Hold →, or Shift+→ |
| **Skip** (no feedback) | Swipe up | ↑ or Space |
| **Undo** | Undo button | Backspace |

The buttons below the card do the same. If Whisparr is not configured, holding right
only shortlists. A Whisparr request waits three seconds before it is sent, so **Undo**
can still cancel it. **Undo** steps back one scene at a time and reverses that scene's
dismissal or new shortlist entry.

The **Virtual endless scrolling** switch in **Page settings** applies to Find too.
Both views load the next batch early as you approach the bottom.
They restore your position and nearby batches when you return from another Stash page.
Loaded cards retain their expanded controls while the browser skips offscreen
rendering. Turn the switch off to use pagination.

### Expand

Find and recommendation cards keep evidence and score breakdowns under **Why this?**,
with the remaining actions alongside it. Date, primary score, and tag/performer counts
share a row where space allows, above the description. Local tag ratings sit beside
the thumbs. External thumbnails open StashDB, so cards omit separate Open and Copy
buttons. Expand has pagination above and below its results; both controls preserve
the current filters and sort order.
On mobile, pagination uses compact first («), previous (‹), next (›), and last (») page buttons around the current page, all on one line.

Expand ranks a refreshed pool of StashDB scene candidates and related performers
against your local model. Refresh its cache from Curator or with the **Refresh Expand
cache** task, then browse candidates, save filters, or shortlist leads. The refresh
retains eligible leads found through Similar and Performer Hunt, updates their scores
after model changes, and drops scenes outside the recent-release horizon.

Expand reuses the last query's ordering across pages. Changes to candidates, filters,
blocks, tag equivalents, or local library matches invalidate it; shortlist changes
appear immediately. Unchanged pages load only their own candidate payloads, using a
database revision marker instead of scanning the entire pool.

Scene ownership matches use a local index of StashDB IDs and exact pHashes, including
scenes without StashDB links. Sync maintains the index; scene hooks queue targeted
updates that Expand applies before filtering. Metadata edits that leave IDs and
hashes unchanged preserve cached ordering. Existing installs populate the index
as part of background Expand refresh and force-rebuild, or during a full sync.
Refresh also applies queued scene updates, so opening Expand after it completes
does not need to initialize the index. If none of these tasks has run yet, opening
Expand starts a background initialization task as a fallback. Expand shows
“Checking your library…” and automatically displays candidates when the task finishes;
progress and any failures appear in Manage → Tasks. The “Prepare local scene matches”
task retries interrupted initialization. Profiling separates fetching, indexing,
pending updates, and loading the local matches. After bulk fingerprint generation or
changes made outside Stash, run a full sync to reconcile changes missed by hooks.

Saved filters and their defaults are stored in Curator's database and are shared
across browsers, including private browsing sessions. Plugin updates retain them.
Existing browser-only filters are imported when you open Curator in that browser;
if a name already exists in the database, the database version takes precedence.
Mark a filter **Default** to apply it automatically when reopening its view.
Choose a saved filter from the selector, or expand **Save current filters** to
name and save your current settings. The selector shows the matching saved name;
changing its settings shows **Current filters (unsaved)** until you save them.

Results come from a cached selection, not a search of the entire catalog. By default,
each refresh fetches up to 1,000 candidates within a 90-day release window; you can
adjust both in settings.

External results are metadata leads, not proof that a scene is available locally.
Filters and ordering apply before paging. The **Tags** and **Studios** boxes each
hold both included and excluded items: a new pick is included, and the **+**/**−**
switch on its chip moves it to excluded and back. Included tags must all be on a
scene; included studios keep scenes from any of them; an excluded tag or studio
always removes the scene. In Expand, Performer Hunt, and StashDB Similar both boxes
also search StashDB. StashDB tags come from the cached catalog (refresh Expand's
cache to update it) and match remote results by name and alias; StashDB studios
are searched by name, alias, or network and match the studio name on each scene,
so neither needs to exist in your library.
If Whisparr is configured, **Send to Whisparr** appears on external scene cards;
it sends only the scene you select. Curator remembers the send. Expand, StashDB
Similar, and Performer Hunt leave sent scenes out from the next load onwards, so
they don't crowd out scenes you have not decided on yet. A scene you just sent stays
in place, with its **Sent to Whisparr** badge, until the results reload. To see sent
scenes again, turn off **Hide sent to Whisparr** in the view's **Filters**. The
triage deck in Expand and Performer Hunt still includes them. Use
**Rate tags** to rate tags that map exactly to local tags.
Saved candidates appear in **Expand → Shortlist**.

To stop seeing a StashDB scene, use the thumbs down (**Not interested**) on its card in
Expand, StashDB Similar, or Performer Hunt. It stays hidden until you show it again;
it does not train your recommendations.
The card stays in place with **Undo** until the next load, then the scene is left
out of all three views. Shortlisted scenes stay in the Shortlist. To see them, turn
off **Hide dismissed scenes** in the view's **Filters**: hidden scenes return with a
**Hidden** badge and **Show again**.

To clear many scenes at once, scroll through the results and use **Hide N seen**
at the bottom of the screen. Scrolling down selects scenes: when a card's centre passes
the middle of the screen it gets a dashed orange outline, and the button marks every
outlined scene as **Not interested**. Reaching the end of a page selects the rest of what is on
screen. Scenes you shortlisted, sent to Whisparr, or already dismissed or restored show a
solid green outline with the reason from the start and are always skipped; scenes you
have not reached yet are never selected. With endless scrolling, everything you
scrolled past counts; with pages, only the current page does. **Undo** beside the count
restores the whole batch. The **Sweep** button next to **Filters** turns scroll selection,
its outlines and the bar off or on; the choice is remembered in this browser.
These scenes are not in your library, so a dismissal does not train the model
as scene feedback.
After **Not interested**, Curator may offer an optional **What put you off?** card,
anchored below the dismissed card, with the scene's performers, its studio if it is in your library, and its matching
local content tags. Each chip for a performer, studio, or tag in your library counts
against it the same way a **Why these?** reason does; Tag sentiment answers are not
changed. A performer who is only on StashDB is marked as one you're not into: Expand,
StashDB Similar, and Performer Hunt rank every scene with them lower, including scenes
found by later refreshes, and the card says so. If they later appear in your library
under the same StashDB id, the next model update counts the dislike against their
local profile instead. **Manage → Feedback history** lists these performers with
**Undo**. **Manage → Feedback history** also lists hidden StashDB scenes with
**Undo**. Showing a scene again keeps any reasons you gave.

### Similar

<figure class="capture guide-capture">
  <img src="{{ '/assets/showcase-find-poster.jpg' | relative_url }}" alt="Find's Similar view comparing a library scene with related scene cards below the Expand, Similar, and Performer Hunt tabs" width="960" height="675" loading="lazy">
  <figcaption>Similar results from the library for a selected scene.</figcaption>
</figure>

Open Similar from Curator or the **Similar** action on a Stash scene or performer.
Library results use content overlap and preference-aware performer profiles. Switch
to StashDB only when you want external candidates; local and remote results remain
separate and the reference entity stays visible.

| Source | What you get | Requirement |
| --- | --- | --- |
| **Library** | Related scenes or performers already in Stash | A synced Curator model |
| **StashDB** | External metadata candidates, ranked with local preferences | A configured StashDB stash-box |

Local matches use the configured page size. StashDB Similar keeps up to 100 matches
from one remote search and pages that stable result locally.

### Performer Hunt

Performer Hunt searches both local performers with a StashDB identity and performers
on StashDB. Select one to fetch their scene catalog directly from StashDB.
It compares exact StashDB scene links and separates
All, In library, and Not linked locally results; unlinked does not mean definitively
missing because local scenes without StashDB identities cannot be matched. Queries
follow StashDB pagination up to 1,000 scenes and disclose when that cap truncates the
result. Tag and studio filters apply to the fetched result.

Performer pages keep **Similar** and **Performer Hunt** in the collapsed
[Curator affinity bar](#affinity-on-detail-pages), alongside the score and confidence.

The film action on a StashDB Similar performer card opens the same hunt for that
*external* performer directly, so its full catalog is fetched from StashDB instead of
being limited to the bounded Expand candidate cache.

On Stash's **Performers** card grid, a compact Curator pill sits at the bottom right
of each portrait, above Ascension's badge when present. It shows affinity and the
Similar/Hunt actions.
The grid shares one affinity request while cards load.
Choose **Curator affinity** in Stash's **Performers** sort menu to order the full
filtered result by your current affinity estimate. The direction arrow switches
between highest and lowest affinity; performers without an estimate remain last.
Filters, pagination, and the existing card and list views still apply. Matching
performer IDs are cached for up to 30 seconds, so recent metadata edits may take
that long to change the result set.
In the same page's filter dialog, choose **Curator affinity** to compare the score
with a decimal value (for example, **Greater than 0.15**). It works with native
sorts as well as Curator affinity sorting, and filters before pagination. **Is
null** selects performers without an estimate; **Is not null** selects performers
with an estimate, including zero. Other comparisons exclude unestimated performers.

Stash's native scene card grids show a compact Curator pill over the thumbnail,
with Appeal, model confidence, a divider, and a **Similar** shortcut. It uses the
performer pill's design and sits at the bottom left, leaving native resolution and
duration visible at the bottom right.
The scene detail toolbar uses the same pill, including the **Similar** shortcut.
**Curator Appeal** in a scene list's sort menu orders
the full filtered result by long-term scene Appeal; scenes without a published
estimate stay last in either direction. The same filter accepts decimal comparisons
and **Is null**/**Is not null** for scenes without/with an estimate, including zero.
Native search, other filters, pagination, counts, duration, and file-size totals
apply to the matching scenes. Scores are looked up in batches, and sorting and
filtering run in the backend. This uses the existing published model's Appeal on
the -1 to +1 scale; Current Fit and lane ranking remain separate. Newly added scenes
may lack an estimate until the next sync and model build.

To work with a lane's scenes in Stash itself, add the **Curator Lane** filter in a
scene list's filter dialog and pick a lane. The list then holds every scene the
lane could show now, so you can select, tag, and bulk edit them as usual. A home
row's **View All** opens this list for its lane.

- **Curator Lane Picks** starts with today's rotated picks, the same draw the
  lane's home row and Curator page show in this browser, followed by the rest of
  the lane in rank order.
- **Curator Lane Rank** is the lane's full ranking from the published model. It
  changes only when the model is rebuilt.
- Any of Stash's sorts orders the lane's scenes by that field instead.

Stash's search and other filters narrow the lane. Mood, together mode, and the
lane page's own filters don't apply. On the **Scenes** page, cards you see in the
grid count as viewed for rotation, as on the lane page. With **Curator Lane
Picks** or **Curator Lane Rank**, a scene you open from the list is credited to
the lane; with Stash's sorts it plays as an ordinary Stash scene, so the model
doesn't learn from an order Curator didn't choose. The list shows a count but no
total duration or size, and it can't be combined with **Curator Appeal**. Save it
as a Stash filter to come back to it.

The **Hide exact PHash matches** filter is enabled by default. It also applies to
Expand and StashDB Similar scenes. Disable it to inspect candidates marked
**Likely local · exact PHash**; a matching PHash is strong evidence, not guaranteed
identity.

### Whisparr

When Whisparr is configured, Find gains a **Whisparr** tab. It lists every scene
Whisparr tracks and checks each one against your library by StashDB id:

| Status | Meaning |
| --- | --- |
| **Missing** | In Whisparr with no file and nothing downloading |
| **Downloading** | In Whisparr's download queue, with progress and any warning |
| **Not in Stash** | Whisparr has the file, but no Stash scene is linked to that StashDB scene yet. A Stash scan, then Identify, usually links it |
| **In library** | Linked to a scene in your library; the title opens it |

The tab opens on **Missing**, ordered by **Best match**: the match score Find gave the
scene, for scenes still in Find's cache, then the newest additions. **Search all N**
asks Whisparr to search for every missing scene shown, and **Search** on a row
searches for one. Searches for more than 20 scenes ask first, because each one
queries your indexers. Searched scenes move to **Downloading** once Whisparr grabs a
release; use **Refresh** to reload.

Select scenes with their checkboxes to search, monitor, stop monitoring, or remove
them together. **Monitor** lets Whisparr grab a scene when a release appears. Curator
sends scenes monitored and tagged `curator` in Whisparr; turn off **Monitor scenes
sent to Whisparr** in settings to send them unmonitored. **Remove** takes the scene
out of Whisparr only: downloaded files always stay on disk, and the scene no longer
shows **Sent to Whisparr** in Find. Filter by title or studio, or with **Sent by
Curator** show only the scenes Curator sent.

#### Rolling search

Sending many scenes at once would start one indexer search per scene, which can trip
your indexers' rate limits. With **Rolling Whisparr search** on (the default), a sent
scene is not searched right away. The background worker asks Whisparr to search for a
few sent scenes at a time instead: 3 every 15 minutes by default, best match first.
Scenes Whisparr does not find are searched again 2 hours later, then 6 hours later,
then daily for three days, then weekly.

A scene leaves the rotation once Whisparr has its file or it is in your library, and
waits while Whisparr is downloading it. A scene with a release date in the future
waits until that date. Curator stops searching for a scene 60 days after it was sent,
and sending it again restarts its searches. The rotation pauses while Whisparr reports
an indexer in backoff, at most 6 hours at a time, and for an hour when Whisparr cannot
be reached. Each search appears in **Manage → Tasks** as **Search Whisparr for missing
scenes**. **Rolling search interval**, **Scenes per rolling search**, and **Stop
searching after** in settings change the pace. With the rolling search off, **Search
Whisparr immediately** starts one search per sent scene, as before.

In **Find → Whisparr**, the **Rolling search** chip lists the scenes still being
searched for, and **Next search** sorts by when each is next searched. Each scene in
the rotation shows how often it was searched, when last, and when the next search
can run (never before the next round), or why it waits: its release date, or a
download in progress. Scenes the rotation found, gave up on, or stopped show that
too. A note above the list gives the pace and the next round, with a ring that
drains toward it and stays current while the tab is open, or why the rotation is
paused, including Whisparr's error when it could not be reached.

Use the clock button on a scene, or **Add to rolling search** for selected ones, to
put missing scenes into the rotation, such as scenes sent before the rolling search
existed. On a scene in the rotation, the same button, or **Stop retrying** for
selected ones, takes it out. Neither changes anything in Whisparr.

## Prune

Open **Manage → Prune** to review explicit dislikes, suspected poor fits, and
candidates marked for pruning. **Broad & unwatched** surfaces scenes from studios
that occupy a large part of your library but have barely been played. Use the
aggressiveness slider to include less certain model suspects. Review each item before applying the
configured tag. Applying or removing the tag changes Stash metadata only; it does not
delete a file or rewrite your feedback. Curator never deletes media, and the tag can be
removed from the same view or in Stash.

## Ranking plugins

Ranking plugins such as Ascension and Cherry Pick have you pick between two
performers. When one of them sends the ranking events described below, Curator
comments on each performer pick in a small chat strip in the plugin's own
window. It compares your pick with what it learned from your viewing alone,
leaving your ratings and favourites out so it never repeats the ranking back to
you: whether it saw the pick coming, found it close, or was surprised. Now and
then it adds what your history shows (plays, a recent watch, unwatched scenes,
a studio you keep coming back to), a physical trait your viewing favours, or a
note on the session: a streak of agreement, a rematch, a run of winners who
share a trait, an upset. Undo in the plugin takes the pick back out of Curator's
count. When the plugin shows a result, such as a bracket's champion, Curator
sums up the session and offers the winner's best scenes for you, with **Play
picks**.

Curator says nothing before you pick, so it never steers your choice. Your
ratings reach its model at the next update as usual; the comments change
nothing on their own. The **×** on the strip hides them until you reopen the
ranking plugin, and **Hide comments in ranking plugins** in **Manage →
Settings → Page settings** (or Stash's plugin settings) turns them off.

### For ranking plugin authors

Curator listens for three `CustomEvent`s on `document`:

- `stash-ranking:match` after each pick: `winner` and `loser` (`{ id, name }`,
  and optionally `rating` and `change`), and `draw` when it is one.
- `stash-ranking:undo` when a pick is taken back, with the same `winner` and
  `loser`.
- `stash-ranking:result` on a result screen: `kind` (`"champion"` or
  `"placement"`) and `item` (`{ id, name }`).

Each carries `source` (the plugin's name), `itemType` (`"performer"`,
`"scene"` or `"image"`; Curator comments on performers), `slot` (an empty element
in your window that Curator may fill, kept for the whole session) and
`close()` (closes your window before Curator plays a scene). A `sessionId`, when
you send one, ties the events of a session together even when your window
draws a new slot; without it, a new match slot starts a new session. Send a
pick before you record it if recording it can open your result screen, so the
result always follows its match.

## Same tags

**Manage → Same tags** helps when a library carries two names for one thing, such as
**Blond Hair** and **Blonde Hair (Female)**, or a studio's tag next to the StashDB
one. Each name then gets its own taste, its own share of what you watch and its own
answers. Same tags suggests pairs that look like one tag and says why: most scenes
with either carry both, the names match apart from wording (a "Female" qualifier, a
plural, a common synonym), StashDB lists one as an alias of the other, or, under
**Maybe a narrower kind**, one name adds a detail and nearly all its scenes carry the
other tag too.

**Treat as one** groups the pair; **Not the same** keeps it apart and stops
suggesting it. **Group tags yourself** groups any two tags on your scenes, or adds a
tag to an existing group. **Counted as one** lists the groups, with **Count
separately** (↺) to undo one. A group is shown under its general tag, or the one on
more scenes. Curator counts a group as one tag for scoring, viewing patterns, tag
answers (several answers in a group are averaged), Why these? taps and StashDB
results in Find. Grouping starts a model update. Stash's own tags are not changed, and
**Never** still applies to the tag it was set on.

## Tag kinds

**Manage → Tag kinds** shows what Curator counts each tag as. Every tag on your scenes
has a kind: **Theme** (what a scene is about), **Act**, **Clothing**, **Performer
look**, **Technical**, or **Ignore**. Curator picks the kind from the tag's StashDB
category, a parent tag's category, and a few defaults, and each row says why. The page
opens on **To check**: tags StashDB doesn't know, where Curator guessed from the name;
pick the right kind, or ✓ when the guess is right. Search, or pick a kind to browse
it, to change any other tag; tags on fewer than five scenes show up only in a search.
**Your choices** lists the tags you changed, and ↺ puts one back to Curator's default.
A choice changes how the taste map uses the tag (themes shape islands and their names,
clothing and looks count lightly, looks never name an island, acts and technical tags
are left out). It also changes how recommendations count it: looks count as performer
traits, and technical and ignored tags don't count toward your taste. Changes start a
model update. Tags in the **Ignored tags** setting stay ignored until you remove them
there. On the taste map, tap a tag on an island to open it here.

## Viewing history

**Manage → Viewing history** shows every play Curator knows about, newest first, one
row per watch. A row joins Curator's player sessions with the play Stash recorded at the
same time; a play Stash recorded elsewhere (another device or app) shows as *Stash
history*. Each row says whether it counts and why not: *paused* or *your choice*.

- **Thumbs up** / **thumbs down** on a row say what you thought of that scene, also
  long after watching. They are the same thumbs as on the scene's own page.
- **Don't count** / **Count** on a row changes that play; select rows to change several.
- **Don't count [the last hour / today / the last 7 days] → Apply** covers a period.
- **Pause learning** at the top switches the *Pause learning from viewing* setting.
  While it is on, new plays are kept but not counted. **Count them** counts the plays
  from pauses afterwards.
- Every change shows **Undo**. Nothing is deleted, and Stash's own history is not
  changed. Recommendations follow after the next model update.

See [Privacy](privacy.md#choosing-which-viewing-counts) for what a play that does not
count leaves out, and how the Incognito plugin differs.

## Routine maintenance

- Curator's background worker can apply pending model updates and recent-play syncs;
  optionally schedule Expand refresh, sync/build, and backups in plugin settings.
- Automatic and scheduled tasks wait while a Curator page is visible, then resume
  90 seconds after its last heartbeat. This applies across tabs and users. Tasks
  you start explicitly still run; a task already running finishes normally.
- On Linux containers, the worker uses half the container memory limit as a soft
  Go memory budget, leaving room for Stash and build subprocesses. An explicit
  `GOMEMLIMIT` takes precedence. The worker also collects garbage more often than
  Go's default (`GOGC=50`) to lower build peak memory; an explicit `GOGC` takes
  precedence.
- Sync after meaningful library or metadata changes; a full sync reconciles deletions and
  tag merges that targeted entity hooks do not cover.
- Run the first sync/build before expecting recommendation lanes to contain results.
- Plays recorded by Stash are imported automatically after Curator playback so cooldown and
  recovery stay current; the **Sync recent plays** task can also be run manually.
- Changes to scenes, performers, studios, and tags in Stash are queued through entity
  hooks and imported before the next model update. They do not appear immediately.
- Back up before plugin updates and before uninstalling.
- Treat Blind Spots and external results as exploration, not guaranteed matches.
- If Curator feels stale, check task status and run the normal sync before a full one.
- While a model update runs, **Manage → Tasks** shows it stage by stage (syncing,
  describing your scenes, learning from plays and ratings, weighing tags, performers
  and studios, scoring, saving, then lanes and pages) with an estimate of the time
  left, based on how long the same task took last time. The task indicator in the
  header names the same stages. When it finishes, a note links to your new picks.
- Enable profiling only while measuring a reproducible slow operation; retained
  traces stay local until cleared. `worker-*` traces measure actual background
  execution; task traces without that prefix measure the request to enqueue work.
