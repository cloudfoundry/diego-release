#!/bin/sh
set -ex
DIR="$(dirname "$0")"
cd "$DIR"
  go generate ./...
  find . -name '*.go' -type f -not -path './vendor/*' -exec go fmt {} \;;
cd -
