#!/bin/sh
# Replaces the programs of Nodekeep: swap.sh forth|back STATE_DIRECTORY. The agent starts it
# as a service of its own, and does not run meanwhile. Whatever happens, an agent runs at
# the end, and the database is the one that it knows.
set -u

direction=$1 state=$2
service=nodekeep-agent.service
new=$state/update/new old=$state/update/old

# Puts a file in its place at once: put FILE DIRECTORY MODE.
put() {
  install -m "$3" "$1" "$2/.${1##*/}.new" && sync "$2/.${1##*/}.new" && mv -f "$2/.${1##*/}.new" "$2/${1##*/}"
}

# Brings the programs in a directory to their places. The agent is the last one, because it
# decides which version runs.
install_from() {
  put "$1/$service" /etc/systemd/system 0644 && systemctl daemon-reload || return 1
  for program in nodekeep-server nodekeepctl nodekeep-agent; do
    put "$1/$program" /usr/local/bin 0755 || return 1
  done
  sync
}

keep() {
  rm -rf "$old" && mkdir -m 0700 "$old" || return 1
  for program in nodekeep-agent nodekeep-server nodekeepctl; do
    cp -p "/usr/local/bin/$program" "$old/" || return 1
  done
  cp -p "/etc/systemd/system/$service" "$old/" || return 1
  for file in "$state"/nodekeep.db*; do
    cp -p "$file" "$old/" || return 1
  done
  sync
}

# The service counts as started once the agent answers. It has to do so for a moment.
works() {
  systemctl start "$service" && sleep 5 && systemctl is-active --quiet "$service"
}

go_back() {
  echo "Go back to the version from before"
  systemctl stop "$service"
  install_from "$old"
  # What the new version has added to the database belongs to that one alone.
  rm -f "$state"/nodekeep.db-*
  for file in "$old"/nodekeep.db*; do put "$file" "$state" 0600; done
  systemctl reset-failed "$service"
  systemctl start "$service"
}

# Another one may still find out whether the new version works.
exec 9>"$state/update/lock"
flock 9
systemctl stop "$service"
if [ "$direction" = back ]; then
  go_back
elif keep; then
  if ! { install_from "$new" && works; }; then
    go_back
  fi
else
  echo "Cannot keep the version from before, so nothing changes"
  systemctl start "$service"
fi
