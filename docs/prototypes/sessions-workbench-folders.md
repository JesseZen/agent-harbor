# Sessions workbench manual folders

A folder is a Harbor-local classification, not a working directory. A saved session can belong to at most one folder. An absent mapping is **Unfiled**. Folder operations never stop clients, delete sessions, change credentials, edit conversations, or move project files. Existing unfiled records need no migration.

The controller submits explicit visible record IDs for filing and the folder values it showed when reviewing those IDs. An unknown target, duplicate ID, or changed membership rejects the whole filing operation. Other layouts can also consult the same folder index; they do not own a separate copy.

Dissolving a folder requires an exact review of its current members. It removes only the label and puts those members in Unfiled. Immediate undo can restore exactly that folder and its members while the receipt is current. It cannot undo a later classification, overwrite a reused name, refile other records, or restore deleted sessions. A no-op does not consume a revision. Folder state is local to Harbor's workspace; cross-machine sync is not implied.

## Controller integration

- `readWorkbenchFolders(root)`: returns empty Names and ByID for a new workspace without creating files. Absent/corrupt are distinct. Unsupported/damaged versions fail closed and are not overwritten.
- `createWorkbenchFolder` trims spaces, normalizes Unicode, and rejects duplicate/colliding names, control characters, `/`, `Unfiled` and `All folders`. The latter two are UI views, not saved folders.
- `assignWorkbenchFolder(root, reviewedTargets, priorMembership, folderName)`: `""` destination means Unfiled, not All folders. An exact immutable review is passed from the shared controller. Unverified/external eligibility is decided by the controller; the index independently rejects external/missing/duplicate IDs.
- For dissolution compare `workbenchFolderMembers(index, name)` with the review shown. To undo call `restoreWorkbenchFolder` with the same name/member IDs and the successful dissolution's returned `Revision`. Folder-only changes remain reversible; deletion permission is never saved here.
- The canonical batch delete may use `withWorkbenchFolderIndex` to recheck a reviewed folder filter and remove metadata for successful deletions. Lock order is **folder index → tag index → session store**. Do not call another folder-index operation inside the callback. Record deletion remains the common service's responsibility. If it succeeds and metadata cleanup later fails, report the real deletion and a cleanup warning separately.
- Membership dangling after a pre-existing external/single-record deletion is inert: filter/selection always starts with extant saved records. A folder cannot recreate a missing record. Versioned index writes are private atomic replacements under the lock; session records are outside this file.

The tests commit metadata through real isolated SQLite fixtures and compare record hashes independently before and after. They cover persistent manual classification, no-op/retry safety, reversible dissolution, concurrent edits, stale scopes, untrusted sidecar input, and generated state transitions.
