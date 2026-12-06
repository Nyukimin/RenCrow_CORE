# BROWSERACTOR Module

Owns browser automation contracts and safety classification for browser-side work.

Responsibilities:

- Browser run request and response DTOs.
- Action validation and unsupported-action errors.
- Risk classification for read-only, draft input, navigation, and external-effect actions.
- Artifact and doctor response contracts.
- URL origin normalization for browser automation boundaries.

Non-responsibilities:

- Playwright or browser process execution.
- Persistent browser profile management.
- Knowledge or memory promotion.
- Viewer display policy.

Current high-impact areas:

- `modules/browseractor`
- Browser automation callers under `cmd/rencrow`
- Browser trace and web gathering application packages

Boundary note:

`modules/browseractor` defines the safety and DTO contract only. Runtime execution, browser profile persistence, trace storage, and external side effects stay in application, infrastructure, or tool-specific adapters until a later migration phase.

## Structured capture action

`browser.run` supports the action shape `{ "type": "capture", "selector": "...", "value": "text" | "links" }`. The selector is required and the capture kind is restricted to `text` or `links`. Link capture can set `capture_text: true` to return the same scope's bounded text in the same observation. Capture is classified as `read_only`, like other read-only browser actions.

The corresponding action result may include typed `capture` data: `kind`, `source_url`, and `truncated`, plus `text` for text capture or `links` for link capture. Each link contains its resolved `url` and visible `title`. When available, `in_viewport` records whether a rendered link rectangle intersects the viewport at capture time. The run response includes `document_http_status` when the latest top-frame document request returned a response matching `final_url`. Browser execution remains with the configured runner.

Design references:

- [../DESIGN.md](../DESIGN.md)
- [../CURRENT_MAP.md](../CURRENT_MAP.md)
- [../DEPENDENCY_RULES.md](../DEPENDENCY_RULES.md)
