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
      ../cmd
      ../internal
      ../web
    ];
  };

  # Standard library only.
  vendorHash = null;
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
