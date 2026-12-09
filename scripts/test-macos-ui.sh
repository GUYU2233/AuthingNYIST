#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
TEMP="$(mktemp -d "${TMPDIR:-/tmp}/nyist-desktop-tests.XXXXXXXX")"
trap 'rm -rf -- "$TEMP"' EXIT
xcrun swiftc -swift-version 5 -parse-as-library \
  -framework AppKit -framework ServiceManagement -framework UserNotifications \
  "$ROOT/macos/LoginItemModel.swift" "$ROOT/macos/MenuActionItem.swift" \
  "$ROOT/macos/ConnectionNotifier.swift" "$ROOT/macos/tests/DesktopTests.swift" \
  -o "$TEMP/tests"
"$TEMP/tests"
