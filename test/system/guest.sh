#!/usr/bin/env bash
# The phases of the system test. run.sh runs them on the machine that it has created, as
# root. Never run this on a computer that you use: it installs Nodekeep.
set -euo pipefail

readonly files=/root/nodekeep domain=home.example.test
failures=0
at_home=()

# expect NAME COMMAND...: the command must succeed. The test continues if it does not.
expect() {
  local name=$1 output
  shift
  if output=$("$@" 2>&1); then
    echo "ok: $name"
  else
    echo "FAILED: $name"
    tail -n 40 <<<"$output"
    failures=$((failures + 1))
  fi
}
# prints VALUE COMMAND...: the command must print exactly this.
prints() {
  local want=$1 got
  shift
  got=$("$@" 2>&1) || true
  [[ $got == "$want" ]] || {
    echo "expected \"$want\", not \"$got\""
    return 1
  }
}
# within SECONDS COMMAND...: repeats the command until it succeeds.
within() {
  local end=$((SECONDS + $1))
  shift
  until "$@"; do
    if ((SECONDS >= end)); then return 1; fi
    sleep 2
  done
}

# Prints the address that the node has in its network.
node_address() { ip -4 route get 192.0.2.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p'; }

# Runs a command as a visitor from an address: visits ADDRESS COMMAND... The visitor lives in
# a network of its own, next to the node.
visits() {
  local address=$1 gateway=${1%.*}.1 status=0
  shift
  ip netns add visitor
  ip link add nodekeep-test type veth peer name eth0 netns visitor
  ip address add "$gateway/24" dev nodekeep-test
  ip link set nodekeep-test up
  ip -n visitor address add "$address/24" dev eth0
  ip -n visitor link set eth0 up
  ip -n visitor route add default via "$gateway"
  ip netns exec visitor "$@" || status=$?
  ip netns delete visitor
  while ip link show nodekeep-test >/dev/null 2>&1; do sleep 0.1; done
  return "$status"
}

# Prints the status of a page behind Traefik: page HOST PATH [CURL_OPTION...]. The
# certificate is not valid, because no authority can verify the domain.
page() {
  local host=$1 path=$2
  shift 2
  "${at_home[@]}" curl --silent --insecure --noproxy '*' --max-time 10 --output /dev/null --write-out '%{http_code}' \
    --resolve "$host:443:$(node_address)" "$@" "https://$host$path"
}
# The same for a device at home.
page_at_home() {
  local -a at_home=(visits 10.99.0.2)
  page "$@"
}
# Prints the health of a container, or its state if it has no health check.
health() { timeout 20 docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$1"; }

# What a host has before the installation, such as somebody who administers it over SSH.
prepare() {
  local file content zone=Europe/London
  if [[ -e /.dockerenv ]]; then
    # Docker mounts these files, and nobody can replace them until they are ordinary ones.
    for file in /etc/hostname /etc/hosts /etc/resolv.conf; do
      content=$(<"$file")
      umount "$file"
      echo "$content" >"$file"
    done
  fi
  if [[ -f $files/proxy.crt ]]; then
    cp "$files/proxy.crt" /usr/local/share/ca-certificates/
    update-ca-certificates >/dev/null 2>&1
  fi
  # It is never night here during the test. The jobs of the night would hold what the test needs.
  if ((10#$(date -u +%H) < 12)); then zone=Asia/Seoul; fi
  ln -sf "/usr/share/zoneinfo/$zone" /etc/localtime
  apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq cron curl dnsutils iproute2 openssh-server openssl python3 sudo telnet >/dev/null
  useradd --create-home --shell /bin/bash --groups sudo alex
  install -d -m 0700 -o alex -g alex /home/alex/.ssh
  # The images for virtual machines patch themselves at some time, also what a test needs old.
  systemctl disable --quiet --now apt-daily.timer apt-daily-upgrade.timer
  ssh-keygen -q -t ed25519 -N '' -f /root/alex
  install -m 0600 -o alex -g alex /root/alex.pub /home/alex/.ssh/authorized_keys
}

# Gives openssl an old version, so that there is always something to patch.
age_openssl() {
  local work
  work=$(mktemp -d)
  (
    cd "$work"
    apt-get download -qq openssl
    dpkg-deb --raw-extract openssl_*.deb old
    sed -i 's/^Version: .*/Version: 3.5.0-1/' old/DEBIAN/control
    dpkg-deb --build old openssl.deb
    dpkg --install --force-downgrade openssl.deb
  ) >/dev/null 2>&1
  rm -rf -- "$work"
  dpkg-query --show openssl | grep -q '3\.5\.0-1$'
}

install_nodekeep() {
  local -a installer=(bash "$files/install.sh" --archive "$files"/nodekeep_*.tar.gz --checksums "$files/checksums.txt" --)
  # No test may ask Let's Encrypt for a certificate.
  expect "The installer succeeds" "${installer[@]}" --domain "$domain" --certificate own --name "Alex Example"
  if ((failures == 0)); then expect "The installer can run again" "${installer[@]}"; fi
  age_openssl
  expect "The agent finds the releases of the test" offer_releases
}

version() { nodekeepctl version | cut --delimiter ' ' --fields 2; }

# Prints a version that is newer and has as many characters: newer VERSION.
newer() {
  local digits third
  digits=$(printf '9%.0s' $(seq $((${#1} - 2))))
  third=$((${#digits} / 3))
  echo "${digits:0:third}.${digits:0:third}.${digits:2*third}"
}

# Lets the agent find a new release on this machine. Its first archive has an agent that
# does not start, and the second one works.
offer_releases() {
  local work=/root/releases archive old new
  archive=$(echo "$files"/nodekeep_*.tar.gz)
  old=$(version)
  new=$(newer "$old")
  mkdir -p "$work/broken" "$work/good" "$work/files"
  echo "$new" >"$work/version"
  tar --extract --gzip --no-same-owner --file "$archive" --directory "$work/files"
  # The name of the version is a text in the programs, so it can only get another one that
  # is as long.
  sed -i "s/${old//./\\.}/$new/g" "$work"/files/nodekeep*
  archive=${archive##*/}
  archive=${archive/$old/$new}
  tar --create --gzip --file "$work/good/$archive" --directory "$work/files" .
  # shellcheck disable=SC2016 # The other shell replaces it.
  printf '#!/bin/sh\n[ "$1" = --version ] || exit 1\necho "nodekeep-agent %s (broken)"\n' "$new" >"$work/files/nodekeep-agent"
  tar --create --gzip --file "$work/broken/$archive" --directory "$work/files" .
  for release in broken good; do (cd "$work/$release" && sha256sum "$archive" >checksums.txt); done
  cat >"$work/server.py" <<EOF
import http.server, os

class Releases(http.server.SimpleHTTPRequestHandler):
    release = "broken"
    def do_HEAD(self):
        self.send_response(302)
        self.send_header("Location", "/tag/v$new")
        self.end_headers()
    def do_GET(self):
        self.path = "/" + Releases.release + "/" + os.path.basename(self.path)
        super().do_GET()
        if self.path.endswith("checksums.txt"):
            Releases.release = "good"

os.chdir("$work")
http.server.HTTPServer(("127.0.0.1", 8097), Releases).serve_forever()
EOF
  systemd-run --quiet --unit releases python3 "$work/server.py"
  # The agent looks for a release when it starts, and then only once an hour.
  within 10 curl --silent --fail --noproxy '*' --head --output /dev/null http://127.0.0.1:8097/latest || return
  mkdir /etc/systemd/system/nodekeep-agent.service.d
  printf '[Service]\nExecStart=\nExecStart=/usr/local/bin/nodekeep-agent --unsigned-releases http://127.0.0.1:8097\n' >/etc/systemd/system/nodekeep-agent.service.d/releases.conf
  systemctl daemon-reload
  systemctl restart nodekeep-agent
}

# What must be true after the test in the browser has restarted the machine.
restarted() {
  # Docker decides about the name of a container again when it starts.
  if [[ ! -e /.dockerenv ]]; then
    expect "The node keeps its new name" prints cellar hostname
    expect "The node finds itself" getent hosts cellar
  fi
  expect "The node keeps its time zone" bash -c 'timedatectl show --property Timezone --value | grep -qxE "Europe/Lisbon|Asia/Tokyo"'
  # The network of a container is not its own business.
  if [[ -e /etc/systemd/network/00-nodekeep.network ]]; then
    expect "The address is a fixed one" prints 0 bash -c 'ip -4 address show scope global dynamic | wc -l'
    expect "The node reaches the internet" within 30 curl --silent --head --output /dev/null https://deb.debian.org/
  fi
}

# What must be true after the test in the browser, which has patched openssl and gone back.
patched() {
  # shellcheck disable=SC2016 # dpkg-query replaces it.
  expect "openssl has its old version again" prints 3.5.0-1 dpkg-query --show --showformat '${Version}' openssl
  # shellcheck disable=SC2016 # The other shell replaces it.
  expect "nodekeepctl lets somebody in again" bash -c 'nodekeepctl passkey alex-example | grep "https://id.$1/lc/"' _ "$domain"
  expect "The scanner stays out of the way" test ! -e /root/.cache/trivy
  expect "The new version runs" prints "$(cat /root/releases/version)" version
  expect "The update has cleaned up" within 180 test ! -e /var/lib/nodekeep/update
  tar --extract --gzip --no-same-owner --file "$(echo "$files"/nodekeep_*.tar.gz)" --directory /usr/local/bin nodekeep-agent nodekeep-server nodekeepctl
  systemctl restart nodekeep-agent
  expect "The platform follows another agent" within 240 prints "nodekeep-server:$(version)" docker inspect --format '{{.Config.Image}}' nodekeep-server
  echo "Data: $(du --summarize --human-readable /var/lib/nodekeep/scanner | cut -f 1) for the scanner"
}

# Compares the node with the CIS Benchmark, after the test in the browser has fixed all
# rules. OpenSCAP decides, not Nodekeep. What it may still find is in cis-exceptions.txt.
hardened() {
  local work file unexpected
  work=$(mktemp -d)
  expect "Alex can still use SSH" ssh -i /root/alex -o BatchMode=yes -o StrictHostKeyChecking=accept-new alex@127.0.0.1 true
  expect "OpenSCAP is there" env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends openscap-scanner linux-base
  dpkg-deb --extract "$files/cis.deb" "$work/cis"
  # Lines about a container count only there.
  if [[ -e /.dockerenv ]]; then
    sed 's/^container: *//' "$files/cis-exceptions.txt"
    mv /.dockerenv "$work/dockerenv" # OpenSCAP takes it for something else than a computer.
  else
    grep --invert-match '^container:' "$files/cis-exceptions.txt"
  fi | sed 's/[[:space:]]*#.*//; /^$/d' >"$work/exceptions"
  # It reads only the main file of these programs, so it gets the settings that count.
  for file in ssh/sshd_config security/pwquality.conf systemd/journald.conf; do
    cp --preserve "/etc/$file" "$work/${file##*/}"
  done
  sshd -T | grep --invert-match '^allowusers' >"$work/settings"
  cat "$work/settings" >/etc/ssh/sshd_config
  cat /etc/security/pwquality.conf.d/*.conf >>/etc/security/pwquality.conf
  cat /etc/systemd/journald.conf.d/*.conf >>/etc/systemd/journald.conf
  oscap xccdf eval --profile xccdf_org.ssgproject.content_profile_cis_level1_server \
    "$work/cis/usr/share/xml/scap/ssg/content/ssg-debian13-ds.xml" >"$work/report" 2>&1 || true
  for file in ssh/sshd_config security/pwquality.conf systemd/journald.conf; do
    cat "$work/${file##*/}" >"/etc/$file"
  done
  if [[ -e $work/dockerenv ]]; then mv "$work/dockerenv" /.dockerenv; fi

  awk '/^Rule/ { rule = $2; sub(/.*content_rule_/, "", rule) } /^Result/ { print $2, rule }' "$work/report" | sort >"$work/results"
  unexpected=$(sed -n 's/^fail //p' "$work/results" | grep --invert-match --line-regexp --file "$work/exceptions" || true)
  expect "OpenSCAP has checked the node" test "$(grep --count '^pass' "$work/results")" -gt 300
  expect "OpenSCAP finds nothing unexpected" prints "" echo "$unexpected"
  echo "CIS Level 1 Server: $(cut --delimiter ' ' --fields 1 "$work/results" | sort | uniq --count | tr --squeeze-repeats ' \n' ' ')"
  rm -rf -- "$work"
}

# Makes the node new again, except for the settings of Debian, and brings back Nodekeep and
# the apps from the backups that the test in the browser has made.
rebuild() {
  local data=/var/lib/docker/volumes/notes_data/_data/index.html old key=/root/recovery.key
  old=$(head -n 1 "$data")
  cp /var/lib/nodekeep/keys/recovery.key "$key"
  # The key lets the node in at the server with the backups, which is the node itself.
  systemctl disable --quiet --now nodekeep-agent nodekeep-firewall
  nft list tables | sed -n 's/^table \(.* nodekeep.*\)/delete table \1/p' | nft -f -
  docker ps --all --quiet | xargs docker rm --force >/dev/null
  docker volume ls --quiet | xargs docker volume rm >/dev/null
  docker network prune --force >/dev/null
  if [[ -f /etc/systemd/system/srv-media.mount ]]; then
    systemctl disable --quiet --now srv-media.mount
    chattr -i /srv/media
    rm -r /srv/media /etc/systemd/system/srv-media.mount
  fi
  rm -rf /var/lib/nodekeep /var/cache/nodekeep /etc/systemd/system/nodekeep-* /usr/local/bin/nodekeep*
  systemctl daemon-reload
  expect "The installer restores the node" bash "$files/install.sh" --archive "$files"/nodekeep_*.tar.gz --checksums "$files/checksums.txt" --restore -- \
    --from sftp://alex@127.0.0.1/backups --recovery-key-file "$key"
  expect "The data of the app is back" prints "$old" head -n 1 "$data"
  expect "The app runs" within 60 prints running health notes
  expect "No values are left in memory" within 30 prints "" \
    find /run/nodekeep-agent -name '*.env' -o -name '*.compose.json' -o -name '*.docker-*'
  # shellcheck disable=SC2016 # The other shell replaces it.
  expect "The people are back" bash -c 'nodekeepctl passkey alex-example | grep "https://id.$1/lc/"' _ "$domain"
  expect "The firewall is back" nft list table inet nodekeep
  limited
  expect "The firewall loads before the agent" systemctl is-enabled nodekeep-firewall.service
}

# What must be true while the second disk is there. The test in the browser has given it to an app,
# which writes a line at each start.
disk_used() {
  local file=/srv/media/films/lines first=/root/films.first
  expect "The disk is mounted" within 90 prints ext4 findmnt --noheadings --output FSTYPE /srv/media
  expect "Nothing on the disk becomes root" findmnt --options nosuid,nodev /srv/media
  expect "The app on the disk runs" within 120 prints running health films
  [[ -f $first ]] || head -n 1 "$file" >"$first"
  expect "The files are the same" cmp "$first" <(head -n 1 "$file")
}

# Leaves a program with its folder on the second disk. Nothing can then unmount the disk when it goes.
disk_open() {
  systemd-run --quiet --unit=nodekeep-test-open --working-directory=/srv/media sleep infinity
}

# What must be true while the second disk is gone.
disk_missing() {
  # shellcheck disable=SC2016 # The other shell does it.
  local empty='umount /srv/media && [[ -d /srv/media && -z $(ls -A /srv/media) ]] && ! touch /srv/media/file'
  expect "The other apps run" within 180 prints running health notes
  expect "The app on the disk stands still" within 60 prints false timeout 20 docker inspect --format '{{.State.Running}}' films
  expect "Docker does not start it either" bash -c '! timeout 60 docker start films'
  expect "Nobody can look into the folder" bash -c '! timeout 20 stat /srv/media'
  expect "Nothing is on the disk of the system instead" unshare --mount bash -c "$empty"
}

# Prints the address of the node at home.
# Prints whether a visitor from an address gets a connection to a port of the node: reaches
# ADDRESS PORT.
reaches() {
  if visits "$1" timeout 3 bash -c "</dev/tcp/$(node_address)/$2" 2>/dev/null; then echo yes; else echo no; fi
}

# What must be true with the firewall, which the test in the browser has turned on. One
# port belongs to a container, and one to a program. No rule is about them.
closed() {
  local port address
  docker rm --force open-port >/dev/null 2>&1
  docker run --detach --name open-port --publish 8099:80 traefik/whoami:v1.11.0 >/dev/null
  systemd-run --quiet --unit open-port openssl s_server -accept 8098 -nocert
  expect "The node itself reaches the container" within 10 curl --silent --noproxy '*' --output /dev/null http://127.0.0.1:8099
  for port in 22 53 80 443; do expect "Devices at home reach port $port" prints yes reaches 10.99.0.2 "$port"; done
  for port in 8098 8099; do expect "Devices at home do not reach port $port" prints no reaches 10.99.0.2 "$port"; done
  # No address is for the internet.
  for port in 22 53 443 8099; do expect "The internet does not reach port $port" prints no reaches 198.51.100.2 "$port"; done
  address=$(node_address)
  expect "Containers reach the names" docker run --rm busybox:1.37 nslookup -type=a "id.$domain" "$address"
  expect "Containers do not reach port 8098" prints no docker run --rm busybox:1.37 sh -c "nc -z -w 3 $address 8098 && echo yes || echo no"
  expect "The firewall loads before the agent" systemctl is-enabled nodekeep-firewall.service
  systemctl stop open-port
  docker rm --force open-port >/dev/null
  limited
}

# Prints whether a container gets a connection: connects CONTAINER HOST PORT.
connects() { docker exec "$1" sh -c "nc -z -w 5 $2 $3 && echo yes || echo no"; }

# What must be true for the app that the test in the browser has limited to port 80 of one
# name. Another container shows that the others are not limited.
limited() {
  docker rm --force free-app >/dev/null 2>&1
  docker run --detach --name free-app busybox:1.37 sleep 600 >/dev/null
  expect "The limited app reaches the name that it may" within 30 prints yes connects notes deb.debian.org 80
  expect "Another app reaches another port of it" within 30 prints yes connects free-app deb.debian.org 443
  expect "The limited app does not reach another port of it" prints no connects notes deb.debian.org 443
  expect "Another app reaches another name" within 30 prints yes connects free-app registry-1.docker.io 443
  expect "The limited app does not reach another name" prints no connects notes registry-1.docker.io 443
  expect "The limited app reaches Traefik" prints yes connects notes "$(node_address)" 443
  expect "The limited app does not reach SSH of the node" prints no connects notes "$(node_address)" 22
  expect "The rules for the start of the node have the limit" grep -q 'chain out_notes {' /var/lib/nodekeep/firewall.nft
  docker rm --force free-app >/dev/null
}

# Prints the link with which the first administrator adds a passkey.
link() { nodekeepctl setup | sed -n 's/^ *\(https:.*\/lc\/.*\)/\1/p'; }

# What must be true at any time after the installation.
check() {
  local container address
  address=$(node_address)
  expect "The agent answers" within 60 nodekeepctl history
  for container in openbao pocket-id traefik nodekeep-server; do
    expect "$container is healthy" within 120 prints healthy health "$container"
  done
  expect "coredns runs" prints running health coredns
  expect "Only root and the web interface may open the socket" prints "660 0 65532" stat -c '%a %u %g' /run/nodekeep/agent.sock
  expect "Pocket ID answers behind Traefik" within 30 prints 204 page_at_home "id.$domain" /healthz
  expect "Nodekeep answers behind Traefik" within 30 prints 200 page_at_home "$domain" /healthz
  # Nothing here is for the internet. A program on the node could be a tunnel from there.
  expect "A tunnel at home gets no page" prints 403 page_at_home "$domain" /healthz --header "Cf-Ray: 1"
  expect "A program on the node gets no page" prints 403 page "$domain" /healthz
  expect "HTTP leads to HTTPS" prints "https://$domain/" curl --silent --noproxy '*' --output /dev/null \
    --write-out '%{redirect_url}' --header "Host: $domain" http://127.0.0.1/
  expect "CoreDNS answers for the domain" prints "$address" dig +short +time=2 +tries=1 "@$address" "$domain"
  expect "Only root can open the data" prints "700 0" stat -c '%a %u' /var/lib/nodekeep
  expect "The root token of OpenBao is gone" test ! -e /var/lib/nodekeep/keys/root-token
  expect "nodekeepctl doctor finds no problem" nodekeepctl doctor
  echo "Memory: $(free --mega | awk '/^Mem:/ { print $3 " of " $2 " MB used" }')"
}

# Shows what helps to understand a failure.
diagnose() {
  local container process
  set +e
  systemctl --failed --no-pager
  # What the start of the node still waits for, and where programs hang.
  systemctl list-jobs --no-pager
  for process in /proc/[0-9]*; do
    if grep -q '^State:.D' "$process/status" 2>/dev/null || grep -q fuse "$process/stack" 2>/dev/null; then
      tr '\0' ' ' <"$process/cmdline"
      echo
      cat "$process/stack"
    fi
  done
  journalctl --no-pager --boot --unit docker --unit containerd --unit 'srv-*' --unit 'nodekeep-disk-*' --lines 60
  grep -E '^(Start-Date|Commandline|Upgrade)' /var/log/apt/history.log | cut -c 1-300 | tail -30
  journalctl --no-pager --boot --priority warning --lines 40
  journalctl --no-pager --unit nodekeep-agent --lines 40
  timeout 20 docker ps --all
  for container in $(timeout 20 docker ps --all --format '{{.Names}}'); do
    if [[ $(health "$container") != healthy ]]; then timeout 20 docker logs --tail 40 "$container" 2>&1 | sed "s/^/$container: /"; fi
  done
}

[[ $EUID -eq 0 && -d $files ]] || {
  echo "Only run.sh starts this script." >&2
  exit 1
}
case ${1:-} in
  prepare | link | check | restarted | patched | hardened | closed | disk_used | disk_open | disk_missing | rebuild | diagnose) "$1" ;;
  install) install_nodekeep ;;
  *) exit 2 ;;
esac
((failures == 0)) || {
  echo "$failures checks failed"
  exit 1
}
