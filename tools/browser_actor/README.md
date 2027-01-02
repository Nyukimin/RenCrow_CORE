# Browser Actor

Browser Actor is RenCrow's headless Playwright sidecar for browser-like user operations. It is intentionally kept outside the Go runtime. The Go CLI and ToolRunner call this script through JSON stdin/stdout.

## Run

```bash
node tools/browser_actor/run_browser_actor.mjs doctor --json

node tools/browser_actor/run_browser_actor.mjs run --json < request.json
```

stdout is JSON only. stderr is for logs.

## Browser engine selection

CORE selects the Browser Actor engine with the existing `browser_actor.browser`
configuration field:

```yaml
browser_actor:
  browser: "firefox"
```

`chromium` is the default and CORE omits the engine option for it to preserve
the legacy invocation. `firefox` and `webkit` are explicit Browser Actor
selections. The setting applies only to Browser Actor `run` and `doctor`; it
does not change the host's default browser or select engines for other
capabilities.

The sidecar CLI accepts the optional flag after `--json` for either command:

```bash
node tools/browser_actor/run_browser_actor.mjs run --json --browser firefox < request.json
node tools/browser_actor/run_browser_actor.mjs doctor --json --browser webkit
```

The supported values are exactly `chromium`, `firefox`, and `webkit`. A
selected engine is used as requested. An unsupported value or a missing engine
installation fails; the sidecar does not substitute another engine. `doctor`
checks the selected engine and keeps the legacy `playwright_chromium` check ID
for Chromium, with `playwright_firefox` and `playwright_webkit` for the other
engines.

The host needs a paired RenCrow_Tools source that supports `--browser` at the
configured `runner_path` or under `RENCROW_TOOLS_ROOT`, Node dependencies
installed from that same Tools checkout, and the Playwright browser binary for
the selected engine. A legacy Chromium-only sidecar does not provide Firefox or
WebKit. From the RenCrow_Tools root, install the locked Node dependencies and
the desired engine:

```bash
npm ci
npx playwright install firefox
```

Use `chromium` or `webkit` in the install command when that is the selected
engine. CORE does not install Node.js, Playwright, or browser binaries.

On the tested macOS host, Firefox passed the CORE doctor and local page read.
WebKit readiness did not complete consistently with the Tools browser version.
Use Firefox for non-Chromium Browser Actor deployment on that host.

## Test

```powershell
.\scripts\test-local.ps1 -Step browser-actor-node
```

## Safety

- Cookie, Authorization, Set-Cookie, password, token-like values are masked before artifact writes.
- Submit-like actions are blocked before execution in Phase 1.
- Test artifacts are written under the repository-local `Tmp/test-runtime/` through the canonical test runner.
- Raw request and response bodies are not saved.
