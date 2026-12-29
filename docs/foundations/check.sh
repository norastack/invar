#!/usr/bin/env bash
# Self-contained miniature repositories for the v0.1.0 governance examples.
set -euo pipefail
tool=$(realpath "${1:?pass an invar executable}")
rules=$(cd "$(dirname "$0")/rules" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GOWORK=off GOPROXY=off
run() { "$tool" -C "$PWD" "$@"; }
reject() {
  local want=$1
  shift
  if run "$@" > "$work/report" 2>&1; then echo "expected $want"; exit 1; fi
  cat "$work/report"
  grep -Fq "$want" "$work/report"
}
check=(check --scope full --profile fast)
for name in goutils controlplane consumer; do
  mkdir "$work/$name"
  cd "$work/$name"
  mkdir .invar
  cp "$rules"/{config,features}.yaml .invar/
  cp "$rules/$name.yaml" .invar/architecture.yaml
  echo "module example.org/$name" >go.mod
  case "$name" in
    goutils) path=pkg/app; forbidden=github.com/norastack/controlplane/manager; rule=FOUNDATION-NO-UPSTREAM-APP ;;
    controlplane) path=manager; forbidden=github.com/LiangNing7/nora/pkg/apis; rule=FOUNDATION-NO-PRODUCT ;;
    consumer)
      mkdir -p cmd/sample internal/sample/{api,controller}
      for pkg in api controller; do echo "package $pkg" > "internal/sample/$pkg/reg.go"; done
      cat >cmd/sample/main.go <<'GO'
package main
import _ "example.org/consumer/internal/sample/api"
import _ "example.org/consumer/internal/sample/controller"
func main() {}
GO
      run "${check[@]}"
      cp cmd/sample/main.go "$work/saved"
      for pkg in api controller; do
        grep -v "/$pkg\"" "$work/saved" >cmd/sample/main.go
        reject INV-ARCH-ORPHAN "${check[@]}"
      done
      cp "$work/saved" cmd/sample/main.go
      run "${check[@]}"
      continue ;;
  esac
  mkdir -p "$path" contract fixture
  echo "module $forbidden" >fixture/go.mod
  echo 'package foreign' >fixture/lib.go
  go mod edit -require="$forbidden@v0.0.0" -replace="$forbidden=./fixture"
  echo 'package library' >"$path/public.go"
  run "${check[@]}"
  reject INV-ARCH-UNCLAIMED guard --pre-write internal/unknown/file.go
  echo "import _ \"$forbidden\"" >>"$path/public.go"
  reject "$rule" "${check[@]}"
  echo 'package library' >"$path/public.go"
  cat >contract/check_test.go <<'GO'
package contract
import (
  "testing"
  lib "example.org/PLACEHOLDER"
)
func TestCall(t *testing.T) { if lib.Public()!=1 { t.Fatal("consumer mismatch") } }
GO
  sed -i "s|PLACEHOLDER|$name/$path|" contract/check_test.go
  echo 'func Public() int { return 1 }' >>"$path/public.go"
  git init -q
  git add .
  git -c user.email=sample@example.org -c user.name=fixture commit -qm baseline
  echo '// Compatible.' >>"$path/public.go"
  run verify --profile task --base HEAD | tee "$work/pass"
  grep -q PUBLIC-CONSUMER "$work/pass"
  sed -i 's/return 1/return 2/' "$path/public.go"
  reject PUBLIC-CONSUMER verify --profile task --base HEAD
done
