# Prototype B: Facet Desk

A keyboard workbench for people who repeatedly sort and tidy a large session library. `b` in Sessions, or `ah sessions desk`, opens it. This is an isolated prototype, not an instruction to enable it by default.

**Keep intentions separate.** A lens changes what you see. A mark says “work on this later” on this visit. A #label describes a session across visits. Moving the cursor selects nothing; changing a lens cannot silently widen an action. The original Sessions screen is unchanged when this desk is closed.

| Control | Meaning |
|---|---|
| 1 / 2 / 3; Tab / Shift+Tab | Focus Lenses, Sessions, Basket. Under 80 columns these become separate views. |
| ↑/↓ or j/k; Home/End; PgUp/PgDn | Move / jump within the focused view. |
| Enter on a lens | Toggle the status, project or label. Different dimensions intersect. |
| /; c | Type a search over title, ID, project or labels; clear filters without clearing marks. |
| Space in Sessions / Basket | Mark a record / remove its mark. The cursor is independent. |
| t / T | Add or remove a personal label on **visible** marked records, after review. A live identified record may be labelled but cannot be removed. |
| x; Enter / Esc; y | Review removing visible, safely ended records; cancel by default; confirm only with y. |
| r | Reopen the per-ID receipt. On partial failure it opens automatically. |
| Esc | Close a prompt or return to Sessions. |

On wide terminals the left rail shows counts in the whole library, the centre shows the active lens intersection, and the basket shows **in view** versus **hidden**. Names are not identities. Project keys use Harbor project IDs, falling back to the full normalized path; colliding basenames are disambiguated in the rail. A confirmed review contains full record IDs. Hidden marks are not destructively actionable even when the basket has focus.

Review is intentionally *best effort*, not a cross-record transaction or undo. Each frozen ID is checked again; changed/departed/unsafe records are reported as skipped without rolling back successful removals. The reviewed identity, name, runtime target and any active #label filter must still match. Native Harbor's guarded Remove is used; the desk never stops a process or deletes client transcripts. Concurrent label changes are serialized, and removing a record also retires its label entry. Opening the feature does not migrate existing records. A label file is only created by an edit.

**Limitations of this prototype:** labels are flat and local to a Harbor bridge home, not collaborative, client-synchronized folders. It does not change official client software. No drag-and-drop or claim of 100k-row performance. Counts are totals, not projected counts after every other filter. Extremely short terminals can’t display the complete review without resizing.

## Replay without touching real sessions

Go from `bridge/` in an isolated Linux checkout:

```sh
go test -run '^TestFacetDesk' -v .
```

The tests use temporary homes and synthetic session IDs. They exercise real SQLite/Harbor removal and tag persistence, duplicate project basenames, protected records, per-ID partial failure, a mid-review label change, concurrent label merges, 2,400 seeded state cases, all 512 three-record mark/visibility/eligibility masks, narrow output cell widths and a 2,000-row navigation workload. The bounded model is not a proof of the binary.

For repeatable native-terminal evidence, create a fresh `/workspace/harbor-sessions-facet-b.XXXXXX` directory on the test host, set `LAB` to it and run:

```sh
go build -o "$LAB/ah" .
go test -c -o "$LAB/bcheck" .
cp ../docs/prototypes/evidence/facet-desk/{evidence,xshot}.py "$LAB/"
python3 "$LAB/evidence.py" "$LAB" 120x30
python3 "$LAB/evidence.py" "$LAB" 57x24
```

Requires Xvfb, xterm, tmux, Python 3, libX11, and a monospace font. The harness opens a private X server, private tmux socket and private bridge store, creates 12 fixture records, drives the native executable with keys, records raw terminal cells, and captures the pixels of the xterm window. It does not connect to an agent provider. Helper seeding refuses a non-lab path or a non-empty store. The screenshot helper has no Python module dependencies.

