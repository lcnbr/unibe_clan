{
  buildGoModule,
  lib,
  nodejs,
  duc,
}:

let
  storageDuc = import ./nix/duc-package.nix { inherit duc; };
in
buildGoModule rec {
  pname = "codex-usage-dashboard";
  version = "0.1.0";

  src = lib.cleanSource ./.;
  vendorHash = null;

  subPackages = [ "cmd/codex-usage-dashboard" ];
  nativeCheckInputs = [ nodejs storageDuc ];
  ldflags = [
    "-s"
    "-w"
    "-X main.version=${version}"
  ];

  doCheck = true;
  checkPhase = ''
    runHook preCheck
    export DUC_TEST_BIN=${storageDuc}/bin/duc
    go test ./...
    node --check internal/web/static/assets/account_logic.js
    node --check internal/web/static/assets/storage_logic.js
    node --check internal/web/static/assets/storage_browser.js
    node --check internal/web/static/assets/render_logic.js
    node --check internal/web/static/assets/quota_rows.js
    node --check internal/web/static/assets/app.js
    node --check internal/web/static/assets/notices.js
    node --test internal/web/account_logic_test.cjs
    node --test internal/web/storage_logic_test.cjs
    node --test internal/web/storage_browser_test.cjs
    node --test internal/web/render_logic_test.cjs
    node --test internal/web/quota_rows_test.cjs
    node --test internal/web/layout_test.cjs
    node --test internal/web/notices_test.cjs
    runHook postCheck
  '';

  meta = {
    description = "Tailnet-only dashboard for isolated local Codex account quotas";
    mainProgram = "codex-usage-dashboard";
    platforms = lib.platforms.linux;
  };
}
