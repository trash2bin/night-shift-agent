# writable.sh: проверяет право записи и проход родителя для предусловия writable.
p=$1
if [ -L "$p" ]; then
  p=$(readlink -f -- "$p") || { printf '%s\n' not-writable; exit 0; }
fi
if [ -e "$p" ]; then
  d=$(dirname -- "$p")
  if [ -w "$p" ] && [ -x "$d" ]; then printf '%s\n' writable; else printf '%s\n' not-writable; fi
  exit 0
fi
d=$(dirname -- "$p")
if [ -d "$d" ] && [ -w "$d" ] && [ -x "$d" ]; then printf '%s\n' writable; else printf '%s\n' not-writable; fi
