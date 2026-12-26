#!/bin/sh
# Fails when the tree holds anything that looks like a real lab: private
# IPv4 addresses, MAC addresses, or a word from LAB_WORDS (comma-separated).
# Examples use 192.0.2.x (RFC 5737) and 02:00:00:00:00:xx.
set -eu

cd "$(git rev-parse --show-toplevel)"

ip='(^|[^0-9.])(10\.[0-9]{1,3}|172\.(1[6-9]|2[0-9]|3[01])|192\.168)\.[0-9]{1,3}\.[0-9]{1,3}([^0-9.]|$)'
mac='(^|[^0-9A-Fa-f:])[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}([^0-9A-Fa-f:]|$)'
allowed_mac='02:00:00:00:00:[0-9A-Fa-f]{2}'
self='^scripts/guard(_test)?\.sh$'

files() {
  git ls-files -co --exclude-standard | grep -Ev "$self" | grep -v '^go\.sum$' || true
}

scan() {
  files | tr '\n' '\0' | xargs -0 grep -In "$@" /dev/null || true
}

status=0

found=$(scan -E -e "$ip" -e "$mac" | sed -E "s/$allowed_mac//g" | grep -E -e "$ip" -e "$mac" || true)
if [ -n "$found" ]; then
  echo "$found"
  echo "guard: private IPv4 or MAC addresses found; use 192.0.2.x and 02:00:00:00:00:xx" >&2
  status=1
fi

if [ -n "${LAB_WORDS:-}" ]; then
  words=$(mktemp)
  trap 'rm -f "$words"' EXIT
  printf '%s\n' "$LAB_WORDS" | tr ',' '\n' | sed '/^[[:space:]]*$/d' > "$words"
  found=$(scan -i -F -f "$words")
  if [ -n "$found" ]; then
    echo "$found"
    echo "guard: lab-specific words found" >&2
    status=1
  fi
fi

[ "$status" -eq 0 ] && echo "guard: clean"
exit "$status"
