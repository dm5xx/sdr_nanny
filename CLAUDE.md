# SDR-Nanny

Windows program in Go: presents RX888 mk2, FTDX10 (+ SDRplay) and SunSDR2 PRO as **one** FlexRadio to an unchanged
AetherSDR. General rules: `~/.claude/CLAUDE.md`. Shared knowledge (protocols, hardware): `~/knowledge`.
kb: flexradio aethersdr tci cat ftdx10 sunsdr sdrplay rx888 airspy openwebrx kiwisdr hamlib go golang playwright
The user is new to Go: explain Go specifics briefly when they matter.

## Context (read before exploring; do not re-derive)

1. `.claude/context/architecture.md` - data flow, runtime model, locks, hardware, domain rules. **Read first.**
2. `.claude/context/code-index.md` - generated map of files, types and functions.
3. `.claude/context/workflows.md` - build and test commands, gotchas.
   Plans: `flex-proxy-plan.md` (real FlexRadio), `bridge-plan.md` (OpenWebRX port for the receiver in use, built),
   FTDX10 gaps and proposals: `~/knowledge/proto/ftdx10-gaps.md` (private, not in this repository).
4. `UEBERGABE.md` - German handover: user requirements, status, open points, protocol facts, reference repositories.

Never read: `internal/xiph/` (vendored), `firmware/rx888.img`, `fertig/`, `web-tests/node_modules/`.

## Rules

- Talk German with the user. Code comments are English, program messages German.
- `GOEXPERIMENT=simd` must be set, otherwise nothing builds.
- No additional Go modules and no cgo. The window is a separate C++/Qt 6 program in `app/`, no browser UI (user decision).
- Anything that transmits needs a time limit, a safe end on abort and is off by default. Never transmit on real
  devices unless the user explicitly wants it at that moment.
- solsdr is GPL-2.0-only, this project GPL-3.0-or-later: take protocol facts only, never code.
- The repository is public: no private data, addresses or call signs in commits.
- Claims about foreign code (research notes, knowledge entries, plans): whole function, not a slice; comments and
  message strings are not evidence; no guessed gaps; numbers only from complete lists; mark what was read or as
  unverified. Tool: `~/knowledge/tools/pydump.py`; rules: `~/knowledge/practices/evidence-code-claims.md`.
- No CI. Before delivery: `powershell -ExecutionPolicy Bypass -File test.ps1` (vet, tests, scripts in `test/`, UI).

## Keep in sync (always)

- New/renamed option -> `settings/fields.go` (a Go test checks it). Protocol `app.go` <-> `app/engine.cpp` -> `app/test_app.cpp`.
- `web.go`, `web.html`, `flex.Info` -> specs in `web-tests/tests/`.
- Added/renamed files, types or functions -> `python tools/gen_context.py` (test.ps1 and the UI tests check it).
- Data flow / locks / hardware changed -> `architecture.md`; commands / gotchas -> `workflows.md`.
- New research -> `~/knowledge`; project-only decisions -> `.claude/context/`.
