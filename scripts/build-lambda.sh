#!/bin/sh
set -eu
mkdir -p .build/lambda
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags lambda.norpc -trimpath -ldflags='-s -w' -o .build/lambda/bootstrap .
