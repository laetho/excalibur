<p align="center">
  <img src="excalibur.svg#gh-light-mode-only" alt="Excalibur logo" width="180">
  <img src="excalibur-dark.svg#gh-dark-mode-only" alt="Excalibur logo" width="180">
</p>

# Excalibur — The board of legend

A Wails v3 desktop wrapper for Excalidraw with local `.excalidraw` boards, NATS JetStream Object Store sources, and live collaboration over NATS subjects.

## NATS collaboration

Remote boards use NATS as both their shared storage and collaboration transport,
without a separate collaboration server:

- a per-bucket JetStream stream retains versioned element updates;
- JetStream Object Store holds immutable snapshots, images, oversized updates,
  and an ordinary `.excalidraw` materialization;
- JetStream KV elects one snapshot compactor and indexes the active snapshot;
- one shape library is shared by all boards and buckets on the same server and
  syncs live between clients;
- Core NATS carries only ephemeral pointer presence; and
- a persistent local outbox makes edits durable before remote replication, so
  drawing and board navigation remain safe while the server is unavailable.

Clients restore the latest snapshot and replay retained updates in order.
Excalidraw's element versions and reconciliation rules merge concurrent drawing
changes; snapshots preserve deletion tombstones, while shared canvas background
changes use deterministic Lamport-style version metadata. The UI reports
`Synced` only after local outbox replication and ordered replay/application have
both completed.

See [docs/nats-collaboration.md](docs/nats-collaboration.md) for the architecture,
subjects and storage layout, durability model, join/replay flow, compaction, and
consistency behavior.

## Development

Requirements: Go 1.26+, Node.js, pnpm, [Task](https://taskfile.dev/), Wails v3, and its platform dependencies.

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
cd frontend && pnpm install
cd .. && task dev
```

Build for the host with `task build` and run checks with `task test`.

`task dev` starts both Wails and a local JetStream-enabled NATS server at
`nats://127.0.0.1:42222`, with persistent development data in `.dev/nats`.
Run only the server with `task dev:nats`. An already-running local server is
reused after verifying that JetStream is available. Add the local URL in Settings; NATS
username/password or a standard `.creds` credentials file are optional. Credentials-file
contents remain on the native side and are loaded directly by the NATS client.
Set `EXCALIBUR_DEV_NATS_PORT` to use another development port. The former
`EXCALIWAILS_DEV_NATS_PORT` name remains supported for compatibility.
`task run` also starts or reuses this server while running the built application.

## Slides

The Slides panel turns a board into a presentation. **Capture view** stores the
current camera as a slide; **Present** walks the deck with the arrow keys, space,
and Escape. Slides are saved inside the board file (`excalibur.slides`), so they
travel with it and sync to collaborators like any other scene data.

A slide stores the scene box it shows (centre plus size), not a scroll offset, so
framing survives a window resize and the presenter always shows the whole box,
letterboxed when the window has a different shape. Anchors written by earlier
versions only carry a zoom: those fill the viewport at that zoom, which is what a
box of `viewport size / zoom` means, and the first time one is edited it gets a
real box.

Rows stay quiet: the framing numbers sit behind a chevron in the row's button
strip, and moving a slide up or down the list animates the rows to their new places
so a reorder reads as a move rather than a jump.

The panel's **Transition** section decides how the presenter travels between
slides. It is a cubic-bezier easing plus a duration in milliseconds, drawn as a
curve with presets for the shapes worth reaching for — Cut (0 ms, an instant
switch), Linear, Ease, Glide (the default, an ease-out), Ease in, Ease out,
Smooth, and Overshoot, which passes the target and settles back. The curve is the
editor: drag either control point and the easing follows, with the tangent lines
showing which way each handle pulls. x stays inside 0-1 the way CSS requires, while
y is free, so a handle can be pulled above the square — the plot sits in the middle
of its box with room around it for exactly that. Duration is the one number in the
section; it is set in milliseconds, and Cut is simply zero. The transition belongs to the deck, so it is saved in the board file
and syncs with it.

Presenting can be corrected in place: **Edit** next to Exit (or ⌘E / Ctrl+E)
drops out of the presentation onto the frame that is on screen, so a slide that
looks a little off can be fixed without leaving, finding the row, and starting
again. Saving or cancelling the frame returns to presenting that same slide, and
Exit still restores the view the presentation started from.

Each row in the panel has a frame button that opens the framing editor for that
slide: the camera pulls back a little and a purple bounding box appears over the
region the slide shows. Drag the box or its eight handles to reframe, then save
with the button at the bottom of the canvas or with Enter; Escape (or closing the
panel) drops the change and returns to the slide as it was. The box follows the
canvas if you pan or zoom while editing, and the editor never touches the undo
stack, so reframing a slide is not a drawing edit.

## Merlin assistant

Enable Merlin in Settings and configure the URL and model for your
OpenAI-compatible API. A floating Merlin button with a sparkle icon at the top of the canvas toggles Merlin's
expandable panel beside the canvas, so the panel never covers the drawing. The
URL may be a server root, a `/v1` base URL, or the full `/chat/completions`
endpoint. API keys are optional.

The chat harness advertises `get_canvas_file` for reading the current
`.excalidraw` JSON, `apply_canvas_operations` for granular add/update/delete
element edits, and `apply_slides` for building the board's presentation. The
model must inspect the current file first; edits are validated, limited to 100
operations, rejected if the user switches canvases, and applied through
Excalidraw's normal undo, save, and collaboration paths. Canvas data is sent
only when the model calls the read tool. The harness supports iterative
inspect/edit cycles for larger requests, with a bounded tool budget and a final
tool-free summary turn to prevent runaway loops. The panel keeps chat local to
the current app session.

Merlin can also build the board's slide deck, from the Slides panel's
**Generate with Merlin** button (hidden while Merlin is disabled in Settings) or
from a typed request. Both run the same procedure: read the board once, group
the elements into the ideas the audience should see in reading order, then call
`apply_slides` once with the whole deck in presentation order. The button keeps
slides an existing deck already has when they belong in the new one, so a
hand-captured deck is never dropped silently.

A new slide names the elements it shows (`elementIds`) and the presenter frames
their combined, padded bounding box, so framing needs no coordinates and the
model never divides by the viewport size; the padding also keeps a lone label
from being zoomed until it fills the screen. `region` remains for the whole-board
overview, taken from `bounds`, and for empty areas of the board. An existing
slide is kept by the id the read tool reports, which is how a deck gets
reordered or renamed without reframing it. The backend validates the deck (ids
that exist on the board, one framing per new slide, one entry per kept slide, at
most 60 slides) and emits it to the canvas, which turns regions into camera
anchors with its live viewport size and saves them through the normal board
path, so decks travel inside the file and sync to collaborators like any other
scene data. A deck Merlin builds opens the Slides panel and raises a toast, so
pressing Present is the only step left.

Slides appear in the panel while Merlin is still writing them. The streamed
`apply_slides` arguments are parsed as they arrive, and each slide that is
complete and resolvable is shown as a draft, so a deck builds up in front of you
instead of landing all at once. The draft is display state only: the deck is
saved when it passes validation, which means a turn that dies midway cannot
leave a half-built deck on the board.

A deck turn is also the cheap case rather than the expensive one. It reads the
board in a flat form (`id`, `type`, geometry rounded to whole scene units, text),
because framing a slide needs no styles, bindings, or point lists: a 455-element,
2.6 MB board that costs about 70k tokens as an edit view costs about 11k as a
deck view. It advertises only the read and slide tools, and it ends as soon as
the deck is saved, so the harness writes the reply itself instead of paying for
another pass over the board to have the model describe its own deck.

The read tool returns a compacted view of the board, not the file bytes. Image
payloads in the `files` map are reduced to their id, mime type, and size, and
Excalidraw's per-element bookkeeping (`seed`, `version`, `versionNonce`,
`updated`, `index`) is dropped, which turns a multi-megabyte board into a few
hundred kilobytes. The view is capped at 384 KiB so the request stays below the
body limit of the gateway in front of the model (nginx answers `413 Request
Entity Too Large`): a board over that budget first loses freedraw points, group
ids, bound-element lists, and arrow path points, then falls back to identity,
geometry, and text only, and finally to as many elements as fit plus counts of
what was left out. Any reduction is reported to the model in a `note` field, so
it tells the user which parts of the board it could not see instead of guessing.
Freedraw elements report a `pointCount` in place of their sample points.

For direct edit requests, the harness forces an inspect-then-edit tool sequence
instead of accepting a printed JSON “blueprint” as a successful canvas change.
Models that ignore the required tool are retried and ultimately return an
explicit error without claiming that the canvas was modified.

While a turn runs, the panel shows a single loader line naming the current step
("Reading the board", "Drawing", "Building the deck", "Wrapping up") instead of
the raw stream of
reasoning and tool output. The label switches before each step starts, so it
already says "Drawing" while the model is generating the edit rather than after
it lands. Reasoning stays available behind a collapsed "Thinking" disclosure
that toggles from anywhere on the card. Answers are capped to a short summary —
at most two sentences or three bullets — so the panel reports what changed
rather than repeating coordinates, IDs, or the operations that were sent.

The harness prompt also carries the diagram conventions Merlin follows when
asked to draw: a grid layout with 200-300 unit horizontal and 100-150 unit
vertical gaps (or a radial layout for mind maps), the `#a5d8ff` / `#b2f2bb` /
`#ffd43b` / `#ffc9c9` fill palette on `#1e1e1e` strokes, `fontFamily: 5` labels
bound to their containers, and per-type shape budgets. The budget is enforced,
not just advised: a diagram request whose operations exceed 24 element changes is
rejected by `apply_canvas_operations` with a message telling the model to redraw
a smaller version, so a request for fifteen classes becomes a readable subset
plus a list of what was left out.

Answers to questions get a structured form instead of a summary: a short
heading, real bullet lists, and emoji the model chooses for scanning. The panel
renders a small markdown subset (headings, bullets, numbered steps, bold, italic,
and inline code) itself, so the model never has to emit HTML and the chat needs
no markdown dependency.

## Morgan le Fayl

Morgan le Fayl is a two-pane file manager for the boards folders on this
computer and the NATS buckets in the sidebar. Toggle it with **⌘F** (View →
Morgan le Fayl) or the split-pane button in the sidebar. Each pane can show a
local boards folder or a bucket, and the panel is confined to those roots, so it
never reaches outside them.

In Settings → Boards, **Sidebar folders** controls how the sidebar opens folders
and buckets: **One at a time** (the default) opens only the active one, while
**Open freely** keeps several board lists open at once.

Drag a selection onto the other pane (or onto a folder row) to **move** it, or
hold **⌥/Alt** while dropping to **copy**. **Move over** and **Copy over** appear
in the panel header as soon as a pane has a selection and do the same without
dragging. The same actions are in the right-click menu, along with rename, new
folder, reveal, and trash. Drag and drop works across local and remote: a move
into a bucket copies the file and trashes the local source, while a move out of a
bucket deletes the remote object permanently (there is no Trash in a bucket, so
the right-click action is "Delete Permanently…" with a confirm dialog). Deleting
a local file moves it to the OS Trash, never removing it outright. Name
collisions prompt per-file Skip / Overwrite / Rename choices.

The folder button in a pane's header works inside that pane: in a local folder it
creates a subfolder there, and in a bucket it creates a new bucket on the same
server (a bucket is the only folder a NATS source has), then opens it. It only
asks for a name.

## Platform builds

Wails v3 can produce the desktop targets below. The macOS task uses Wails'
CGO-free backend so the universal app bundle can be cross-compiled:

```sh
task build:linux    # Linux AMD64
task build:macos    # macOS universal (Intel + Apple Silicon)
task build:windows  # Windows AMD64
```

Outputs are `bin/Excalibur`, `bin/Excalibur.app`, and
`bin/Excalibur.exe`, respectively. The GitHub Actions workflow also builds and
uploads each target on its native runner. Artifacts are unsigned; public
distribution still requires Apple Developer ID signing/notarization and Windows
code signing. A cross-compiled macOS bundle must be tested and signed on macOS.

## Releases

Push an annotated semantic-version tag to publish a GitHub Release:

```sh
git tag -a v0.1.0 -m "Excalibur v0.1.0"
git push origin v0.1.0
```

Release tags must have the exact form `vX.Y.Z`. The workflow uses the tag as the
native application version, builds all three desktop packages, generates
`SHA256SUMS`, and publishes the packages with automatically generated release
notes. The release is published only after every platform build succeeds.

To recover or publish an existing tag manually, run **Cross-platform build and
release** from the repository's Actions page and enter that tag in
`release_tag`. Manual releases always check out the existing tag itself; they do
not create tags from the branch selected in the workflow form.

NATS sources require a server with JetStream enabled.

## Copyright

Copyright © 2026 [github.com/laetho](https://github.com/laetho) and
[github.com/niklashaakonsen](https://github.com/niklashaakonsen).
