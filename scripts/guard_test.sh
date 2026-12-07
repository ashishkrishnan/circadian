#!/bin/sh
# Runs guard.sh against sample lines in a throwaway repository.
set -eu

guard="$(cd "$(dirname "$0")" && pwd)/guard.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
git init -q

fails=0
check() {
  want=$1 name=$2 line=$3 words=${4:-}
  printf '%s\n' "$line" > sample.txt
  if LAB_WORDS="$words" "$guard" >/dev/null 2>&1; then got=pass; else got=fail; fi
  if [ "$got" != "$want" ]; then
    echo "FAIL: $name: guard should $want on: $line"
    fails=$((fails + 1))
  fi
}

check pass "documentation address"     "address: 192.0.2.18"
check pass "documentation mac"         'mac: "02:00:00:00:00:18"'
check pass "version string"            "golang.org/x/text v0.10.2"
check pass "four-part version"         "release 1.10.2.3"
check pass "public address"            "dns: 198.51.100.7"
check pass "172 outside private range" "peer 172.32.0.1"
check pass "clock time"                "at 12:34:56"
check fail "192.168 address"           "address: 192.168.1.115"
check fail "10 address"                "url: http://10.0.0.5:9093"
check fail "172.16 address"            "host 172.16.4.2"
check fail "172.31 address"            "host 172.31.255.1"
check fail "lower-case mac"            "mac: 3c:22:fb:01:02:03"
check fail "upper-case mac"            "mac: 3C:22:FB:01:02:03"
check fail "real mac beside allowed"   "02:00:00:00:00:18 3c:22:fb:01:02:03"
check pass "lab word, none configured" "host thor"
check fail "lab word"                  "host thor" "odin,thor"
check fail "lab word, other case"      "host THOR" "odin,thor"

if [ "$fails" -ne 0 ]; then
  exit 1
fi
echo "guard_test: ok"
