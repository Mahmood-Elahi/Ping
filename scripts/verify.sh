#!/usr/bin/env bash
# Run from the checkout root after installing the locked dependencies and Chromium.
set -euo pipefail
export GOPROXY=off GOTOOLCHAIN=local GOTELEMETRY=off
go build -o build/offline ./cmd/offline
build/offline bash -eu -o pipefail <<'VERIFY'
go mod verify
go mod tidy -diff
test -z "$(gofmt -l cmd internal)"
go vet ./...
go build ./...
go build -o build/ ./cmd/...
build/check-secrets --tracked
build/ping validate
build/ping dashboard --dry-run
for file in browser/*.mjs; do node --check "$file"; done
go test -race -count=1 -json ./... > build/go-test.jsonl || {
  grep -F '"Action":"output"' build/go-test.jsonl | tail -80
  exit 1
}
grep -c '"Action":"pass".*"Test":' build/go-test.jsonl
node --test browser/*.test.mjs
VERIFY
