# Optional reset notices

Enable the collector alongside the existing dashboard service:

```nix
services.codexUsageDashboard.notices = {
  enable = true;
  user = "lcnbr"; # Existing normal user with an authenticated ~/.codex.
};
```

The existing Clan `server` role enables this configuration, using its pinned
Codex CLI. No additional API key or Clan secret is created. Standalone module
users get notices disabled by default; the server receives `--notices-file ''`
and no notice group, service or timer is created.

`codex-reset-notice-collector.service` runs the package's actual
`reset-notice-collector` subcommand. The worker invokes `gpt-6-luna` through
Codex with a read-only sandbox and disabled tools; it does not alter quota
snapshots or account history. The timer starts two minutes after boot and ten
minutes after the previous invocation finishes. The feed's forty-minute TTL
still governs fetch freshness. Twelve 90-second analyses plus bounded network
fetches fit within a thirty-minute service startup deadline. The timer is
enabled in `timers.target`; `Persistent=true` does not add catch-up semantics to
its monotonic triggers. See the [systemd timer reference](https://www.freedesktop.org/software/systemd/man/latest/systemd.timer.html#Persistent=).

The state directory `/var/lib/codex-reset-notices` is owned by the selected user
and the dedicated `codex-reset-notices` reader group, mode 0750. The worker owns
private `queue.json` (0600) and atomically publishes `notices.json` (0640). Only
the published file is readable by the dashboard's supplementary reader group.
Missing or temporarily unavailable optional notices do not prevent serving the
dashboard.

The collector hides homes with `ProtectHome=tmpfs`, binding only the selected
user's `.codex` directory with write access for atomic OAuth refresh. Private
temporary storage holds its working directory outside projects and homes. It
hides dashboard runtime sockets, safe-cleanup sockets, dashboard state, global
Codex hook requirements, `/common` and `/shared`. Namespace restrictions and
the openat2-blocking SUID/SGID restriction are disabled specifically for this
service so Codex's unprivileged bubblewrap sandbox can start. Empty capability
bounds, NoNewPrivileges and strict filesystem protection still apply.
`RemoveIPC=false` preserves the real user's interactive IPC. Do not disable the
worker's sandbox to accommodate an incompatible host; failed work must stay
queued. Authentication contents must never be printed during verification.

The collector and timer deliberately stay outside the `codex-usage-*` service
namespace and do not depend on the dashboard being online. Existing host
dataset preparation requirements are ordered before the collector and its
Codex directory gets an explicit mount dependency. Bubblewrap is explicitly
included on the service PATH since the hidden user profile cannot supply it.
Empty read-only mounts hide the runtime socket directories even when they are
created after the collector starts, and hide `/etc/codex` without causing
permission errors when the CLI probes optional admin configuration.
This module does not log in,
rotate keys or deploy services by itself.
