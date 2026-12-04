# swing-lab — Claude Code Instructions

## Standard Development Workflow (Groundstation policy — applies to every project)

1. Deploy to **test** and verify it works there.
2. **Get Sam's explicit confirmation** that test is correct.
3. Tag a release and deploy it to **production** only after Sam's explicit approval.

Full rationale: `G:\My Drive\20-IT-Dev\03-groundstation\tasks\09-standard-dev-workflow-and-console-integration.md`

## Task Management Convention (Groundstation policy — applies to every project)

Tasks live in Drive, not git: `G:\My Drive\20-IT-Dev\swing-lab\tasks\TASK-NNN[-slug]_STATUS.md`
(`STATUS` = `OPEN` / `ONGOING` / `IMPLEMENTED` / `DONE`), structure per `TASK-TEMPLATE.md`.
Full policy: `G:\My Drive\20-IT-Dev\03-groundstation\tasks\10-task-management-convention.md`

## What this project is

Swing detection and strategy backtesting on OHLC candles: connectors load
candles, a swing detector and strategies run over them (historical
analysis, backtest, later live monitoring with alerts), results go on an
interactive chart. Analysis only — **no order execution**. Requirements:
`docs/REQUIREMENTS.md` in the Drive folder (§ numbers in code comments refer
to it); architecture and phases: `tasks/TASK-001-*`; phase 1: `TASK-002-*`.
Separate from market-history (stack copied from it, nothing shared).

- **Connectors are plug-ins**: a package under `internal/connector/<type>`
  that calls `connector.Register` in `init` and is imported in `main.go`.
  It declares `Capabilities` and its settings as `schema.Field`s; the UI
  builds forms from those. Nothing outside the connector package may name
  a connector type (requirements criterion 17).
- **Common candle format** (`internal/candle`): UTC times, start inclusive /
  end exclusive. Day/week/month intervals step in the source timezone's
  calendar (`Interval.Next(t, loc)`).
- **Imports** (`internal/importer`) validate everything first
  (`internal/validate`, the §8 checks: every check always listed as
  OK/WARN/FAIL, any FAIL blocks saving), then write datasets and candles in
  one transaction. Save re-runs the check. Data files stay in Drive
  (`swing-lab\data\`), never in git.
- **No look-ahead**: every mode feeds closed candles one at a time, in
  time order, through the same pipeline (`internal/engine`: swing detector
  → strategy → optional backtest simulator). Prefix tests in `engine` and
  `backtest` prove a result never depends on later candles.
- **Strategies are plug-ins** (`internal/strategy/<name>`, `Register` in
  `init`, imported in `main.go`), parameters as `schema.Field`s. First:
  `higherswinglow` (§13–14). Signals carry all §15 fields and deterministic
  ids.
- **Runs** (`internal/runner`) are immutable (DB triggers): each stores a
  full config snapshot + hash with its swings, signals, trades and metrics.
  Rerun with other settings = new run (comparison on the dataset page).
- **Backtest** (`internal/backtest`): long only; per candle: fills at the
  open → stop/trailing → target (stop first if both) → close exits (next
  swing high, max candles) → close entries. All assumptions stored.
- Chart: TradingView Lightweight Charts 5.3.0 vendored in
  `internal/ui/static` (Apache-2.0, license file next to it), `chart.js`.
- **Secrets** (database URLs, later Saxo tokens) are AES-GCM encrypted with
  `SL_SECRET_KEY`; without it they can't be saved. Never log them.
- **Users**: the Gate does the login but doesn't forward the username;
  `SL_USER_HEADER` (off) / `SL_DEFAULT_USER` (`sam`) decide `created_by`.
  Since groundstation TASK-014 the Gate sends `X-Remote-User` + `X-Gate-Auth`
  (secret); test runs with `SL_USER_HEADER=X-Remote-User` and
  `SL_GATE_SECRET` (= the gate host's `userSecret`), so the header is only
  believed with the right secret. Home-network requests (no login) = `sam`.
- **Sharing** (TASK-005): `datasets.visibility` private | all. Others see a
  shared dataset, chart it and run their own analyses; only the owner adds
  data, changes sharing or deletes it. Runs follow their dataset's sharing;
  only a run's creator deletes it. Connector configurations are private to
  their creator; saved analysis configs are visible to all, changed only by
  their creator. Every handler loads datasets/runs/configs through
  `loadDataset` / `loadRun` / `loadConfig`, which answer 404 for what the
  user may not see — keep it that way for new routes.
- **Help** (TASK-005): every page gets a "How to use this page" box and a
  Help-page section (`internal/ui/help.go` `helpSections`, keyed by the page
  template name); fixed elements use `{{hint "key"}}` (texts in `hints`;
  an unknown key fails the page), settings fields show `schema.Field.Help`
  via `{{tip}}`. New pages and fields need their help too.
- Cross-site POSTs are rejected (`ui.RejectCrossSite`), as in market-history.

## Build & test

No Go toolchain on the host — use containers. Tests need Postgres
(`TEST_DATABASE_URL`; the pgsource tests use the same server as source):

```
docker network create sl-dev
docker run -d --name sl-pg --network sl-dev -e POSTGRES_PASSWORD=devpass -e POSTGRES_DB=sl postgres:16-alpine
docker run --rm --network sl-dev -v "C:\Dev\swing-lab:/src" -w /src \
  -e TEST_DATABASE_URL="postgres://postgres:devpass@sl-pg:5432/sl?sslmode=disable" \
  golang:1.26-alpine go test ./...
```

Run locally: same container with `go run . -addr :8080` plus
`-p 8080:8080 -e DATABASE_URL=... -e SL_SECRET_KEY=<16+ chars>`.
Image: `docker build -t swing-lab .`
