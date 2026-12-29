#!/usr/bin/env bash
# Report paths only. Matched lines could contain private data.
set -eu
cd "$(dirname "$0")/.."
bad=0
reject() {
  local pattern=$1
  shift
  if git grep -IlE -e "$pattern" -- "$@"; then
    echo "Review deployment-specific values in the files above." >&2
    bad=1
  else
    local status=$?
    if [ "$status" -ne 1 ]; then exit "$status"; fi
  fi
}
reject 'user_bound_custom-mcp-[0-9]{12,}|/home/[[:alnum:]_-]+/|([[:xdigit:]]{1,4}:){6,7}[[:xdigit:]]{1,4}' docs deploy packaging README.md internal/oauthlocal
reject 'const Origin = "https?://|String[(]"(url|gateway|device)", "[^"]' cmd/agent/main.go cmd/agent/join.go internal/oauthlocal/oauthlocal.go
reject 'ServerName:[[:space:]]*"[^"]+|addr != "[^"]+:443"' cmd/agent/gateway_transport.go
reject '^(DEVICE_ID|DATA_DIR|REINOR_PUBLIC_ORIGIN|REINOR_MCP_ORIGIN)=.+' deploy/android-apatch/reinor-boot/agent.conf.example deploy/gateway.env.example
# Wire-domain constants and archived documents are intentionally out of scope.
reject '[Rr][Ii][Nn][Oo][Mm][Ee][Ss][Hh]' cmd deploy packaging .github/workflows docs/linux-agent.md docs/updates.md tests/update-gateway.sh
if git ls-files --error-unmatch deploy/android-apatch/reinor-boot/agent.conf >/dev/null 2>&1; then
  echo 'Ship only agent.conf.example' >&2
  bad=1
fi
if [ "$bad" -ne 0 ]; then exit "$bad"; fi
python3 -B -m unittest discover -s tools/migration
bash tests/android/boot.sh
