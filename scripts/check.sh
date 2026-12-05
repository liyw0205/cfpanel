#!/bin/sh
set -eu

cd "$(dirname "$0")/.."

npm --prefix web ci
npm --prefix web test
npm --prefix web run typecheck
npm --prefix web run build
go test ./... -count=1
go vet ./...
