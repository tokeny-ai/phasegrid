#!/usr/bin/env bash
set -euo pipefail

echo "[oss-guard] Scanning phasegrid-oss for private SaaS code, secrets, or local replaces..."

FORBIDDEN_PATHS=(
  "internal/transport/httpserver/eco_ops.go"
  "internal/transport/httpserver/sso.go"
  "deploy/DEPLOY_ECS_SAAS.md"
  "deploy/docker-compose.saas.yml"
  "deploy/.env.saas"
)

for p in "${FORBIDDEN_PATHS[@]}"; do
  if [ -e "$p" ]; then
    echo "[oss-guard] FAIL: forbidden private file exists: $p" >&2
    exit 1
  fi
done

if grep -rnE "PHG_SSO_CLIENT_SECRET|PHG_ECO_OPS_TOKEN|ECO_AGENT_SECRET|tokeny-eco-01|47\.118\.62\.157|rm-bp104h6oa6r63rk53|replace github\.com/velanave|link:\.\./\.\./tokeny-ui" \
  --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=dist --exclude-dir=webui --exclude="oss-guard.sh" .; then
  echo "[oss-guard] FAIL: private SaaS marker or local path dependency found!" >&2
  exit 1
fi

echo "[oss-guard] PASS: zero private SaaS markers, secrets, or local replace paths detected."
