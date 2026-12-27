# HyPlug Migration: JobAdder extraction

> **About this repository:** the ready-to-run Windows tool is in this folder
> (`HiringPlugMigration.exe` and the `.bat` launchers); its Go source, tests and
> web interface are in [`source/`](source). The executable is built from
> `source/` with Go 1.27.3 and
> `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags='-s -w'`,
> which reproduces it byte for byte; CI checks this on every push.
>
> | | |
> |---|---|
> | Executable | `HiringPlugMigration.exe` (Windows x64 console app, Go 1.27.3, CGO disabled) |
> | SHA-256 | `99945d08483b7fbdd8b8b9dafd4fee9af0a92209e3fd4065b3ea06cb21246e69` (also in `SHA256SUMS`) |
> | Network | Talks only to `api.jobadder.com`, `id.jobadder.com`, JobAdder's object-storage redirects and, if you use **Send to HyPlug**, the HyPlug address you enter; the UI listens on `127.0.0.1` only |
>
> Download or clone the repository and keep the `.exe` and the `.bat`
> launchers in the same folder; the launchers look for the executable next to
> themselves. To verify the download in PowerShell:
> `Get-FileHash .\HiringPlugMigration.exe -Algorithm SHA256`

A separate Go application with a local browser interface. It extracts available
JobAdder records, related data and native files into an encrypted local workspace.
It also preserves provider exports and indexes supported logical formats.
**All 30 scope areas are tracked; complete account coverage still requires source
reconciliation and provider exports for API gaps. Nothing is changed in
JobAdder by this tool; **Send to HyPlug** uploads the export to your HyPlug,
which imports it by itself.**

## Send to HyPlug

1. In HyPlug, open **Settings › JobAdder import** and choose **Make a code**.
   Copy the code (it is shown once and works for 30 days).
2. In this tool, under **Send to HyPlug**, enter your HyPlug address (https)
   and the code, choose **Save**, then **Send to HyPlug**. Pause the extraction
   first; it may resume once the upload has started.
3. HyPlug imports what arrives by itself. Watch the progress here or in
   HyPlug's **Runs** list; sorting contacts and making records live are done
   there.

Only what HyPlug does not have yet is sent: every part of the export carries a
fingerprint, and parts HyPlug already holds are skipped. After a later
extraction, send again and only the new or grown parts go. A cut-off upload
continues from where it stopped. The code is kept encrypted in the workspace
and can do nothing in HyPlug except send the export; revoke it there at any
time.

## Choose what to extract

Tick the record types you want before **Start extraction**: companies,
contacts, candidates, jobs and applications, placements and invoices, notes,
CVs and other files, and everything else. Everything is ticked at first.

- Contacts and jobs also tick companies, and placements also tick jobs,
  because HyPlug attaches them to each other.
- Files come only for the record types ticked. They take the longest, so they
  are best left for last.
- Dropdown values, custom field names and users always come along.
- To get more later, tick it and press **Resume extraction / retry gaps**.
  What is already saved is kept and not downloaded again. This also works on
  an extraction started before this choice existed: requests of types you
  untick are set aside, not lost.
- After each round, **Send to HyPlug** sends only what is new. In HyPlug, wait
  with **Make live** until everything you want has been sent.

## How long it takes

JobAdder's lists already hold whole records, so the tool reads the lists
first, several pages at a time, and does not ask for every record again just
because it can. It never assumes this: for candidates, contacts, companies,
applications and notes (and their skills, photos and the like) it asks for
about 300 records of each kind, chosen at random plus the largest ones, and
compares them with the lists. If they bring nothing new, the rest are not asked
for again and are shown as such. If even one brings something new, all of them
are fetched. Videos, photos, payroll details and approval workflows are skipped
only when none of the 300 has one, so a very rare one could be missed; **API
route coverage** and `manifest.json` (`report.checks`) say what was skipped and
how many were checked. CVs and other files are never skipped.

Up to six requests run side by side, evenly spaced. When JobAdder answers "too
many requests" the tool waits as long as it says, continues at half the speed
and stays below the speed that was refused. Short outages are waited out for up
to half an hour. Order: lists, then the rest of each record, then files.

## Catch up while people still use JobAdder

Press **Catch up with JobAdder** whenever you like after the first extraction,
and once more right before you switch over. It reads the lists again, compares
every record with what is saved, and saves only those that are new or changed,
plus new CVs and files. Files already saved are not downloaded again, and
**Send to HyPlug** then sends only the difference.

What HyPlug does with a difference is decided there:

- New people, companies, contacts, jobs, placements, notes and files are added.
- Candidates still waiting in the JobAdder archive are updated.
- A candidate already brought into HyPlug gets their new notes and new CVs
  (HyPlug 1.280.0 and later). When their profile is full, a newer CV takes the
  place of their oldest one from JobAdder, which goes to HyPlug's Bin. Other
  later changes stay in the archive: a new phone number or job title, or an
  edit to a note already copied. Make those in HyPlug.
- Contacts already live are left as they are, and a company already there only
  has its empty fields filled in.
- Jobs are updated unless someone changed them in HyPlug. Placements are
  updated to match JobAdder.

- **Resume** only finishes what was started; it does not look for changes.
- The lists have to be read once in full first. If not, the tool says to press
  Resume.
- It takes a fraction of the first extraction, but it is not instant: all lists
  are read, and the file lists of companies, contacts, jobs and placements are
  asked for again, because a new file does not always mark its record as
  changed.
- Something deleted in JobAdder is not deleted in HyPlug.

## Windows: run the packaged tool

1. Extract the ZIP to a local folder. Keep the executable, launchers and this
   README together. No Docker, Go, Python or HyPlug installation is needed.
2. Double-click **Demo.bat** to try synthetic sample data without credentials.
   Close its console before opening the real tool on the same port.
3. Double-click **Start.bat** for your real account. Keep the console open.
4. Choose a private workspace passphrase of at least 8 characters. Keep it in
   your password manager; there is no recovery if it is lost.
5. Connect JobAdder as described below, then click **Start new inventory** for counts or tick
   **What to extract** and click **Start extraction**.
6. Use **Pause** and **Resume extraction / retry gaps** to continue saved work.
   Keep the console open during extraction. Reopening the same workspace does
   not refetch completed checkpoints. **Start over from the beginning**
   deliberately reads everything ticked again.
7. Review **30-area coverage**, **API route coverage** and unresolved requests.
   Add any JobAdder/provider exports under **Add provider exports**.
8. Pause work. In Chrome/Edge, **Save or resume export to folder** saves each ZIP. If interrupted, choose the same parent folder with the extraction unchanged. Completed ZIPs are checked and reused. Alternatively, choose
   **Prepare downloads**, then download the manifest and
   **every object part**. Keep them together. The manifest has IDs, associations,
   original filenames, headers, source metadata, statuses and checksums.

**Start.bat** uses `%LOCALAPPDATA%\HiringPlugMigration\full-v2`.
**Pilot.bat** uses `%LOCALAPPDATA%\HiringPlugMigration\pilot-v2`.
**Demo.bat** keeps its synthetic data in a separate folder. The browser opens automatically; if it does not, open
`HyPlug Migration.url` inside the workspace while the console is running.
That shortcut contains a private local session key: do not share it.

Press Ctrl+C to stop. Reopen with the same workspace and passphrase, then use
the appropriate **Resume** button to keep completed checkpoints. A new inventory
keeps earlier runs in the workspace and displays the latest one.

The executable is not code-signed. Windows SmartScreen may ask you to inspect
the publisher/source. Repository CI runs tests on Windows and Linux; a local
cross-build alone does not establish compatibility with your particular PC.

## Try a small staging import first

Open **Pilot.bat** for the dedicated candidate pilot. Use **Sign in to
JobAdder** to verify your agency. This launcher uses a new `pilot-v2`
workspace, with its own passphrase and extraction checkpoints.
Pick up to 20 candidates by JobAdder ID or candidate page link, then download
the manifest and all object parts. The pilot follows candidate CVs, notes and
note attachments.
Use a fresh extraction after this update. Older saved checkpoints and exports
can contain incomplete file copies and should be kept as evidence only.
The Windows package exports files from JobAdder. Use **Send to HyPlug** to
hand them to HyPlug's importer.

## Connect your JobAdder account

Use your existing JobAdder developer application. Register the exact callback
shown in the interface; the default is:

```
http://localhost:8769/oauth/callback
```

Enter the app's client ID and secret **locally in this tool**, then choose
**Sign in to JobAdder**. The application requests `read offline_access`. It uses
the regional API address returned by JobAdder and refreshes expired access
tokens when refresh credentials are available. The JobAdder app/account must
permit this redirect and these scopes; provider-side approval is outside this
tool.

Alternatively, expand **Already have an access token?** and enter the access
token and its returned API address, ending in `/v2`. Token-only connections
cannot refresh: reconnect when they expire. Do not paste secrets or tokens into
chat, issues, reports or source code.

OAuth workspaces bind to the provider-issued account/instance IDs, API address
and current API user. JobAdder's optional account name is a display label; its
absence does not reject a valid OAuth grant. Existing workspace/checkpoint keys
are retained when the original identity can be verified. A different agency,
instance, API address or user requires a separate workspace. The tool needs
access to `/users/current` to verify the user. Token-only connections retain the
legacy account-name check if no complete verified OAuth account identity is
available; a user ID alone is never accepted as proof of agency identity.

If sign-in returns to **Not connected**, the connection panel shows the failed
stage: token exchange or account verification. Wrong app credentials, an expired
or reused code, denied scopes, current-user permission failures and absent
identity metadata have distinct guidance. Provider descriptions, codes and
credentials are never echoed. Recopy credentials from the same JobAdder app,
verify the exact callback and retry from the tool; do not reload a callback URL
or share a URL containing a code/token/state. A failed attempt retains any
previous saved connection. Use an agency admin or a user with **Grant API
Access** to approve JobAdder consent, rather than a developer-portal login.

For another port or a separate account, run in PowerShell from the tool folder:

```powershell
.\HiringPlugMigration.exe --workspace "$env:LOCALAPPDATA\HiringPlugMigration-Agency2" --port 8770
```

Register the corresponding port's callback. Flags also include `--demo` and
`--no-browser`. The listener accepts connections only on `127.0.0.1`.

## Extraction and coverage

The tool bundles all 240 documented v2 GET operations. It queues fixed, typed
routes from actual source identifiers; it never fetches arbitrary URLs found in
notes, exports or API bodies. Bulk collections provide notes, applications,
placements and activities; the route report names each equivalent bulk source.
Full detail routes and non-equivalent child routes are separately checkpointed.
It preserves every returned field, including unknown fields and original custom,
salary, note, status and tag values. Related references remain separate observed
representations; a short reference cannot replace a full profile.

- Explicit partitions include open/closed jobs, active/inactive applications,
  approved/unapproved placements and folders owned by active/inactive users.
  Placement queries include permanent, contract, temporary and credit types.
- Old/completed tasks, inactive/deleted users, activity details and non-latest
  attachments are requested where the documented endpoint supports them.
- Attachment metadata discovers original retained files across candidates,
  companies, contacts, jobs, applications, placements, requisitions and notes.
  Native downloads omit conversion `Accept` headers. Approved HTTPS object-storage
  redirects strip bearer credentials; unknown destinations become review gaps.
- JSON pagination advances by actual page size, checks totals and detects
  repeated pages independently of changing pagination links. Source changes
  during a run can still cause offset drift; this is not a database snapshot.
- The queue grows as records are found. Known-task counts are not a final
  percentage. Default requests are paced conservatively (about two/second,
  excluding response/processing time). An 80,000-candidate account with files and
  linked records can take many hours or days; do a representative pilot first.
- `Retry-After` deadlines persist across restart. Long waits pause immediately.
  Expired token-only connections require reconnection; OAuth can refresh.
- Errors and denied/missing resources remain unresolved. A missing optional
  photo may return the same 404 as an inaccessible photo; absence is not proof
  of permission. A zero-request child route is unverified, not confirmed empty.

**API pass finished** means the current known queue was processed, not that all
30 areas were completely recovered. The public API lacks a complete mailbox,
personal settings/templates and full audit/privacy history. Deleted endpoints
return limited recent tombstones, not restorable deleted record bodies.
Video URLs and rate-card strings remain references; external contents need an
appropriate separate source. Ask JobAdder for a full account export, attachments
and a schema/manifest, then reconcile IDs, versions, links and boundary samples.

### Provider exports: format may be unknown

The tool first encrypts and preserves the original file byte for byte. ZIP
members are additionally retained without extracting source paths onto disk.
CSV (including BOM-marked UTF-16), JSON arrays/`items` envelopes and JSONL/NDJSON
are streamed into a row-pointer index. Choose the declared record type and an
optional original ID field; values and column names are not renamed or cleaned.
An unmapped type remains unmapped. Generic indexing does not interpret foreign
keys, grant accounts, resolve conflicts or verify source/account identity.

Opaque `.bak`, `.pst`, `.eml`, `.mbox`, SQL, Excel and other files remain intact
with **needs adapter** status. A SQL Server backup needs a restore/read adapter
or logical relational export after its actual schema is known. No SQL or
archive executable is run. Uploading an archive never marks an area complete.
A cancelled/malformed intake retains its saved original and reports review.

Safety bounds are explicit: 1 TiB per original, 16 MiB per logical indexing
record, 32 MiB per API JSON indexing response, 100,000 ZIP members per archive,
three ZIP levels, and expansion-ratio checks. Exceeding a bound flags review;
it does not pretend truncated contents are complete. Large original objects
are streamed using 1 MiB authenticated encrypted chunks. Export parts target
256 MiB/1,000 objects; a single larger object occupies its own larger part.
A part is staged on disk before download, so allow space for the largest part,
ZIP intake staging and the encrypted workspace. Browser downloads stream to disk. Folder export
requires Chrome/Edge's directory picker; other browsers use individual parts.
If the saved object set changes between parts, a plan check stops the export
rather than combining inconsistent manifest/parts. Incomplete folders must be
kept separate and retried. Unlinked completed objects from interrupted indexing
are included for association review, rather than silently omitted.

Inventory remains available separately: `Limit=0` counts, original definition
responses, category paging and its original discovery evidence downloads.

## Preservation and privacy

- Successful response bodies are saved byte for byte, encrypted using AES-GCM
  with a scrypt-derived workspace key, and hashed with SHA-256. Originals are
  checked before download. Numeric precision, unknown fields, nulls, wording
  and typos in those responses are not rewritten.
- Response/attempt history is append-only. A failed retry does not erase an
  earlier saved response, and changed responses retain both versions. ZIPs
  include `observations/` with saved versions, `responses/` with the latest saved
  response per resource, and a manifest identifying attempt/evidence timestamps.
  For paginated categories, `responses/` is the last saved page; use all the
  pages in the completed scan's observation history. Upgrades preserve evidence
  still present in older workspaces; already overwritten data cannot be recovered.
- Saved credentials and response bodies are encrypted. Source IDs, routing paths, relationships, counts, labels, run
  timestamps, status codes and hashes are SQLite metadata and are not encrypted.
  Use a private local folder and an encrypted disk; avoid shared/synced folders.
- Downloaded reports and original-response ZIP files are **unencrypted**. They
  may contain personal data; handle them as private account exports.
- ZIPs are prepared and verified in a private temporary file before download,
  while retaining status access; new extraction/intake waits until staging/download ends. The OS removes staging on close/process exit
  (unlinked on Unix, delete-on-close on Windows); downloads have a write deadline.
- Stop the application before backing up the **whole workspace folder**.
  Preserve the passphrase separately. Do not copy only an open SQLite database
  and omit its WAL files. Replacing the executable does not reset the workspace.
- API resource calls use GET only. OAuth token exchange/refresh uses POST to
  JobAdder's authorization server; it does not write business records. There
  are no HyPlug writes, AI calls, analytics or background CV parsing.

## Develop and verify

The source is in `source/` (Go 1.27.3). From that folder:

```sh
go vet ./...
node --check web/app.js && node --check web/extraction.js && node --check web/send.js
go test -race ./...
```

Rebuild the executable and check it still matches `SHA256SUMS`. A changed
source must produce a new executable: copy it to the repository root and
update `SHA256SUMS` in the same commit.

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false \
  -ldflags='-s -w' -o ../HiringPlugMigration.exe .
(cd .. && sha256sum -c SHA256SUMS)
```

The browser check drives the real interface with Playwright's Chromium:

```sh
npm install --prefix /tmp/pw @playwright/test@1.63.0
npx --prefix /tmp/pw playwright install chromium
go build -trimpath -o dist/HiringPlugMigration .
HP_PLAYWRIGHT_PACKAGE=/tmp/pw/node_modules/@playwright/test \
  node test/browser-smoke.cjs dist/HiringPlugMigration /tmp/jobadder-ui-check
```

It uses synthetic data only and checks unlock/connect screens, inventory,
pause/resume, full extraction, the candidate pilot, exact native IDs/files,
30-area/240-route coverage, provider intake, manifest/object downloads and
mobile layout. It does not test real JobAdder consent or promise that every
account exposes every endpoint. CI (`.github/workflows/ci.yml`) runs all of the
above on Linux and the tests on Windows.

The full migration plan, including HyPlug's import, is in
`docs/jobadder-migration.md` in the HyPlug repository.

## Coverage and interrupted downloads

- Interrupted JobAdder HTTP bodies stay eligible for retry. A known content length must
  match before the tool accepts a file.
- Go to **Save or resume export to folder** and choose the same parent folder
  to resume. Keep the generated ZIPs and progress file together. The export
  stops if the extraction changes, so its manifest and parts stay consistent.
- The temporary drive needs room to stage one ZIP. The download shows the
  original data size. Choose a destination with room for the manifest and ZIPs.
- Typed CSV and JSON uploads show rows missing source IDs. Choose the original
  ID column or field before relying on those rows for reconciliation. If one
  logical file in a ZIP cannot be indexed, valid siblings still get processed.
- JobAdder exposes identifiers and previews for opportunity notes. Full text
  and attachments for those notes require a provider export.
