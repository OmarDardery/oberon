# Review of PR #2 (branch `app`, head 5eaa70d)

Reviewed on 22 Dec 2026, every file on the branch: Go (`cmd/`, `internal/`), web (`web/tv`, `web/remote`), Nix (`flake.nix`, `nix/`), CI and README. Code was not changed; this file is the only addition.

## What was run

| Check | Result |
|---|---|
| `go vet ./...`, `go test -race -count=1 ./...` (Go 1.27.5) | pass |
| `gofmt -l .` | clean |
| `nix flake check --no-build` (x86_64) | all checks evaluate. Needed `--override-input umbriel/xdg-desktop-portal-umbriel` with a local clone, because the review sandbox can't download GitHub tarballs. |
| `nix build` of `checks.virtual-input` and `checks.module-config` (builds Umbriel 1.1.0) | both pass; `umbriel config validate` says ok |
| Umbriel v1.1.0 (612abd9) docs and source, compared with Oberon's IPC and config use | every action, field and config key Oberon uses exists (details at the end) |
| Four throwaway probe tests (not committed; kept beside the copy of this review for the fix pass) | each confirms a finding below, marked **[probe]** |

Counts: **4 high, 14 medium, 13 low.** "Fix now" means it can be fixed and tested without the real machine; "needs real hardware" means it has to be seen in a real Umbriel session first.

## High

### H1. App commands can't find their programs under the NixOS module (fix now)
`nix/nixos-module.nix:156`. NixOS writes `Environment=PATH=` for user services from `path` plus coreutils, findutils, grep, sed and systemd, and nothing else. Evaluating the example host gives exactly that PATH: Chromium, WirePlumber and those five, with no `/run/current-system/sw/bin`. So `command = [ "foot" ... btop ]` (the README's "System" tile and `nix/example-host.nix`) fails with "executable file not found" unless foot is also in `extraPackages`. The Home Manager module already appends `/run/current-system/sw/bin` (`nix/home-module.nix:83`); the NixOS one doesn't.
**Why it matters:** the first native tile Omar adds tomorrow will not open.
**Fix:** append `/run/current-system/sw/bin` and `/etc/profiles/per-user/%u/bin` to PATH (or set `enableDefaultPath = false` and inherit the manager's PATH, as Umbriel's own module does for `umbriel.service`), and make the module-config check start a native app by name.

### H2. A paired phone controls the whole session, and the README doesn't say so (fix now)
`internal/daemon/daemon.go:472` (`Combo`), `internal/remote/server.go:118-119`. The remote can send any combo, including `super+…`, and type any text. Umbriel applies a virtual keyboard's own modifiers to keybinds (Umbriel `docs/user/keybinds.md`, "Shortcuts sent through a virtual keyboard … use only that keyboard's modifiers"), so `super+enter` reaches compositor binds such as "spawn a terminal", and `text` then types into it. **[probe]** a paired phone's `{"combo":"super+enter"}` returns 200 and the input layer receives `tap 64 enter` (Mod4). The default install in the README serves this over plain HTTP on `0.0.0.0`, so a phone's token crosses Wi-Fi in clear text.
**Why it matters:** a paired phone, or anyone who copies its token, is effectively a shell as the `tv` user. The design doc's non-goal "no endpoint that runs arbitrary commands" is not true in practice.
**Fix:** refuse `super` (and probably `ctrl+alt`) in combos from the Remote level, or accept only an allowlist (`ctrl+c/v/x/a/z`, `alt+left/right`, `shift+tab`, `f5`, `f11`); keep the full set on the local socket. State the trust model in the README ("pairing a phone gives it keyboard control of the TV session; use HTTPS on shared networks").

### H3. No Host check: DNS rebinding lets any website reach the API (fix now)
`internal/remote/server.go:368-379` (`sameOrigin`) and no Host validation anywhere. `sameOrigin` only compares `Origin` with `Host`, and both are the attacker's name in a DNS-rebinding attack. **[probe]** `POST /api/pair/start` with `Host: evil.example:8095` and `Origin: http://evil.example:8095` returns 200. A web page opened on any LAN device can therefore drive every unauthenticated route: show codes (M4) and lock pairing (M3). It can't read a token, so this is disruption, not takeover.
**Fix:** accept only Host values from an allowlist: the `publicURL` host, `localhost`/`127.0.0.1`/`::1`, and the machine's own LAN addresses with the port. Refuse everything else with 421 before routing.

### H4. `https.credentialsFile` accepts a Nix path, which copies the DNS API token into the world-readable store (fix now)
`nix/nixos-module.nix:81` (`types.nullOr types.path`). Writing `credentialsFile = ./secrets/cf.env;` is legal and puts the Cloudflare token in `/nix/store`, readable by every user and cached in binary caches. (Reasoned from how `types.path` and string interpolation work; not demonstrated with a build.)
**Fix:** `types.nullOr types.str`, plus an assertion that it doesn't start with `/nix/store` and isn't a path value (`!builtins.isPath`), and say "a runtime path such as `/run/secrets/...`" in the description.

## Medium

### M1. The home screen token is in the browser's command line (fix now)
`internal/daemon/daemon.go:283`. The token goes into `url#token=…` in Chromium's argv. `/proc/<pid>/cmdline` is readable by every local user by default, so any local process (another user, a service account) can read it. The Home level sees pairing codes, so it can pair itself and get full control (H2).
**Fix:** a one-time bootstrap token: the page swaps it on first load for a session token (`POST /api/home/session`), and the argv token stops working. Or accept the Home level only from loopback and with a token read from a 0600 file.

### M2. Long-lived tokens travel in URLs and land in nginx logs (fix now)
`internal/remote/server.go:70-75`, `web/remote/app.js:128,155`, `web/tv/tv.js:55`. EventSource and WebSocket put `?token=` in the URL. With `https.enable`, nginx logs every request line to `/var/log/nginx/access.log`, so every paired phone's token is written to disk. Tokens never expire (L4).
**Fix:** in the nginx location, `access_log off;` for `/api/` (cheapest), or move the SSE stream to `fetch()` with a header and authenticate the WebSocket with its first message instead of the query.

### M3. Anyone on the network can lock pairing for 10 minutes, again and again (fix now)
`internal/remote/auth.go:121-128`. A wrong code counts as a failure even when no code is showing. **[probe]** five `POST /api/pair` with `000000` and no pairing active, then `pair/start` returns 429 "pairing is locked … 10m0s". With H3, a web page can keep pairing locked.
**Fix:** when no code is active, return 403 without counting. Reset the failure count when a new code is made. Lock only the current code, not pairing as a whole.

### M4. An unauthenticated `pair/start` switches the TV to the home screen and wakes it (fix now)
`internal/daemon/daemon.go:686-693`. **[probe]** one anonymous `pair/start` makes Oberon call `workspace-switch home`. Any LAN device, or a rebinding page (H3), can interrupt a film every 5 seconds (the cooldown).
**Fix:** show the code as an overlay on whatever is on screen (a layer-shell surface or a notification) without switching workspace, or switch only when the request comes from the TV itself (Home or Local level). Rate-limit network starts per client address.

### M5. The remote's Back button does nothing in websites (fix now)
`internal/config/config.go:143-148`. The default Back is Escape for every app. In Chromium kiosk, Escape doesn't go back a page, and websites are the main kind of tile.
**Fix:** default `alt+left` for web apps (`IsWeb()`), Escape for native apps. Update the option description.

### M6. The remote rebuilds the app list on every state event, so taps get lost (fix now)
`web/remote/app.js:207`. `render()` replaces `#apps` innerHTML on every SSE message. State is resent whenever a window's geometry or focus changes, coalesced to about 30 ms, so during an app opening the Open/Restart/Stop buttons are replaced under the finger. The TV page already avoids this with `syncRow`.
**Fix:** rebuild only when the app IDs change, and update status text and buttons in place.

### M7. Opening an app over the WebSocket gives the phone no answer (fix now)
`internal/remote/server.go:228-235`. `open` runs in a goroutine and only logs errors, so "started but no window appeared within 15 s" never reaches the phone. The goroutines are unbounded per connection.
**Fix:** run it and send `{"error":…}` or `{"ok":"open","id":…}` back on the socket, with at most one open in flight per app.

### M8. The input socket drops every 2 minutes while idle (fix now)
`internal/remote/ws.go:84`. The server sets a 2-minute read deadline and never pings, and browsers don't send pings. An idle remote disconnects and reconnects every 2 minutes; touchpad moves during a reconnect are dropped (`app.js` send fallback).
**Fix:** a server ping every 30 s from a writer goroutine, and a read deadline renewed on pong.

### M9. Typing many new characters at once sends keycode 0 for most of them (fix now)
`internal/wl/input.go:214-240`. When the keymap reaches 247 keys, `ensure` drops every non-fixed keysym, including ones it added earlier in the same call; `Type` then looks up `in.index[s]` and gets 0. **[probe]** 200 distinct CJK characters: 129 of them have no keycode after `ensure`. Arabic fits (about 40 letters), but a pasted paragraph mixing scripts and emoji doesn't.
**Fix:** type in chunks of at most (247 minus fixed) new keysyms, uploading a keymap per chunk; check `ok` on every lookup and return an error rather than send keycode 0.

### M10. Wayland globals map is read without its lock (fix now)
`internal/wl/wire.go:101-102` writes `c.globals` from the read loop under a local mutex; `Has` (124) and `bind` (147) read it with no lock. Compositors announce new globals at runtime (a `wl_output` when a screen is plugged in), so a concurrent `HasIdle()`/`bind` can hit "concurrent map read and map write" and kill the daemon.
**Fix:** guard `globals` with `hmu` (or its own RWMutex) in all three places.

### M11. Finding which app owns a window walks /proc for every window, on every event (needs real hardware to measure)
`internal/daemon/daemon.go:204` → `internal/apps/apps.go:196`. On every `windows` event (Umbriel sends one per geometry or focus change), `misplacedLocked` calls `Owner` for each window while holding `d.mu`. For a window that isn't Oberon's, that reads up to 64 `/proc/<pid>/stat` files. `windowFor` does the same every 150 ms during `Open`.
**Fix:** cache the owner by window ID (a window's PID doesn't change), and drop entries when the window disappears.

### M12. Moving a stray window may switch the TV to it (needs real hardware)
`internal/daemon/daemon.go:237-254`. `place` focuses the window (`window-focus`), then moves it silently. Focusing a window on another workspace normally shows that workspace, so at boot, when web apps start before their rules match, the TV may jump between apps.
**Fix:** check on the laptop. If it jumps, switch back to the view that was showing after the move, or wait to place until the home screen is up.

### M13. `oberon.service` can hit systemd's start limit at login (needs real hardware)
`nix/nixos-module.nix:151-165`. The daemon exits at once if `WAYLAND_DISPLAY` isn't yet in the user manager's environment (`umbriel.NewClient`, `cmd/oberon/main.go:158`). With `Restart=on-failure` and `RestartSec=2`, five quick failures within systemd's default 10 s window stop it for good.
**Fix:** retry inside the daemon until the socket appears (as `keepInput` already does), or set `StartLimitIntervalSec = 0`; order after `umbriel-session.target`.

### M14. The daemon has no tests of its own (fix now)
`internal/daemon` reports "no test files". Screensaver on/off with a saved view, holds that turn "off" into "dim", `Open` waiting for a window, `viewLocked` with and without `output`, and `Restart`/`Stop` of the app on screen are only reached indirectly, if at all, through `remote` tests.
**Fix:** table tests with the existing fake compositor and input.

## Low

- **L1. A stuck compositor freezes all remote input.** `internal/wl/wire.go:160` `Roundtrip` has no timeout, and `ensure` calls it while holding `in.mu`. Add a 2 s timeout and treat it as a lost connection. (fix now)
- **L2. Volume and dim commands have no timeout.** `internal/daemon/daemon.go:703` uses `exec.Command` without a context, inside an HTTP handler. Use `exec.CommandContext` with 5 s. (fix now)
- **L3. Every error is HTTP 502.** `internal/remote/server.go:467`. "no app" is 404, a bad key is 400. Return typed errors. (fix now)
- **L4. No way to drop one phone; tokens never expire.** Only `unpair --all` on the CLI; `/api/devices` is local only. Add `oberon unpair NAME`, a device list in the remote's settings, and an optional expiry. (fix now)
- **L5. Shortcut include listed twice.** `nix/nixos-module.nix:111-112`. When `XDG_STATE_HOME` is `~/.local/state` (Home Manager's `xdg.enable` sets this), both entries are the same file, and Umbriel shows a warning panel ("include cycle or duplicate skipped", `src/config/config_merge.cpp:313-317`) on the TV for 10 s at every load. Keep one entry. (fix now)
- **L6. The default dim command uses Noctalia, which the module doesn't install.** `internal/config/config.go:206-208`. During a hold, "screen off" fails and nothing dims. Default to no dim command (or `brightnessctl`), and log once. (fix now)
- **L7. Socket fallback in /tmp.** `internal/remote/unix.go:25,36`. Without `XDG_RUNTIME_DIR` the socket goes in shared `/tmp`, and `chmod` runs after `listen`. Refuse to start without `XDG_RUNTIME_DIR`, or set a umask before `listen`. (fix now)
- **L8. No Content-Security-Policy.** Both pages escape output correctly (checked every `innerHTML`), but a CSP (`default-src 'self'; connect-src 'self'`) would limit damage from a future slip. (fix now)
- **L9. README and package disagree on the licence and overstate auth.** `nix/package.nix:44` says MIT; README says "Not chosen yet". README says "Every call needs a paired token", but `pair/start`, `pair` and `health` don't. (fix now, licence is Omar's call)
- **L10. Shutdown doesn't wait for apps to stop.** `cmd/oberon/main.go:181-188` returns as soon as the server stops, while `Run` may still be in `StopAll`. systemd cleans the cgroup, so this only loses the 5 s grace. Wait for `Run`. (fix now)
- **L11. The pairing countdown on the TV can outlast the code.** `daemon.StartPairing` resets its own 2-minute timer when `tokens.StartPairing` returns the same code within the cooldown. Pass the real expiry from `Tokens`. (fix now)
- **L12. Device names go into logs and files unchecked.** `internal/remote/auth.go:137-143`. Strip control characters. (fix now)
- **L13. The private repo needs credentials to use as a flake input.** README uses `github:OmarDardery/oberon`, which fails while the repo is private. For tomorrow's test, the homeserver needs a token in `nix.settings.access-tokens` or a `git+ssh://` URL. (leave; it's a setup step)

## Checked and fine

- **Umbriel IPC.** `workspace-switch` with `create`, `window-focus` with `window`, `window-move-to-workspace-silent` with `create`, `window-toggle-fullscreen`, `overview-toggle`, `dpms-on`/`dpms-off` with optional `output`, the `subscribe` stream format and the socket path all match Umbriel v1.1.0's `docs/user/ipc.md` and `actions.md`.
- **Umbriel config.** `[include.optional] files`, `[[workspace]]` with `name`, `home_output`, `layout.mode`, and `[[window_rule]]` with `match.app_id` (regex), `default_workspace`, `default_fullscreen`, `default_focused` all exist. Umbriel watches missing optional includes and reloads when one appears, so shortcuts added at runtime get their rules.
- **Wayland protocol opcodes** for `zwp_virtual_keyboard_v1`, `zwlr_virtual_pointer_v1` and `ext_idle_notifier_v1` are right, and both managers exist in Umbriel's source (`src/wlr.h:42,73-74`).
- **Session wiring.** `start-umbriel` imports the whole environment into the systemd user manager, so `OBERON_SESSION` and `OBERON_UMBRIEL_ARGS` reach the units; `$OBERON_UMBRIEL_ARGS` word-splits as intended.
- **Escaping.** TOML strings in the fragment, app IDs restricted to `[a-z0-9-]`, app_id patterns quoted with `QuoteMeta` in literal strings, and HTML escaping in both pages.
- **Token storage.** Tokens are 256-bit and random, stored as SHA-256 hashes; pairing codes use `crypto/rand`; comparisons are constant-time, except the home token (`server.go:79`), where a timing attack over the network is not practical.
- **CSRF.** Every authenticated call needs a Bearer header, which forces a CORS preflight that the server never approves.

## Suggested order for the fix pass

H1, H2, H3, H4, then M3, M4, M5, M6, M8, M9, M10, M2, M1, M7, M14, then the Low items. Leave M11, M12 and M13 until the laptop has run it.
