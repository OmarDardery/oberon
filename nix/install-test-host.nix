# What install-test.nix adds to the TV it installs: the test driver's back
# door, and a disk with a few packages in place of the internet.
{ lib, modulesPath, ... }:
{
  imports = [ "${modulesPath}/testing/test-instrumentation.nix" ];
  nix.settings = {
    substituters = lib.mkForce [ "file:///cache?trusted=1" ];
    extra-substituters = lib.mkForce [ ];
  };
  fileSystems."/cache" = {
    device = "/dev/disk/by-label/cache";
    fsType = "ext4";
    options = [ "ro" "nofail" ];
  };
}
