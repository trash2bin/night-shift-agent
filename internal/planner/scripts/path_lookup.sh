# path_lookup.sh: ищет исполняемый файл по PATH в окружении sh -c.
name=$1
search=$2
if [ -n "$search" ]; then PATH=$search; fi
oldIFS=$IFS
IFS=:
for dir in $PATH; do
  [ -n "$dir" ] || dir=.
  if [ -f "$dir/$name" ] && [ -x "$dir/$name" ]; then
    printf '%s\n' "$dir/$name"
    exit 0
  fi
done
IFS=$oldIFS
exit 1
