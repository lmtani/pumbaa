# Pumbaa - Guide for Claude

Go CLI/TUI for managing Cromwell workflows (bioinformatics), with an LLM
agent for analysis and debugging. Living technical backlog in
`docs/IMPROVEMENTS.md`.

## Repository rules

- **Lint is a CI gate and must stay at 0**: `make lint` (golangci-lint,
  same version pinned in CI). Run it before committing.
- **Commits/PRs**: Conventional Commits in English (`fix(cost): ...`), body
  explaining the why. **Never** use Co-Authored-By or mention AI.
- Code reachable only from tests is an injection seam, not dead code
  (e.g. `ResourceReportUseCase.Execute`, `storage.NewFileProviderWithBackends`).
- `pkg/wdl` is the library's public API — do not remove "unused" exports.

## Structure

```
cmd/cli/main.go              # Entry point - urfave/cli/v2
internal/
├── domain/workflow/         # Aggregate root + calculations (see below)
├── application/
│   ├── workflow/            # Use cases (Submit, Query, Compare, etc.)
│   └── ports/               # ALL interfaces (hexagonal) — includes
│                            #   ChatSessionStore, UpdateChecker, Telemetry,
│                            #   WorkflowMetadataFetcher, ResourceReportRenderer,
│                            #   VMPricer
├── infrastructure/
│   ├── cromwell/            # HTTP client + metadata mapper
│   ├── agents/              # LLM adapters (gemini/vertex/ollama) + agent tools
│   ├── recommendation/      # LLM-based resource recommendations
│   ├── session/             # SQLite (~/.pumbaa/sessions.db)
│   ├── history/             # SQLite (~/.pumbaa/history.db) — local run history
│   ├── pricing/             # SQLite (~/.pumbaa/pricing.db) — cloud list prices
│   ├── sqlitedb/            # How the SQLite stores are opened and migrated
│   ├── wdlindexer/          # WDL index backing the agent tools
│   ├── storage/ cloudlogging/ metrics/ telemetry/ templates/ version/
├── interfaces/
│   ├── cli/handler/         # 16 handlers (pattern: useCase + presenter)
│   └── tui/                 # BubbleTea: app.go, common/, dashboard/, debug/, chat/
├── prompts/                 # Agent system instructions (dependency-free)
└── container/               # Composition root — ALL construction happens here
pkg/wdl/                     # WDL parser (ANTLR) — public library
```

**Layering (invariant enforced through imports):** domain → nothing;
application → domain; infrastructure implements ports (aliases +
compile-time checks); interfaces → ports/domain/application, **zero** infra.

## Hosts and local run history

`config.FileConfig` holds a `hosts` alias → URL registry plus `default_host`;
`ResolveHost` turns any host reference (`--host`, `CROMWELL_HOST`) into a
`HostRef`. A **registered alias always wins**; an unregistered reference is a
URL only if it carries a scheme, dot, colon or slash — aliases are bare words,
which is what keeps the reference unambiguous. `Container.UseHost` repoints
the client after flag parsing.

The run history (`ports.RunHistory`, `infrastructure/history`) is the local
memory of submissions: description, the local files a run was assembled from,
last known status — keyed by `(host, workflow id)`, since an ID is only unique
within a server. Three rules that matter when touching it: **a history failure
never fails a submission** (the workflow is already running — it is reported
via `SubmitOutput.HistoryError`), **an unreachable server is not an error**
(the listing falls back to the last known status), and **status refresh must
stay a single ID-filtered query** (`QueryFilter.IDs`) — a real server has
thousands of runs. `RunHistoryUseCase.Annotate` adopts a run from the server
rather than inventing one locally.

The submitted files are kept verbatim with the record (`RunRecord.Files`, BLOBs in `history.db`, the bytes that were sent — never a second read of the paths); reads carry sizes only, `RunHistoryReader.Files` the bytes, and a `Record` with `Files == nil` leaves the kept ones alone. **Credential options are never stored or exported**: `workflow.WithoutCredentials` takes them out at submit (`RunFile.Withheld` keeps their names) and again in every export, whatever the source. `ExportRunUseCase` writes them back out under fixed names (`workflow.wdl`, `inputs.json`, ...), falling back to the server's `submittedFiles` (`ports.SubmissionReader`, never the dependencies zip — Cromwell discards it) and marking in the manifest where each file came from.

## SQLite databases and migrations

Separate files on purpose, not one: `history.db` is irreplaceable and `sessions.db` disposable, and separate files keep a submit from waiting on a streaming chat's lock (and the history's `VACUUM` from rewriting the chat). `pricing.db` is a third for the same reasons: a cache that can be deleted, read while a chat streams. All open through `sqlitedb.Open`, which creates them owner-only (0700/0600, tightening existing ones), sets `busy_timeout` in the DSN (no WAL: it breaks on the network filesystems of HPC homes) and applies goose migrations before anything reads them.

Each store owns its schema in `<store>/migrations/NNNNN_name.sql` (embedded, `-- +goose Up` only, no Down) plus Go steps registered in `<store>/schema.go` for what SQL cannot express (history v3 scrubs credentials; sessions v2 adds columns after checking `pragma_table_info`). To change a schema, add the next number; **never edit a released step**. Each step runs in one transaction with its version row. `history` sets `LegacyVersion = 3`: databases its pre-goose runner migrated (`PRAGMA user_version`) are adopted rather than replayed, and `user_version` is kept in step so an older binary does not replay its steps either. A new migration needs a test that opens a database as the previous version left it.

## Guided submit

`pkg/wdl` owns everything decidable from the WDL + inputs JSON + deps zip
alone (`WorkflowInputs`, `ScaffoldInputs`, `CheckInputs`, `CheckDependencies`
— no IO; the last checks imports resolve, transitively, by basename); the
`PreflightUseCase` adds what needs the outside world (server health, file
existence via `FileProvider.GetSize`). `submit` runs the same checks before
sending. Design: `docs/design/guided-submit.md`.

Two rules that matter when touching it: a WDL this parser cannot read is a
**warning**, never a block (Cromwell is the authority), and a path that
cannot be verified (no credentials) is a warning while a path known to be
missing (`ports.ErrFileNotFound`) is an error.

## Domain: ready-made calculations

In `domain/workflow/`, all recurse into loaded subworkflows and anchor
Running tasks at `time.Now()`:

- `CalculateCostBreakdown()` — per-task cost; **real dollars
  (`ActualCost`) and the resource-hours estimate (`EstimatedCost`) are
  separate units, never sum them**. Shards are scoped per subworkflow
  instance. `CalculateCostBreakdownWith(prices)` adds the list price
  (`ListCost`, below) — dollars too, but a second reading of the same VMs:
  shown next to `ActualCost`, never added to it.
- `CalculatePreemptionSummary()` — preemption efficiency (still blends
  units — item 2 of IMPROVEMENTS.md).
- `CalculateFailureSummary()` — root causes deduplicated by normalized
  signature; only the final attempt counts as failed.
- `CalculateDependencies(lookup)` — which execution fed which, inferred from data flow (an input path equal to another call's output; no WDL needed). Keys are `workflow.ExecutionKey` paths; a loaded subworkflow is descended into, an unloaded one is a single opaque execution. `CriticalPath(scope)` follows the last-ended upstream back from the end. An execution with no end follows `RunClock` (shared with the timeline): it ends now only while running in a live workflow, else where the workflow did. The TUI maps keys to tree nodes in `debug/deps.go`.

## List prices (pumbaa's cost estimate)

Cromwell's `vmCostPerHour` covers cores and memory only, for N1/N2/N2D only: a GPU is silently left out, and any other family is reported as `-1` (and `/cost` then answers a total of 0 plus `errors`, kept as `workflow.ServerCost.Problems`). `domain/workflow/pricing.go` is the **hybrid** second reading: `PriceList.Quote` takes Cromwell's rate where it is complete (unchecked, by the user's choice: pumbaa prices only GPUs and the machines Cromwell could not price — Cromwell prices N1 custom machines at predefined rates, ~5% low, and that is carried over), adds the accelerators it leaves out, and prices the whole machine only when Cromwell had no rate — and only when the task names a `predefinedMachineType` (the custom type Cromwell sizes itself is not recorded, so it is not guessed). The domain stays IO-free: `Workflow.PricingNeeds()` says what to look up, `ports.VMPricer` answers with a `PriceList`, and a nil list means "never asked", which leaves every screen as it was.

`infrastructure/pricing` answers from Google Cloud with ADC: a machine's shape from Compute Engine (`machineTypes.get`, kept for good) and the rates from the Cloud Billing catalog, which can only be listed whole (~34k SKUs, kept 30 days; a failed refresh falls back to the stale list). Three rules that matter when touching it: **a machine is priced from its type's shape, never from the task's `cpu`/`memory`**; **SKUs are matched by description** (`catalog.go`), so two that read as the same key at different prices are dropped rather than picked from (M1/M2); and **pricing never fails a screen** — what cannot be priced is a `PricingGap` with its reason, shown next to what could. A workflow Cromwell priced whole has empty needs: no request, no database. In the debug screen the needs are asked for what is loaded (the root at start, a subworkflow when it enters the tree, the expanded metadata when it arrives); since the unpriced calls are usually inside an unloaded subworkflow, **`ServerCost.Problems` is the cue to fetch the expanded metadata right away** (`priceWhatCromwellCouldNot`, not while watching), so the header's `≈$` does not wait for the cost modal. `PriceList.Attempt` prices one attempt both ways for the details panel. The header flags a total that is short: Cromwell's while the estimate is missing, the estimate's when `CostBreakdown.ListPriceIncomplete()` (a gap, or an attempt neither reading priced). Gaps are dropped and asked again when the cost modal opens (`PriceList.WithoutGaps`), and the pricer keeps only a Google client or database it managed to open — a failure is never cached. Live check: `PUMBAA_PRICING_E2E=<project> go test ./internal/infrastructure/pricing/ -run TestPricerLive -v`

## TUI (BubbleTea)

- `AppModel` (app.go) is the only handler of `Navigate*` messages
  (`common/nav.go`); each screen owns its own keys, including ESC (closes
  modal/search before emitting `NavigateBackMsg`). Async messages are
  broadcast; KeyMsg/spinner go only to the focused screen.
- The debug model is reused when returning from chat (tree/watch preserved).
- Cache hits: selecting one resolves its whole chain in the background
  (`CacheLineageUseCase.Resolve` — also behind the diff's `cacheResolver`;
  both share `memoReader`). In debug, `lineageTracker` owns the requests;
  `o` opens the producing run, `O` lists the chain. Each jump is a
  **stacked** debug screen (`NavigateToDebugMsg.Origin`; `AppModel.debugStack`).
  The screen's lifecycle API is `debug/screen.go`: `Arrive` (focus, origin,
  notice), `Suspend`/`Reactivate` — parked screens get no broadcasts, and
  watch messages carry the workflow ID so they never cross screens.
- Screen packages decompose by file: `model.go`, `update.go`, `view*.go`,
  `types.go`, `styles.go`, `modal_*.go` (+ in chat: `stream.go` with the
  agent loop, `sessions.go` with lazy create/resume).

### Chat

- The chat drives its own agent loop (`chat/stream.go`): streaming with
  partials, tool calls, pushes via `tea.Program.Send` (the handler sets
  `deps.Program` right after `tea.NewProgram`). ESC cancels generation;
  enter sends, ctrl+j inserts a newline; ctrl+r resumes the task's previous
  session; ctrl+s lists/switches sessions.
- Composition (LLM + session store + tools) lives in the container:
  `Container.ChatDependencies` / `Container.SessionStore`. Extended session
  queries via assertion to `ports.ChatSessionStore`.
- Sessions: lazy creation on first send, task `context_label`, single scope
  `ports.DefaultChatAppName`.

### Agent tools (the "pumbaa" tool)

- The `builtinActions` table in `agents/tools/factory.go` is the single
  source of truth (registration + description + schema enum). Adding an
  action = 1 entry + a property in `GetParametersSchema` if it introduces a
  new parameter. Dependencies come through the `Deps{Repo, Fetcher, WDLRepo}`
  struct — actions with a missing dependency are simply not registered.
- Actions: query, status, metadata, outputs, logs, **failures** (root-cause
  summary — prefer over metadata for debugging), **read_log** (stderr/stdout
  tail), **cost**, **preemption**, **scaffold**/**preflight** (submission prep,
  read WDL/inputs sandboxed to cwd — pkg `agents/tools/submit`), gcs_download,
  write_file, wdl_*.
- No write actions (abort/submit) until the chat has a confirmation UX.
- Agent prompts live in `internal/prompts` (update them when actions change).
- Live E2E: `PUMBAA_TOOLS_E2E=1 CROMWELL_HOST=... go test ./internal/infrastructure/agents/tools/ -run TestToolsE2E`
- Cost vs API validation: `PUMBAA_COST_VALIDATE=<metadata.json> PUMBAA_COST_EXPECTED=<usd> go test ./internal/infrastructure/cromwell/ -run TestCostBreakdownMatchesAPI`

## Patterns

- CLI handler: struct with `useCase` + `presenter`; `Command()` returns
  `*cli.Command`. Use case: `Execute(ctx, XxxInput) (XxxOutput, error)`.
- New ports go in `application/ports/`; infrastructure implements them with
  `var _ ports.X = (*Impl)(nil)`; shared types via alias in the infra package.
- Key dependencies: bubbletea/bubbles/lipgloss (TUI), urfave/cli/v2,
  `google.golang.org/adk` (agent framework — session.Service, tool.Tool),
  `google.golang.org/genai`, modernc.org/sqlite (no CGO).

## Commands

```bash
make build / test / test-coverage / lint / fmt / docs-serve
```

## Configuration

Precedence: CLI flags > env vars > `~/.pumbaa/config.yaml` > defaults.
Main ones: `CROMWELL_HOST`, `PUMBAA_LLM_PROVIDER` (ollama|vertex|gemini),
`PUMBAA_WDL_DIR`.
