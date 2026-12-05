#!/usr/bin/env bash
# GD-6: prove provider outage classification against the mock adapter. The
# mock is in-process, so this is a service/adapter-layer proof, not an API-level
# outage; the real sandbox outage path stays EXTERNAL.
GD_ID=gd6-provider-outage
# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

if go test ./test/gameday/ -run TestGD6_ProviderOutageClassification -count=1 -v \
  > "$EVIDENCE/go-test.txt" 2>&1; then
  CHECKS+=("PASS mock outage modes classified correctly")
else
  CHECKS+=("FAIL mock outage classification")
  cat "$EVIDENCE/go-test.txt" >&2
fi

finish
