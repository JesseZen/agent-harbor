# Sessions workbench

Open **Sessions → Facet desk** (`b`) to organize several sessions. The usual Sessions list, Enter-to-open behavior, and single-session actions stay where they were. You can also open the workbench from a terminal with `ah sessions desk`.

In **Settings → Sessions → Session layout**, choose which presentation the workbench opens with. This setting saves immediately after **Use layout**.

| Layout | What's in front |
| --- | --- |
| **Facet Desk** (default) | Project, status, labels and folders on the left; the current marks on the right. |
| **Facet Desk + Preview** | Adds a verified, read-only preview of the focused row when the terminal is wide enough. |
| **Smart Lens** | Saved rules on the right. New sessions that match a rule appear on their own. |
| **Inbox** | Sessions grouped by status, with manual folders alongside. |
| **Work Journal** | A numbered list of records to come back to. Saving an entry does not mark it for removal. |

The layout does not own data. The same labels, folders, saved lenses and journal are available in every layout. Filters and current marks stay in place when you change layouts in an open Harbor window. The layout and organization data survive a restart; transient marks and any pending removal review do not.

## Browse and organize

- Use **1–3** or **Tab** to move between Lenses, Sessions and Basket. Small terminals show one pane at a time. **/** enters a query; **c** clears filters without clearing marks.
- **Space** marks a visible record. The focus cursor is not a mark. A hidden mark is held for later, never included in a bulk action just because it remains marked.
- **t / T** adds or removes a custom label on reviewed, visible marks. Sessions can have more than one label.
- **l** opens saved lenses. **n** names the current filter, **Enter** applies a saved rule, **e** replaces it with the current filter, and **d** removes the rule. The rule stores conditions, not a list of IDs. If a saved category no longer exists, it matches no records; it does not silently fall back to All.
- **f** opens folders. **n** creates one, **Enter** filters, **m** files reviewed marks into the focused folder, and **d** dissolves it. Dissolving moves its records to Unfiled without removing sessions.
- **w** opens the journal. **a** records visible marks for later, **Enter** jumps to a still-visible item, **Space** explicitly toggles a mark, and **d** removes the intent only. Deleted or missing records remain visibly missing until you remove their journal entry.
- **p** toggles a split preview when there is room or opens a separate preview on a narrow screen. **P** opens the focused preview as its own screen. **Esc** returns. Preview is available in all layouts; the Preview preset enables the split by default. External or unverified sessions show no private contents.
- **s** opens the layout row in Settings. **?** shows help. **R** reloads the organization index if another Harbor window changed it.

## Remove multiple Harbor records

Press **x** to review exactly the current visible marks by their full stable IDs. **Enter** or **Esc** cancels without changes; **y** confirms. No layout, journal entry, cursor move, or filter change grants approval. Running, stopping, unverified, and stale records cannot be removed in bulk.

Harbor rechecks every approved record before the first removal and again when committing each record. If a window is too small to show a legible approval, resize before confirming. A race after preflight can result in a partial success; the receipt lists exact completed IDs and the blocking record. **r** reopens that receipt. Harbor removes records from its own store; it does not stop clients, delete client history, or patch the agent client.
