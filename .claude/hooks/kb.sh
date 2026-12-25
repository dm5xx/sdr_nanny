#!/usr/bin/env bash
# SessionStart hook (project level, also runs in cloud sessions): make sure the shared knowledge base exists,
# then let it print the entries that match this project. Silent on any failure.
KB="$HOME/knowledge"
if [ ! -d "$KB/.git" ]; then
  git clone -q --depth 1 https://github.com/dm5xx/knowledge.git "$KB" >/dev/null 2>&1 || exit 0
fi
PY=""
for c in python3 python; do "$c" -c "" >/dev/null 2>&1 && { PY="$c"; break; }; done  # skips the Windows Store stub
[ -n "$PY" ] && [ -f "$KB/tools/kb_hook.py" ] && "$PY" "$KB/tools/kb_hook.py" --project "${CLAUDE_PROJECT_DIR:-$PWD}"
exit 0
