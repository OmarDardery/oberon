{
  lib,
  buildGoModule,
  libxkbcommon,
  version ? "dev",
}:

buildGoModule {
  pname = "oberon";
  inherit version;

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ../go.mod
      ../go.sum
      ../cmd
      ../internal
      ../web
    ];
  };

  # Only age, for the backup, and what it needs itself.
  vendorHash = "sha256-ubwBLDTc773LXauL5M3uPMW8+x2qdkYFch0qi/swYWQ=";
  subPackages = [ "cmd/oberon" ];
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
    "-X main.version=${version}"
  ];

  # Test every package, not only the built one. xkbcli checks that the
  # virtual keyboard's generated keymap compiles.
  nativeCheckInputs = [ libxkbcommon ];
  checkPhase = ''
    runHook preCheck
    go test ./...
    runHook postCheck
  '';

  meta = {
    description = "TV-style home screen and phone remote for the Umbriel Wayland compositor";
    homepage = "https://github.com/OmarDardery/oberon";
    # No licence has been chosen yet; see the README.
    platforms = lib.platforms.linux;
    mainProgram = "oberon";
  };
}
