#!/bin/sh
set -eu

state_dir=/var/lib/sub2api-router
state_file="$state_dir/group-state.json"

mkdir -p "$state_dir"
chown gateway:gateway "$state_dir"
chmod 700 "$state_dir"

if [ -f "$state_file" ]; then
  chown gateway:gateway "$state_file"
  chmod 600 "$state_file"
fi

exec su-exec gateway:gateway "$@"
