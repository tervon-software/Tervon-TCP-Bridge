#!/usr/bin/env bash
# Verify dispatch without invoking production installers.
set -euo pipefail
repo=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cp "$repo/install.sh" "$tmp/install.sh"
mkdir -p "$tmp/integrations/android-ingress" "$tmp/integrations/tdp"
for file in install-m6.py install-pair.py; do
  printf 'import sys\nprint(sys.argv[0], *sys.argv[1:])\n' > "$tmp/integrations/android-ingress/$file"
done
printf 'import sys\nprint(sys.argv[0], *sys.argv[1:])\n' > "$tmp/integrations/tdp/install-tdp.py"
bash -n "$tmp/install.sh"
for entry in '1:install-m6.py' '2:install-pair.py' '3:install-tdp.py'; do
  selection=${entry%%:*}
  expected=${entry#*:}
  output=$(printf '%s\n' "$selection" | bash "$tmp/install.sh" --check)
  [[ "$output" == *"$expected --check"* ]] || { echo "FAIL: $selection" >&2; exit 1; }
done
set +e
printf '4\n' | bash "$tmp/install.sh" >/dev/null 2>&1
code=$?
set -e
[[ "$code" == 2 ]] || { echo "FAIL: invalid selection exit $code" >&2; exit 1; }
echo 'INSTALL_SELECTOR=PASS (isolated dispatch only)'
