# Let users opt in to numtide's binary cache for llm-agents.nix
# (https://github.com/numtide/llm-agents.nix) without adding it to every build
# on the machine. Untrusted users may only use substituters listed in
# trusted-substituters, and only with keys the daemon already trusts.
#
# Opt in per user, for example in ~/.config/nix/nix.conf:
#   extra-substituters = https://cache.numtide.com
# or per command with `--option extra-substituters https://cache.numtide.com`.
{
  nix.settings = {
    trusted-substituters = ["https://cache.numtide.com"];
    trusted-public-keys = ["niks3.numtide.com-1:DTx8wZduET09hRmMtKdQDxNNthLQETkc/yaX7M4qK0g="];
  };
}
