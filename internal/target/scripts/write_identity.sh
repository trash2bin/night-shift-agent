# write_identity.sh: печатает missing или present:<type>:<dev>:<ino>:<nlink> цели записи.
p=$1
r=$(readlink -f -- "$p") || exit 2
if [ ! -e "$r" ]; then
  printf '%s\n' missing
  exit 0
fi
info=$(stat -L -c '%F:%d:%i:%h' -- "$p") || exit 2
printf 'present:%s\n' "$info"
