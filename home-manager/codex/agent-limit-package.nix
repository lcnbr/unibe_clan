{
  python3,
  runCommand,
  writeShellApplication,
}:
let
  python = python3.withPackages (packages: [ packages.tomlkit ]);
  tests = runCommand "codex-agent-limit-tests" { nativeBuildInputs = [ python ]; } ''
    export PYTHONDONTWRITEBYTECODE=1
    python ${./tests/test_configure_agent_limit.py} ${./configure-agent-limit.py}
    touch "$out"
  '';
in
writeShellApplication {
  name = "configure-codex-agent-limit";
  runtimeInputs = [ python ];
  text = ''
    export PYTHONDONTWRITEBYTECODE=1
    exec python ${./configure-agent-limit.py} "$@"
  '';
  derivationArgs.passthru.tests.agent-limit = tests;
}
