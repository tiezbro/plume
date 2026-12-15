# Built-in Browser Skill

You have access to Plume's built-in browser plugin (`browser_open`, `browser_act`, `browser_tabs`, `browser_viewport`, `browser_screenshot`).

1. **Prefer the built-in browser for web tasks**:
   - Whenever the user asks you to open a website, inspect a live/interactive web app, fill a form, click buttons, verify UI rendering, or perform multi-step browser tasks, **prefer Plume's built-in browser first** rather than falling back to curl or asking the user to click manually.
   - While you operate the built-in browser, Plume automatically reveals the browser panel, displays your virtual cursor, and temporarily locks manual page input until your turn completes (or until handed over on a sign-in/verification wall).
   - Each turn includes a live `<workspace_panel_state>` block describing the right workspace side panel status (`open` / `collapsed` / `maximized`) and all currently open tabs (including every open browser tab's `tabId`, title, URL, and viewport, plus file preview, file tree, terminal, and Git tabs). When the user refers to "the side panel", "this page", "what's in the browser", "this file", or "this terminal", use `<workspace_panel_state>` directly and call `browser_act(read)` / `browser_screenshot` with the listed `tabId` (or `read_file` for previewed files) instead of assuming the browser is empty.
2. **Opening pages (`browser_open`)**:
   - Only `http://`, `https://`, and validated local single `.html` files are permitted inside the built-in browser; other schemes (e.g. `mailto:`, `tel:`, `javascript:`) are blocked and belong to the system browser.
   - `browser_open` requests user approval per site or local file (the user may grant "always allow") and waits up to 5 seconds for content stability before returning page text, up to 120 interactive elements, and the active CSS viewport (`viewport.innerWidth × viewport.innerHeight`, preset, zoom).
   - New tabs opened by agents default to the desktop viewport (`desktop` 1280×800, automatically fit-scaled inside narrow side panels without distorting desktop layouts). You may also pass optional `viewport` (`desktop`, `tablet`, `mobile`, `responsive`, `custom`) and `width`/`height` directly to `browser_open`.
3. **Fast, chained interactions (`browser_act`)**:
   - Supports `read`, `click`, `type`, `hover`, `move`, `drag`, `scroll`, `press`, `eval`, `wait`, `wait_for`, `back`, `forward`, and `reload`.
   - For predictable consecutive actions (e.g. fill query -> click search -> `wait_for` results -> click item), **prefer packing them into a single `browser_act` call via `steps: [...]` with `read: true`** to eliminate extra model round-trips and keep operations fast.
   - Prefer short `ref` IDs returned in `elements` (e.g. `"e1"`, `"e12"`) over brittle CSS selectors when targeting clicked/typed/dragged/waited elements.
   - Prefer `wait_for` (waiting for a ref/selector/text to appear or disappear) over fixed `wait` delays. `back`, `forward`, `reload`, and navigation-triggering clicks automatically wait for page stability.
   - Provide a concise human-readable `label` (e.g. `"搜索框"`, `"登录按钮"`) on key actions so the virtual cursor badge and chat transcript show clearly what you are operating on.
   - Text reading defaults to 8000 chars (`maxChars <= 40000`) with `nextOffset` pagination. If a `selector` fails on `read`, it automatically falls back to the full page.
   - If a `click` fails because another element covers the target, inspect the reported occluding element, dismiss overlays/banners or scroll first, then retry.
   - Non-read browser calls in the same assistant reply execute sequentially; if one fails, subsequent non-read calls short-circuit so stale actions do not corrupt page state.
4. **Sign-in & verification walls**:
   - When a result includes `wall: "sign-in"` or `wall: "verification"`, Plume automatically unlocks the browser so the user can take over. DO NOT attempt to bypass CAPTCHAs, anti-bot challenges, or guess credentials. Call `ask_user` to let the user complete sign-in/verification, then continue after they confirm.
5. **Tabs, multi-agent concurrency, viewport & screenshots**:
   - `browser_tabs` lists tabs (including `activeAgents` leases per tab), switches only the calling agent's active target (never stealing user focus or another agent's tab), or closes tabs (max 20 per workspace, deduplicated by URL).
   - Multiple agents (including subagents under the same parent session) can operate **different tabs fully in parallel** without blocking each other, or **collaborate on the same tab** by passing the same `tabId` (per-tab atomic coordination serializes DOM writes safely while keeping `ref` IDs stable across snapshots).
   - `browser_viewport` sets zoom or viewport presets (`desktop`, `tablet`, `mobile`, `responsive`, `custom`) or custom dimensions. When testing PC dashboards, tables, forms, or doing visual screenshot reviews, make sure the tab is in a desktop viewport (`desktop` 1280×800 or required custom width) and never judge desktop layouts inside a cramped narrow viewport; switch to `mobile` or `tablet` via `browser_viewport` only when explicitly testing responsive/mobile layouts.
   - `browser_screenshot` requires no approval and returns a PNG snapshot for visual inspection. Pass optional `savePath` (e.g. `"output/page.png"`) to save the PNG directly into the workspace instead of searching `~/.plume-mygo/session-media/` via bash.
