# Firmware without the parts for network cards of data centres and the chips
# of ARM phones: half of its 900 MB, which the ISO would carry along.
{ runCommand, compressFirmwareZstd, linux-firmware }:

let
  all = compressFirmwareZstd linux-firmware;
in
runCommand "linux-firmware-home-${linux-firmware.version}"
  {
    passthru.compressFirmware = false; # it already is
    inherit (linux-firmware) meta;
  }
  ''
    cp -r --no-preserve=ownership ${all} $out
    chmod -R u+w $out
    cd $out/lib/firmware
    rm -r qcom mellanox mrvl/prestera netronome qed dpaa2 cxgb4 bnx2x liquidio
    find . -xtype l -delete # names that pointed there
  ''
