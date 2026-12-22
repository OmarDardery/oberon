# What the TV and the installer need to read private repositories.
{
  # The GitHub App that people sign in to: its client ID and its short name, as
  # in github.com/apps/NAME. Both are public. docs/os.md says how to register
  # one. While they are empty, there is only the key to add to a repository.
  clientId = "";
  app = "";
  # From docs.github.com, "GitHub's SSH key fingerprints".
  knownHosts = ''
    github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl
  '';
}
