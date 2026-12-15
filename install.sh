#!/usr/bin/env bash
set -euo pipefail
repo=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
printf '%s\n' '1) Android TervonVPN DPI → сервер' '2) Linux → Linux' '3) TDP Linux (изолированная установка)'
read -rp 'Сценарий установки [1]: ' scenario
case "${scenario:-1}" in
    1) script="$repo/integrations/android-ingress/install-m6.py" ;;
    2) script="$repo/integrations/android-ingress/install-pair.py" ;;
    3) script="$repo/integrations/tdp/install-tdp.py" ;;
    *) echo 'Выберите 1, 2 или 3' >&2; exit 2 ;;
esac
exec python3 "$script" "$@"
