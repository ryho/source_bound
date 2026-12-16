#!/bin/sh
set -eu
mkdir -p .build/lambda
build_sha=$(git rev-parse HEAD)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags lambda.norpc -trimpath -ldflags="-s -w -X main.buildSHA=$build_sha" -o .build/lambda/bootstrap .
