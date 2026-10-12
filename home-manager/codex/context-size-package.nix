{
  python3,
  runCommand,
  writeShellApplication,
}:
let
  python = python3.withPackages (packages: [ packages.tomlkit ]);
  tests = runCommand "codex-context-size-tests" { nativeBuildInputs = [ python ]; } ''
    python ${./tests/test_configure_context_size.py} ${./configure-context-size.py}
    touch "$out"
  '';
in
writeShellApplication {
  name = "configure-codex-context-size";
  runtimeInputs = [ python ];
  text = ''
    exec python ${./configure-context-size.py} "$@"
  '';
  derivationArgs.passthru.tests.context-size = tests;
}
