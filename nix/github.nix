# What the TV and the installer need to read private repositories.
{
  # The GitHub App that people sign in to: its client ID and its short name, as
  # in github.com/apps/NAME. Both are public. docs/github.md says how it
  # was registered. Without them there is only the key to add to a repository.
  clientId = "Iv23lioTRCPk3L5X8SxE";
  app = "oberon-tv";
  # From docs.github.com, "GitHub's SSH key fingerprints".
  knownHosts = ''
    github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl
  '';
}
