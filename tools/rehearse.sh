#!/bin/bash
# No publisher credentials. Use only disposable profiles and public inputs.
set -euo pipefail
sol=$(realpath "${1:?Sol v0.3.39 checkout}")
export SOL_GITBOX_TAR=$(realpath "${2:?original GitBox 0.3.0 tar}")
export SOL_GITBOX_ADOPT=$(realpath "${3:?reviewed GitBox 0.4.0 tar}")
export SOL_ADOPT_CLI=$(realpath "${4:?Sol 0.3.39 binary}")
test "$("$SOL_ADOPT_CLI" version)" = 'sol 0.3.39'
test "$(git -C "$sol" rev-parse HEAD)" = b43c3b95e4664198ef3bd154842953b7fa28aba3
test -z "$(git -C "$sol" status --porcelain)"
sha() { sha256sum <"$1" | cut -d' ' -f1; }
test "$(sha "$SOL_GITBOX_TAR")" = 29c93dbfb9278c846f0a282014c474007b9550e705572af2ce7d49bc6f3fba2b
test "$(sha "$SOL_GITBOX_ADOPT")" = 4651a744ed5671a57632466bbf45899a02a4ab6c75170abfb0d8c5be9b217379
bash tools/build-check.sh "$sol"
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
case $# in
6)
  # Never generate or substitute a fixture for the signed release under review.
  export REVIEW_RECORD
  REVIEW_RECORD=$(realpath "$5")
  build/check-offer "$6" "$REVIEW_RECORD" "$SOL_GITBOX_ADOPT" first
  ;;
4)
  pin() { "$SOL_ADOPT_CLI" channel new "$1" --dir "$d" | awk '/^Channel /{print $3}'; }
  id=$(pin review)
  other=$(pin other)
  sign() {
   "$SOL_ADOPT_CLI" channel publish --dir "$d" --key review --app git --version "$1" --notes "Sol-No-Data-Change-From: $2" --artifact "linux-amd64=$3" --out "$4"
  }
  reject() { if build/check-offer "$@"; then echo 'invalid offer accepted' >&2; exit 1; fi; }
  export REVIEW_RECORD="$d/record"
  sign 0.4.0 0.3.0 "$SOL_GITBOX_ADOPT" "$REVIEW_RECORD"
  build/check-offer "$id" "$REVIEW_RECORD" "$SOL_GITBOX_ADOPT" first
  reject "$other" "$REVIEW_RECORD" "$SOL_GITBOX_ADOPT" first
  reject "$id" "$REVIEW_RECORD" "$SOL_GITBOX_TAR" first
  head -c -1 "$REVIEW_RECORD" >"$d/truncated"
  reject "$id" "$d/truncated" "$SOL_GITBOX_ADOPT" first
  # Exercise the ledger transition with a synthetic next package, never install it.
  mkdir "$d/pkg"
  tar xf "$SOL_GITBOX_ADOPT" -C "$d/pkg"
  sed -i 's/"0.4.0"/"0.4.1"/' "$d/pkg/app.json"
  tar cf "$d/next.tar" -C "$d/pkg" app.json ritbox icon.svg
  sleep 1
  sign 0.4.1 0.4.0 "$d/next.tar" "$d/next"
  args=("$id" "$d/next" "$d/next.tar" next 0.4.1 "$(sha "$d/next.tar")")
  build/check-offer "${args[@]}" "$REVIEW_RECORD" "$(sha "$REVIEW_RECORD")"
  reject "${args[@]}" "$REVIEW_RECORD" "$(sha "$d/next")"
  reject "${args[@]}" "$d/next" "$(sha "$d/next")"
  ;;
*) echo 'pass either four test inputs or also RECORD and PIN' >&2; exit 1;;
esac
# Replace only the fixture signer. Keep upstream adoption and rollback assertions.
cd "$sol"
python3 - "$d" <<'PY'
from pathlib import Path
import json, sys
d=Path(sys.argv[1])
src=Path("internal/e2e/adopt_test.go").resolve()
s=src.read_text()
s=s[:s.index("key, err := channels.NewKey")] + s[s.index("blob, err := os.ReadFile(next)"):]
s=s[:s.index("r := identity.Release{")] + '''raw, err := os.ReadFile(os.Getenv("REVIEW_RECORD"))
 must(err)
 r, err := identity.ParseRelease(raw)
 must(err)
 if r.Artifacts[0].Size != uint64(len(blob)) || !bytes.Equal(r.Artifacts[0].SHA256, sum[:]) { t.Fatal("record mismatch") }
 ''' + s[s.index('must(dev.Do(ctx, "POST"'):]
s=s.replace("offer.Seq == 1", "offer.Seq == r.Seq")
s=s.replace('"time"', '').replace('_, err = act(home, "sol.apps.rollback"', '''for _, extra := range [][]string{{"--check"}, {}} {
 run(cli, append([]string{"update","--dir",home.Dir(),"--apps"},extra...)...)
 check("0.4.0")
 }
 _, err = act(home, "sol.apps.rollback"''')
(d/"test.go").write_text(s)
(d/"overlay.json").write_text(json.dumps({"Replace":{str(src):str(d/"test.go")}}))
PY
go test -race -overlay="$d/overlay.json" -count=1 ./internal/e2e -run '^TestDirectAdoption$' -v | tee "$d/log"
grep -q '^--- PASS: TestDirectAdoption ' "$d/log"
