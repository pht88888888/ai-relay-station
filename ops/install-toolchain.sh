#!/usr/bin/env bash
# 安装维护工具链：Go 1.26.10 / Bun / Node 24（幂等）
set -euo pipefail

GO_VER=1.26.10
NODE_VER=${NODE_VER:-24.22.2}

need_go=1
if /usr/local/go/bin/go version 2>/dev/null | grep -q "go$GO_VER "; then need_go=0; fi

if [ "$need_go" = 1 ]; then
  echo "== 安装 Go $GO_VER"
  tmp=$(mktemp -d)
  curl -fsSL "https://go.dev/dl/go$GO_VER.linux-amd64.tar.gz" -o "$tmp/go.tgz"
  rm -rf /usr/local/go
  tar -C /usr/local -xzf "$tmp/go.tgz"
  rm -rf "$tmp"
fi
/usr/local/go/bin/go version

if ! command -v bun >/dev/null 2>&1; then
  echo "== 安装 Bun"
  curl -fsSL https://bun.sh/install | bash
fi
export PATH="$HOME/.bun/bin:$PATH"
bun --version

if ! command -v node >/dev/null 2>&1; then
  echo "== 安装 Node $NODE_VER"
  tmp=$(mktemp -d)
  url="https://nodejs.org/dist/v$NODE_VER/node-v$NODE_VER-linux-x64.tar.xz"
  curl -fsSL "$url" -o "$tmp/node.tar.xz"
  mkdir -p /usr/local/lib/nodejs
  tar -C /usr/local/lib/nodejs -xJf "$tmp/node.tar.xz"
  ln -sf "/usr/local/lib/nodejs/node-v$NODE_VER-linux-x64/bin/node" /usr/local/bin/node
  ln -sf "/usr/local/lib/nodejs/node-v$NODE_VER-linux-x64/bin/npm"  /usr/local/bin/npm
  ln -sf "/usr/local/lib/nodejs/node-v$NODE_VER-linux-x64/bin/npx"  /usr/local/bin/npx
  rm -rf "$tmp"
fi
node -v; npm -v

echo
echo "== 工具链就绪"
echo "  Go    /usr/local/go/bin/go"
echo "  Bun   $(command -v bun)"
echo "  Node  $(command -v node)"
