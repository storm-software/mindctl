#!/usr/bin/env bash
# <!-- mindctl managed codex cache -->
#
# Codex prompt-cache hook, after https://github.com/etding/cache-keeper. Written
# by `mindctl --codex` and registered for UserPromptSubmit and Stop in
# ~/.codex/config.toml.
#
#   Stop              sends a desktop notification shortly before the cache goes
#                     cold, unless the session was used again by then.
#   UserPromptSubmit  answers $mindctl-cache without a model turn, and warns when
#                     the prompt is about to re-read a large cold context.
#
# The cache clock starts at the session's last model response, read from the
# Codex transcript. MINDCTL_CACHE_TTL_MINUTES sets the lifetime: 30 is OpenAI's
# default minimum, while a session Mindctl routed to Claude may only get 5.
#
# FAIL OPEN. Every unexpected condition exits zero without output, which lets
# the prompt through untouched.

set -uo pipefail

command -v jq >/dev/null 2>&1 || exit 0

# minutes prints $1 when it is a positive whole number and $2 otherwise.
minutes() {
  if [[ "$1" =~ ^[1-9][0-9]{0,4}$ ]]; then printf '%s' "$1"; else printf '%s' "$2"; fi
}

ttl="$(minutes "${MINDCTL_CACHE_TTL_MINUTES:-}" 30)"
warn="$(minutes "${MINDCTL_CACHE_WARN_MINUTES:-}" 5)"
# A cold context smaller than this is not worth a warning.
large_context=20000

payload="$(cat)" || exit 0
event="$(jq -r '.hook_event_name // ""' <<<"$payload" 2>/dev/null)" || exit 0
transcript="$(jq -r '.transcript_path // ""' <<<"$payload" 2>/dev/null)" || exit 0

# read_usage sets idle (seconds since the last response), context, window, and
# limits from the transcript, and fails when there was no response yet.
read_usage() {
  local last at
  [ -f "$transcript" ] || return 1
  last="$(grep '"token_count"' "$transcript" | tail -n 20 \
    | jq -c 'select(.type == "event_msg" and .payload.type == "token_count" and .payload.info != null)' 2>/dev/null \
    | tail -n 1)"
  [ -n "$last" ] || return 1

  IFS=$'\t' read -r at context window limits < <(jq -r '
    def limit: select(. != null and .used_percent != null) |
      (.window_minutes // 0) as $m |
      (if $m >= 1440 then "\($m / 1440 | round)-day" elif $m > 0 then "\($m / 60 | round)-hour" else "Usage" end)
      + " limit \([100 - .used_percent, 0] | max | round)% left";
    [ (.timestamp | sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601),
      (.payload.info.last_token_usage.input_tokens // 0),
      (.payload.info.model_context_window // 0),
      ([.payload.rate_limits.primary, .payload.rate_limits.secondary | limit] | join(" · "))
    ] | @tsv' <<<"$last" 2>/dev/null)
  [[ "${at:-}" =~ ^[0-9]+$ && "${context:-}" =~ ^[0-9]+$ ]] || return 1
  idle=$(($(date +%s) - at))
}

tokens() {
  if [ "$1" -ge 1000 ]; then printf '%dk' $((($1 + 500) / 1000)); else printf '%d' "$1"; fi
}

notify() {
  if command -v notify-send >/dev/null 2>&1; then
    notify-send "Codex cache" "$1"
  elif command -v osascript >/dev/null 2>&1; then
    osascript -e 'on run argv' -e 'display notification (item 1 of argv) with title "Codex cache"' -e 'end run' "$1"
  fi
}

# warn_before_cold waits until the warning is due and sends it only when no
# later response restarted the clock.
# ponytail: one sleeping process per turn for at most the TTL; keep a pid file
# per session if that ever adds up.
warn_before_cold() {
  trap '' HUP
  sleep $(((ttl - warn) * 60))
  read_usage || return 0
  # A few seconds of slack: the transcript can be stamped after the hook starts.
  if [ "$idle" -ge $(((ttl - warn) * 60 - 5)) ] && [ "$idle" -lt $((ttl * 60)) ] && [ "$context" -ge "$large_context" ]; then
    notify "Cache goes cold in about ${warn}m; the next prompt would re-read $(tokens "$context") tokens. Send a short message to keep it warm, or run /compact or \$mindctl-handoff."
  fi
}

case "$event" in
  Stop)
    if [ "$ttl" -gt "$warn" ]; then
      warn_before_cold </dev/null >/dev/null 2>&1 &
    fi
    ;;
  UserPromptSubmit)
    prompt="$(jq -r '.prompt // ""' <<<"$payload" 2>/dev/null)" || exit 0
    prompt="${prompt%"${prompt##*[![:space:]]}"}"
    # shellcheck disable=SC2016  # the directive starts with a literal $
    if [ "$prompt" = '$mindctl-cache' ]; then
      if read_usage; then
        left=$((ttl - idle / 60))
        if [ "$left" -gt 0 ]; then
          report="Cache warm: about ${left}m left of ${ttl}m"
        else
          report="Cache cold: idle $((idle / 60))m, past the ${ttl}m lifetime"
        fi
        report+=$'\n'"Context $(tokens "$context")"
        [ "${window:-0}" -gt 0 ] && report+=" of $(tokens "$window")"
        [ -n "${limits:-}" ] && report+=$'\n'"$limits"
      else
        report="No cache yet: it starts with the first reply"
      fi
      jq -cn --arg r "$report" '{decision: "block", reason: $r}'
    elif read_usage && [ "$idle" -ge $((ttl * 60)) ] && [ "$context" -ge "$large_context" ]; then
      jq -cn --arg m "Cache cold after $((idle / 60))m idle: this prompt re-reads about $(tokens "$context") tokens. Next time, /compact or \$mindctl-handoff before a long break." \
        '{continue: true, systemMessage: $m}'
    fi
    ;;
esac
exit 0
