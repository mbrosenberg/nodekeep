#!/bin/sh
# Replaces the programs of Nodekeep: update.sh forth|back STATE_DIRECTORY. The agent starts
# the script of the new release as a service of its own, and does not run meanwhile. Whatever
# happens, an agent runs at the end, and the database is the one that it knows.
set -u

direction=$1 state=$2
service=nodekeep-agent.service
new=$state/update/new old=$state/update/old

# Puts a file in its place at once: put FILE DIRECTORY MODE.
put() {
  fresh=$2/.${1##*/}.new
  install -m "$3" "$1" "$fresh" && sync "$fresh" && mv -f "$fresh" "$2/${1##*/}" && return
  rm -f "$fresh"
  return 1
}

# Brings the programs of a release to their places. The agent is the last one, because it
# decides which version runs.
install_from() {
  put "$1/deploy/$service" /etc/systemd/system 0644 && systemctl daemon-reload || return 1
  for program in nodekeep-server nodekeepctl nodekeep-agent; do
    put "$1/$program" /usr/local/bin 0755 || return 1
  done
  sync
}

# Keeps the programs as they are in a release, and the database.
keep() {
  rm -rf "$old" && mkdir -m 0700 "$old" "$old/deploy" || return 1
  for program in nodekeep-agent nodekeep-server nodekeepctl; do
    # A program gets replaced, and never written to, so a second name is enough.
    ln "/usr/local/bin/$program" "$old/" 2>/dev/null || cp -p "/usr/local/bin/$program" "$old/" || return 1
  done
  cp -p "/etc/systemd/system/$service" "$old/deploy/" || return 1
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
  # Nobody needs these any more, and a full disk may be why the new version does not run.
  rm -f "$new"/nodekeep*
  # The new version may have changed the platform, so the agent has to look at all of it.
  touch "$state/update/back"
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
