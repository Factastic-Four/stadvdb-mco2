#!/bin/sh
set -eu

ENV_FILE="${1:-}"
BINARY="${2:-./bin/node-linux-amd64}"

fail() {
  echo "run-node.sh: $1" >&2
  exit 1
}

[ -n "$ENV_FILE" ] || fail "usage: run-node.sh ENV_FILE [NODE_BINARY]"
[ -f "$ENV_FILE" ] || fail "env file not found: $ENV_FILE"
[ -x "$BINARY" ] || fail "binary not found or not executable: $BINARY"

set -a
. "$ENV_FILE"
set +a

exec "$BINARY"
