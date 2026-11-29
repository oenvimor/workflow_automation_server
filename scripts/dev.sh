#!/bin/sh
set -eu

if [ -f ./.env.release ]; then
  . ./.env.release
fi

air_dir="$(go env GOBIN)"
if [ -z "$air_dir" ]; then
  air_dir="$(go env GOPATH)/bin"
fi

if [ ! -x "$air_dir/air" ]; then
  echo "Air 未安装，请先运行：go install github.com/air-verse/air@latest" >&2
  exit 127
fi

exec "$air_dir/air" "$@"
