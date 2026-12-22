# What it takes to build a changed configuration, beyond what is in the system
# itself. Without these the installer would have to download them.
# install-test.nix notices when one is missing: its machine has no network.
{ pkgs }:
with pkgs;
[
  stdenvNoCC
  ckbcomp # the console's keyboard
  findXMLCatalogs
  getconf
  jq.dev
  kmod.dev
  libcap-text-verifier
  libxslt.bin
  lndir
  makeShellWrapper
  microcode-amd
  microcode-intel
  nukeReferences
]
