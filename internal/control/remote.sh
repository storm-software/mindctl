# Runs on a server, over SSH, to make it one of a router's machines. The
# router puts VERSION, ROUTER, TUNNEL, CODE and NAME before this text.
set -eu

# The shell reads this text from its input. The braces make it read all of it
# first, and keep what it runs from reading the rest.
{
bin="$HOME/.local/bin"
# A login shell knows where the user's agents are installed. Its profile may
# print a greeting, so only the last line counts.
login=$("${SHELL:-sh}" -lc 'printf "\n%s" "$PATH"' 2>/dev/null | tail -n 1)
PATH="$bin:${login:-$PATH}"
export PATH

fetch() {
  if command -v curl >/dev/null 2>&1; then curl -fsSL "$1"; else wget -qO- "$1"; fi
}

# Any answer counts, also a refusal: the question is whether it is reachable.
reach() {
  if command -v curl >/dev/null 2>&1; then
    curl -s -m 5 -o /dev/null "$1"
  else
    wget -q -T 5 -O /dev/null "$1" || [ $? -eq 8 ]
  fi
}

if ! mindctl serve service >/dev/null 2>&1; then
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  case $os in
    linux | darwin) ;;
    *) echo "mindctl cannot set up a $os machine over SSH" >&2; exit 1 ;;
  esac
  arch=$(uname -m)
  case $arch in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) echo "mindctl has no build for $arch" >&2; exit 1 ;;
  esac
  releases=https://github.com/storm-software/mindctl/releases
  case $VERSION in
    "" | dev)
      VERSION=$(fetch https://api.github.com/repos/storm-software/mindctl/releases/latest |
        sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p' | head -n 1)
      [ -n "$VERSION" ] || { echo "could not find the latest mindctl release" >&2; exit 1; }
      ;;
  esac
  archive="mindctl_${VERSION}_${os}-${arch}.tar.gz"
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  cd "$work"
  fetch "$releases/download/v$VERSION/$archive" >"$archive"
  fetch "$releases/download/v$VERSION/checksums.txt" | grep " $archive\$" >sum
  if command -v sha256sum >/dev/null 2>&1; then sha256sum -c sum >/dev/null; else shasum -a 256 -c sum >/dev/null; fi
  tar -xzf "$archive" mindctl
  mkdir -p "$bin"
  mv mindctl "$bin/mindctl"
  chmod 755 "$bin/mindctl"
  cd /
  if ! mindctl serve service >/dev/null 2>&1; then
    echo "mindctl $VERSION cannot run as a server; install a newer mindctl on this machine" >&2
    exit 1
  fi
fi

how=direct
if [ -z "$ROUTER" ] || ! reach "$ROUTER/v8/relay/pair"; then
  [ -n "$TUNNEL" ] || { echo "this server cannot reach $ROUTER" >&2; exit 1; }
  ROUTER=$TUNNEL
  how=tunnel
fi
mindctl relay join "$ROUTER" "$CODE" --name "$NAME"
mindctl serve service install
echo "mindctl-joined=$how"
} </dev/null
