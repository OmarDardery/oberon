# The pictures of the apps in the catalog.
{ runCommand, jq, appstream-data }:

runCommand "oberon-store-icons" { nativeBuildInputs = [ jq ]; } ''
  mkdir -p $out all
  for section in nixos-unstable nixos-unstable-unfree; do
    tar -xzf ${appstream-data}/appstream/$section/icons-128x128.tar.gz -C all
  done
  jq -r '.[].icon // empty' ${../internal/store/catalog.json} | sort -u | while read -r icon; do
    if [ -f "all/$icon" ]; then cp "all/$icon" $out/; fi
  done
  [ "$(ls $out | wc -l)" -gt 500 ]
''
