#!/bin/sh
set -eu

state_dir=/var/lib/sub2api-router
state_file="$state_dir/group-state.json"
settings_file="$state_dir/settings.json"

mkdir -p "$state_dir"
chown gateway:gateway "$state_dir"
chmod 700 "$state_dir"

if [ -f "$state_file" ]; then
  chown gateway:gateway "$state_file"
  chmod 600 "$state_file"
fi

if [ -f "$settings_file" ]; then
  chown gateway:gateway "$settings_file"
  chmod 600 "$settings_file"
fi

exec su-exec gateway:gateway "$@"
