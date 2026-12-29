#!/usr/bin/env bash
# Run each stage under the host's build/test resource guard. Never write upstream.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
stage=${1:?stage}
out=$(realpath -m "${2:?evidence directory}")
tool=$(realpath "${3:?candidate Invar executable}")
export GOWORK=off
mkdir -p "$out"
cd "$out"
exec > >(tee -a "$stage.log") 2>&1
set -x
date -Is
go version
"$tool" -C "$here" version
sha256sum "$tool" "$here"/{replay.sh,consumers.py}
test_go() {
  if command -v go-test-guarded >/dev/null; then
    go-test-guarded -p=1 -ldflags="-s -w" "$@"
  else
    go test -p=1 -ldflags="-s -w" "$@"
  fi
}
snapshot() {
  local rev
  rev=$(git -C "$1" rev-parse --verify "$2^{commit}")
  if [[ -f upstream.rev ]]; then
    test "$(cat upstream.rev)" = "$rev"
    return
  fi
  mkdir upstream
  git -C "$1" archive "$rev" | tar -xf - -C upstream
  echo "$rev" >upstream.rev
  head -n 4 upstream/go.mod
}
echo_test() {
  local label=$1
  head -n 4 go.mod
  for cmd in echo-service echo-once; do
    go build -p=1 -ldflags="-s -w" -o "$out/$label-$cmd" "./cmd/$cmd"
    go version -m "$out/$label-$cmd" >"$out/$label-$cmd.modules"
    grep -E 'goutils|k8s.io/|controller-runtime' "$out/$label-$cmd.modules"
    if grep -Eq 'github.com/norastack/controlplane|sigs.k8s.io/controller-runtime|k8s.io/apiserver[[:space:]]' "$out/$label-$cmd.modules"; then
      echo "unexpected control plane import"; exit 1
    fi
  done
  python3 "$out/upstream/examples/echo/check.py" "$out/$label-echo-service" "$out/$label-echo-once"
}
plane_test() {
  local label=$1 pkg=$2
  test_go -c -vet=off -gcflags=k8s.io/...=-dwarf=false -o "$out/$label.test" "$pkg"
  go version -m "$out/$label.test" >"$out/$label.modules"
  go list -m -f '{{.Path}} {{.Version}} {{.GoVersion}}' github.com/norastack/controlplane example.com/controlplane k8s.io/api k8s.io/apimachinery k8s.io/apiserver k8s.io/client-go sigs.k8s.io/controller-runtime go.etcd.io/etcd/client/v3 | tee "$out/$label.graph"
  "$out/$label.test" -test.count=1 -test.v -test.timeout=120s -test.run '^TestSample$' | tee "$out/$label.raw"
  grep -q '^--- PASS: TestSample ' "$out/$label.raw"
  grep -q 'B1 read back uid=' "$out/$label.raw"
  grep -q 'B2 deleted, 10 consecutive 404 responses' "$out/$label.raw"
}
case "$stage" in
plain)
  python3 "$here/consumers.py" plain "$tool" "$out"
  cd consumer
  test_go -count=1 ./...
  go build -p=1 ./...
  test "$(go list -m all)" = example.org/echo
  ;;
A-ref)
  snapshot "${4:?absolute upstream repository}" "${5:?fixed commit}"
  cd upstream/examples/echo
  echo_test ref
  ;;
A|A-build)
  if [[ "$stage" = A ]]; then
    python3 "$here/consumers.py" A "$tool" "$out"
    # Seed the dependency checksums, then resolve independently.
    cp "$out/upstream/go.sum" consumer/
    (cd consumer && go mod tidy)
  fi
  cd consumer
  echo_test published
  test_go -count=1 ./...
  ;;
A-work)
  if [[ ! -e go.work ]]; then go work init ./upstream ./consumer; fi
  export GOWORK="$out/go.work"
  cd consumer
  echo_test candidate
  ;;
B-ref)
  snapshot "${4:?absolute upstream repository}" "${5:?fixed commit}"
  etcd --version
  if [[ ! -e go.work ]]; then go work init ./upstream ./upstream/examples; fi
  export GOWORK="$out/go.work"
  cd upstream/examples
  plane_test ref ./sample
  ;;
B|B-build)
  if [[ "$stage" = B ]]; then python3 "$here/consumers.py" B "$tool" "$out"; fi
  export GOWORK="$out/go.work"
  go work use ./consumer
  cd consumer
  plane_test generated ./plane
  ;;
N1-static)
  cd consumer/plane
  registration() { test_go -count=1 -v sample_registration_test.go; }
  registration
  cp run.go "$out/static.saved"
  trap 'cp "$out/static.saved" run.go' EXIT
  for call in 'Group()' 'SampleController()'; do
    grep -vF "$call," "$out/static.saved" >run.go
    if registration > "$out/$call.txt" 2>&1; then exit 1; fi
    grep -F "expected exactly one $call argument to" "$out/$call.txt"
    cp "$out/static.saved" run.go
    registration
  done
  trap - EXIT
  ;;
N1-api|N1-controller)
  export GOWORK="$out/go.work"
  cd consumer
  file=plane/run.go
  if [[ "$stage" = N1-api ]]; then
    call='Group(),'
    expected='run.go Run/apiserver.Run: .*no API group registered'
  else
    call='SampleController(),'
    expected='run.go Run/manager.Run: .*no controller registered'
  fi
  cp "$file" "$out/$stage.saved"
  trap 'cp "$out/$stage.saved" "$file"' EXIT
  grep -nF "$call" "$file"
  grep -vF "$call" "$out/$stage.saved" > "$file"
  # Successful linking is mandatory before a negative result can count.
  test_go -c -vet=off -gcflags=k8s.io/...=-dwarf=false -o "$out/$stage.test" ./plane
  if "$out/$stage.test" -test.count=1 -test.v -test.timeout=120s -test.run '^TestSample$' > "$out/$stage.raw" 2>&1; then
    echo "missing registration escaped detection"; exit 1
  fi
  grep -E "$expected" "$out/$stage.raw"
  cp "$out/$stage.saved" "$file"
  trap - EXIT
  cmp "$file" "$out/$stage.saved"
  plane_test "$stage-restored" ./plane
  ;;
*) echo "unknown stage $stage"; exit 2 ;;
esac
echo "$stage PASS"
