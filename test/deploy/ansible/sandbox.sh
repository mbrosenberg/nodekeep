#!/usr/bin/env bash
# Runs roles of the host baseline, and looks at what they do after a failure. A private
# mount namespace hides /etc and /run of this computer, and fake programs replace those
# that would change it. Needs ansible-playbook, and either root or user namespaces.
set -euo pipefail

directory=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
if [[ $# -eq 0 ]]; then
  enter=()
  if [[ $EUID -eq 0 ]]; then
    enter=(unshare --mount)
  elif unshare --map-root-user --mount true 2>/dev/null; then
    enter=(unshare --map-root-user --mount)
  elif [[ -n ${CI:-} ]]; then
    enter=(sudo env "PATH=$PATH" unshare --mount)
  else
    echo "Skipping $0: it needs root or user namespaces"
    exit 0
  fi
  # Each role compares its mount namespace with this one.
  outside=$(readlink /proc/self/ns/mnt)
  # Without a namespace of its own, a role would mount over directories of this computer.
  for value in '' 1 "$outside"; do
    if NODEKEEP_BASELINE_SANDBOX=$value bash "$0" zram 2>/dev/null; then
      echo "FAILED: Sandbox: a role is refused outside of a mount namespace"
      exit 1
    fi
  done
  echo "ok: Sandbox: a role is refused outside of a mount namespace"
  # Each role has a namespace of its own, so they can run at the same time.
  jobs=() status=0
  for role in docker_host ssh_and_users firewall zram; do
    "${enter[@]}" env "NODEKEEP_BASELINE_SANDBOX=$outside" bash "$0" "$role" &
    jobs+=("$!")
  done
  for job in "${jobs[@]}"; do wait "$job" || status=1; done
  exit "$status"
fi

# The rest mounts over /run, /etc, and /usr/sbin, which must never happen to the computer
# itself: only the part above starts it, in a mount namespace of its own, and names the
# namespace that it left. The namespace of process 1 is only a second check, because it
# cannot be read in a user namespace and in some containers.
outside=${NODEKEEP_BASELINE_SANDBOX:-}
own=$(readlink /proc/self/ns/mnt)
first=$(readlink /proc/1/ns/mnt 2>/dev/null || true)
if [[ ! $outside =~ ^mnt:\[[0-9]+\]$ || $own == "$outside" || $own == "$first" ]]; then
  echo "Run $0 without arguments. It tests each role in a mount namespace of its own." >&2
  exit 1
fi

mount -t tmpfs tmpfs /run
mkdir -p /run/test/{bin,upper,work,home,usr,usrwork}
mount -t overlay overlay -o lowerdir=/etc,upperdir=/run/test/upper,workdir=/run/test/work /etc
mount -t overlay overlay -o lowerdir=/usr/sbin,upperdir=/run/test/usr,workdir=/run/test/usrwork /usr/sbin
export PATH=/run/test/bin:$PATH HOME=/run/test/home ANSIBLE_NOCOLOR=true ANSIBLE_CONFIG=/run/test/ansible.cfg
export ANSIBLE_CALLBACK_RESULT_FORMAT=json ANSIBLE_LOCAL_TEMP=/run/test/tmp ANSIBLE_REMOTE_TEMP=/run/test/tmp

fake() {
  { echo '#!/bin/bash'; cat; } >"$1"
  chmod 0755 "$1"
}

: >"$ANSIBLE_CONFIG"

# The packages cannot be installed here.
cp -R "$directory/../../../deploy/ansible/roles" /run/test/roles
sed -i 's/^\( *\)ansible.builtin.apt:/\1ansible.builtin.set_fact:/' /run/test/roles/*/tasks/*.yml
cat >/run/test/play.yml <<'END'
- hosts: localhost
  connection: local
  gather_facts: false
  force_handlers: true
  tasks:
    - ansible.builtin.include_role: { name: "{{ role }}", tasks_from: "{{ file | default('main') }}" }
  post_tasks:
    - ansible.builtin.debug: { msg: The next role }
END

output='' status=0
play() {
  output=$(ansible-playbook -i localhost, -e "role=$1" "${@:2}" /run/test/play.yml 2>&1) && status=0 || status=$?
}

failures=0
expect() {
  local name=$1
  shift
  if "$@"; then
    echo "ok: $name"
  else
    echo "FAILED: $name"
    printf '%s\n' "$output" | tail -n 60
    failures=$((failures + 1))
  fi
}
prints() { grep -qF -- "$1" <<<"$output"; }
calls() { grep -qxF -- "$1" /run/test/calls; }
not() { ! "$@"; }

fake /run/test/bin/dockerd <<'END'
if [[ $1 == --help ]]; then echo '      --validate   Validate daemon'; exit; fi
echo "dockerd $*" >>/run/test/calls
if [[ -e /run/test/invalid ]]; then echo "invalid settings" >&2; exit 1; fi
END
fake /run/test/bin/systemctl <<'END'
echo "systemctl $*" >>/run/test/calls
case "$*" in
  *MainPID*) echo 0 ;;
  *ExecStart*) echo "ExecStart={ path=/usr/bin/dockerd ; argv[]=/usr/bin/dockerd -H fd:// $(cat /run/test/arguments 2>/dev/null) \$DOCKER_OPTS ; ignore_errors=no ; }" ;;
  "restart docker.service") [[ ! -e /run/test/broken ]] || ! grep -q live-restore /etc/docker/daemon.json ;;
  *ssh.socket*) printf 'Listen=[::]:2222 (Stream)\nActiveState=%s\n' "$(cat /run/test/socket 2>/dev/null)" ;;
  *ssh.service*) [[ ! -e /run/test/broken ]] ;;
esac
END
# Like the SSH server, it uses the first value of a setting: the settings of the baseline
# count only if nothing comes before the line that includes them. /run/test/match names a
# user for whom another file permits passwords.
fake /usr/sbin/sshd <<'END'
[[ -d /run/sshd ]] || { echo "Missing privilege separation directory: /run/sshd" >&2; exit 255; }
[[ ! -e /run/test/unknown ]] || { echo "Bad configuration option" >&2; exit 255; }
if [[ $1 == -t && ${2:-} == -f ]]; then
  echo "sshd -t -f" >>/run/test/calls
  if grep -q '^Invalid' "$3"; then echo "$3: Bad configuration option: Invalid" >&2; exit 255; fi
fi
if [[ $1 == -T ]]; then
  [[ ! -e /run/test/unreadable ]] || { echo "sshd: no hostkeys available -- exiting." >&2; exit 1; }
  value=yes
  first=$(grep -v '^[[:space:]]*\(#.*\)\?$' /etc/ssh/sshd_config 2>/dev/null | head -n 1)
  if [[ $first == 'Include /etc/ssh/sshd_config.d/*.conf' && -e /etc/ssh/sshd_config.d/00-nodekeep.conf ]]; then value=no; fi
  password=$value
  if [[ -e /run/test/match && ${3:-} == "user=$(cat /run/test/match),"* ]]; then password=yes; fi
  printf '%s\n' 'port 2222' "permitrootlogin $value" "passwordauthentication $password" \
    "kbdinteractiveauthentication $value" "permitemptypasswords $value" "x11forwarding $value"
fi
END
fake /run/test/bin/ufw <<'END'
case "$*" in
  "status verbose") echo "Status: inactive" ;;
  "show added") echo "Added user rules (see 'ufw status' for running firewall):" ;;
  *) echo "ufw $*" >>/run/test/calls ;;
esac
END

test_docker_host() {
  pending=/run/nodekeep-baseline-docker.pending
  mkdir -p /etc/docker
  echo '{"dns": ["192.0.2.53"]}' >/etc/docker/daemon.json

  echo --live-restore >/run/test/arguments
  : >/run/test/calls
  play docker_host
  expect "Docker: arguments with the same settings are reported" prints 'passes --live-restore to dockerd'
  expect "Docker: the settings stay then" not grep -q live-restore /etc/docker/daemon.json
  expect "Docker: the daemon is not restarted then" not calls "systemctl restart docker.service"
  rm /run/test/arguments

  touch /run/test/invalid
  play docker_host
  expect "Docker: invalid settings are not installed" not grep -q live-restore /etc/docker/daemon.json
  expect "Docker: the daemon is not restarted with them" not calls "systemctl restart docker.service"
  expect "Docker: the next role runs" prints 'The next role'
  rm /run/test/invalid

  touch /run/test/broken
  play docker_host
  expect "Docker: a failed restart ends the playbook" test "$status" -ne 0
  expect "Docker: a failed restart is explained" prints 'the previous ones are in use again'
  expect "Docker: a failed restart restores the settings" grep -qx '{"dns": \["192.0.2.53"\]}' /etc/docker/daemon.json
  expect "Docker: the restored settings are not pending" not test -e "$pending"
  rm /etc/docker/daemon.json
  play docker_host
  expect "Docker: a new file is removed after a failed restart" not test -e /etc/docker/daemon.json
  rm /run/test/broken

  play docker_host
  expect "Docker: the settings are installed" test "$status" -eq 0
  expect "Docker: the settings are in use" not test -e "$pending"
  touch "$pending"
  : >/run/test/calls
  play docker_host --check
  expect "Docker: a check reports a pending restart" grep -q 'changed=1 ' <<<"$output"
  expect "Docker: a check does not restart it" not calls "systemctl restart docker.service"
  play docker_host
  expect "Docker: the next run makes up for the restart" calls "systemctl restart docker.service"
  expect "Docker: the restart is done" not test -e "$pending"
}

test_ssh_and_users() {
  mkdir -p /etc/ssh
  mount -t tmpfs tmpfs /etc/ssh
  mount -t tmpfs tmpfs /home
  mkdir /etc/ssh/sshd_config.d
  : >/etc/ssh/sshd_config
  test_keys
  # Users and keys of this computer do not matter here.
  python3 - <<'END'
import pathlib
path = pathlib.Path("/run/test/roles/ssh_and_users/tasks/main.yml")
text = path.read_text()
path.write_text("---\n" + text[text.index("- name: ssh-root-login | Look for an SSH server"):])
END
  pending=/run/nodekeep-baseline-ssh.pending
  key=(-e '{"ssh_and_users_service_user_keys": ["ssh-ed25519 EXAMPLE alex@example.com"]}')
  touch /run/test/broken
  play ssh_and_users "${key[@]}"
  expect "SSH: a failed reload ends the playbook" test "$status" -ne 0
  expect "SSH: the settings are pending then" test -e "$pending"
  rm -r /run/test/broken /run/sshd
  play ssh_and_users "${key[@]}" --check
  expect "SSH: a check reports the pending reload" grep -q 'changed=1 ' <<<"$output"
  play ssh_and_users "${key[@]}"
  expect "SSH: the next run reloads without /run/sshd" test "$status" -eq 0
  expect "SSH: the reload is done" not test -e "$pending"
  play ssh_and_users "${key[@]}"
  expect "SSH: a further run changes nothing" grep -q 'changed=0 ' <<<"$output"
  expect "SSH: the settings are effective for root and the service user" not prints 'overrides /etc/ssh/sshd_config.d/00-nodekeep.conf'

  # The first value of a setting wins, so a line that includes the settings further down
  # would leave them without effect.
  include='Include /etc/ssh/sshd_config.d/*.conf'
  for existing in "$include" '  include   /etc/ssh/sshd_config.d/*.conf  ' ''; do
    printf '%s\n' '# The settings of this host' 'PasswordAuthentication yes' "$existing" 'Port 2222' >/etc/ssh/sshd_config
    play ssh_and_users "${key[@]}" --check
    expect "SSH: a check reports settings that come too late (\"$existing\")" grep -q 'changed: ' \
      <(grep -A 1 'ssh-root-login | Read additional settings first' <<<"$output")
    expect "SSH: a check leaves them as they are" test "$(head -n 1 /etc/ssh/sshd_config)" = '# The settings of this host'
    play ssh_and_users "${key[@]}"
    expect "SSH: the settings of the baseline come first (\"$existing\")" test "$(head -n 1 /etc/ssh/sshd_config)" = "$include"
    expect "SSH: they are included once" test "$(grep -ci '^ *include ' /etc/ssh/sshd_config)" = 1
    expect "SSH: the other settings stay" test "$(grep -cx -e 'PasswordAuthentication yes' -e 'Port 2222' /etc/ssh/sshd_config)" = 2
    expect "SSH: they are effective then" not prints 'overrides /etc/ssh/sshd_config.d/00-nodekeep.conf'
    expect "SSH: the SSH server has loaded them" not test -e "$pending"
    play ssh_and_users "${key[@]}"
    expect "SSH: the next run leaves the order alone" grep -q 'changed=0 ' <<<"$output"
  done

  echo ansible >/run/test/match
  play ssh_and_users "${key[@]}"
  expect "SSH: passwords for the service user alone are reported" prints 'overrides /etc/ssh/sshd_config.d/00-nodekeep.conf for the user ansible'
  expect "SSH: root is not named then" not prints 'for the user root'
  expect "SSH: the next role runs" prints 'The next role'
  rm /run/test/match
  touch /run/test/unreadable
  play ssh_and_users "${key[@]}"
  expect "SSH: settings that cannot be read are a failure" prints 'The SSH server cannot print its settings'
  rm /run/test/unreadable

  # Settings that the SSH server refuses would keep it from starting again.
  before=$(cat /etc/ssh/sshd_config.d/00-nodekeep.conf)
  echo 'Invalid yes' >>/run/test/roles/ssh_and_users/templates/sshd.conf.j2
  : >/run/test/calls
  play ssh_and_users "${key[@]}"
  expect "SSH: the settings are tested before they are installed" calls "sshd -t -f"
  expect "SSH: refused settings are reported" prints 'Bad configuration option: Invalid'
  expect "SSH: refused settings are not installed" test "$before" = "$(cat /etc/ssh/sshd_config.d/00-nodekeep.conf)"
  expect "SSH: the SSH server is not reloaded with them" not calls "systemctl try-reload-or-restart ssh.service"
  expect "SSH: nothing is left of the test" test -z "$(find /run -maxdepth 1 -name 'nodekeep-baseline-sshd*')"
  expect "SSH: the next role runs after refused settings" prints 'The next role'
}

# The keys of the service user. Only root exists in the namespace, so root is that user.
test_keys() {
  local directory=/run/test/home/.ssh file=/run/test/home/.ssh/authorized_keys
  local old='ssh-ed25519 OLD old@example.com' new='ssh-ed25519 NEW new@example.com'
  keys() {
    play ssh_and_users -e file=keys -e ssh_and_users_service_user=root -e "ssh_and_users_keys_directory=$directory" \
      -e "{\"ssh_and_users_service_user_keys\": $1}" "${@:2}"
  }
  keys "[\"$new\"]" --check
  expect "Keys: a check works without the directory" test "$status" -eq 0
  expect "Keys: a check creates no directory" not test -e "$directory"
  install -d -m 0700 "$directory"
  echo "$old" >"$file"
  keys "[\"$new\"]" --check
  expect "Keys: a check reports a key that is not in the list" grep -q 'changed=1 ' <<<"$output"
  expect "Keys: a check leaves it there" grep -qxF "$old" "$file"
  keys "[\"$new\"]"
  expect "Keys: the key in the list is installed" grep -qxF "$new" "$file"
  expect "Keys: a key that is not in the list is removed" not grep -qF OLD "$file"
  expect "Keys: only the user can read them" test "$(stat -c %a "$file")" = 600
  keys "[\"$new\"]"
  expect "Keys: a further run changes nothing" grep -q 'changed=0 ' <<<"$output"

  keys '[]'
  expect "Keys: the last key of the host is not removed" grep -qxF "$new" "$file"
  expect "Keys: that is reported" prints 'ssh_and_users_service_user_keys is empty, and no other user has an SSH key'
  expect "Keys: the next role runs" prints 'The next role'
  mkdir -p /home/alex/.ssh
  echo "$old" >/home/alex/.ssh/authorized_keys
  keys '[]'
  expect "Keys: an empty list removes all keys if another user has one" not test -s "$file"
  keys '[]'
  expect "Keys: a file without keys stays empty" grep -q 'changed=0 ' <<<"$output"
  rm -r /home/alex

  keys "[\"$new\\n$old\"]"
  expect "Keys: an entry with several lines is refused" test "$status" -ne 0
  expect "Keys: nothing is installed then" not test -s "$file"
  rm -r "$directory"
}

test_firewall() {
  rm -rf /run/sshd
  : >/run/test/calls
  play firewall
  expect "Firewall: the port of SSH is found without /run/sshd" calls "ufw allow 2222/tcp"
  expect "Firewall: it is enabled" calls "ufw --force enable"
  : >/run/test/calls
  touch /run/test/unknown
  play firewall
  expect "Firewall: unknown ports of SSH are reported" prints 'The ports of the SSH server are unknown'
  expect "Firewall: it is not enabled then" not calls "ufw --force enable"
  echo active >/run/test/socket
  play firewall
  expect "Firewall: the ports of ssh.socket are used" calls "ufw allow 2222/tcp"
  expect "Firewall: it is enabled with them" calls "ufw --force enable"
}

test_zram() {
  if [[ ! -d /sys/module/zram ]]; then
    fake /run/test/bin/modprobe <<<'exit 1'
    : >/run/test/calls
    play zram
    expect "zram: a missing module does not end the playbook" prints 'The next role'
    expect "zram: a missing module is reported" prints 'The kernel lacks the module zram'
    expect "zram: nothing is configured then" not test -e /etc/systemd/zram-generator.conf
    play zram --check
    expect "zram: a check reports the missing module" prints 'The kernel lacks the module zram'
  fi
}

: >/run/test/calls
"test_$1"
if ((failures)); then
  echo "$failures checks failed"
  exit 1
fi
