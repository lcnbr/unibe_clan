# Home Manager User Environment

Welcome to your personal user environment management system! This setup automatically provides you with Home Manager configurations so you can customize your environment without affecting the system or other users.

## How It Works

When an account's home is initialized, the system automatically:

1. **Creates your Home Manager configuration** in `~/.config/home-manager/`
2. **Shows you a greeting** with next steps (only when config exists but isn't activated)
3. **Provides both Fish and Bash shells** with custom greeting integration

The greeting message appears in your shell until you activate Home Manager - then it disappears automatically.

## Getting Started

### Step 1: Activate Your Configuration

Your configuration is already created! Just activate it:

```bash
nh home switch .config/home-manager -b backup
```

### Step 2: Customize Your Environment

Edit your personal configuration:

```bash
cd ~/.config/home-manager
$EDITOR home.nix
```

### Step 3: Apply Changes

Whenever you make changes:

```bash
nh home switch
```

That's it! Changes apply immediately without system rebuilds or sudo.

## What's Already Set Up

Your `~/.config/home-manager/` directory contains:
- **`home.nix`** - Your personal configuration (generated from template)
- **`flake.nix`** - Nix flake definition for your setup
- **`flake.lock`** - Starts with the managed accounts' pinned dependency versions
- **`claude-code.nix`** and **`claude-code-manifest.json`** - Pinned Claude package definition and binary manifest
- **`cargo-build-cache.nix`** - Host-local Cargo cache policy (enabled on itphlies)
- **`.gitignore`** - Ignores build results

## Codex and Claude

The starter `home.nix` installs both `codexPackage` and `claudePackage`, supplied
by its companion flake. Codex comes from the locked `codex-nix` input, not the
unrelated `pkgs.codex` package. Claude uses the same package definition and
checksum-pinned official binary manifest as the managed Codex accounts. The
initial `flake.lock` is copied from those accounts' standalone flake, so new
setups start with matching dependency versions rather than resolving the latest
versions at first activation. Only the `claude-code` unfree package is allowed.

After activating Home Manager, check both CLIs:

```bash
codex --version
claude --version
```

Each person signs in independently. The starter does not copy credentials,
enable Claude Remote Control, accept workspace trust, configure agent sessions,
or start background services.

These defaults apply only when seeding a missing starter configuration. Existing
`home.nix`, flake, lockfile, package files, symlinks, and private permissions are
preserved; an administrator deployment does not retrofit personal configs.
Standalone copies do not silently follow future host updates. Users control
their own flake lock updates, and the separate Claude manifest remains pinned
until deliberately updated.

For an existing setup, merge these changes rather than replacing personal files:

- Add the `codex-nix` input and `extraSpecialArgs` wiring from
  `/etc/home-manager-templates/default-standalone-flake.nix` to your `flake.nix`.
- Copy the Claude package definition and manifest into your config directory
  only if you do not already have customized versions.
- Replace `pkgs.codex` in `home.packages` with the injected `codexPackage` and
  `claudePackage`, and accept both arguments in `home.nix`.
- Review and update your lockfile intentionally before running `nh home switch`.

## Rust build caches on itphlies

On itphlies, the local `cargo-build-cache.nix` companion configures Cargo >=1.91
to put intermediate outputs in the non-snapshotted
`/common/build-cache/<account>/{workspace-path-hash}` dataset. Each checkout gets
its own cache; final binaries remain in `target/`. No compiler is installed or
upgraded, and project files remain untouched. Other hosts receive a no-op
companion. See the administrator's `docs/cargo-build-cache.md` for caveats and
isolated-Cargo-home exceptions. Keep research results out of disposable caches.

## Shell Integration

- **Fish Shell**: Default shell with custom `fish_greeting` function
- **Bash**: Also available with greeting integration
- **Automatic Greeting**: Shows setup instructions until Home Manager is activated
- **Debug Tool**: Use `check-hm-greeting` to troubleshoot greeting behavior

## What You Can Customize

### Install Personal Packages
```nix
home.packages = with pkgs; [
  python3
  nodejs
  ripgrep
  fd
];
```

### Configure Programs
```nix
programs = {
  git = {
    enable = true;
    userName = "Your Name";
    userEmail = "your.email@example.com";
  };

  fish = {
    enable = true;
    shellAliases = {
      ll = "ls -la";
      ".." = "cd ..";
      grep = "rg";
    };
    functions = {
      mkcd = "mkdir -p $argv[1]; and cd $argv[1]";
    };
  };

  helix = {
    enable = true;
    defaultEditor = true;
  };
  
  direnv = {
    enable = true;
    nix-direnv.enable = true;
  };
};
```

### Manage Dotfiles
```nix
home.file = {
  ".config/starship.toml".text = ''
    format = "$username$hostname$directory$git_branch$character"
    [character]
    success_symbol = "[➜](bold green)"
  '';
};
```

### Set Environment Variables
```nix
home.sessionVariables = {
  EDITOR = "helix";
  BROWSER = "firefox";
  PAGER = "less";
};
```


## Useful Commands

```bash
# Apply your configuration
nh home switch

# Search for packages
nh search package-name

# Update your packages
cd ~/.config/home-manager && nix flake update

# Check configuration for errors
cd ~/.config/home-manager && nix flake check

# See your Home Manager generations (for rollback)
home-manager generations
```

## Troubleshooting

### Configuration Errors
```bash
# Check for syntax errors
cd ~/.config/home-manager && nix flake check

# See detailed error messages
cd ~/.config/home-manager && nh home switch --show-trace
```

## Version Control Your Config

It's recommended to version control your personal configuration:

```bash
cd ~/.config/home-manager
git init
git add .
git commit -m "Initial Home Manager configuration"
```

## Finding More Options

- **Home Manager Manual**: https://nix-community.github.io/home-manager/
- **All Available Options**: https://home-manager-options.extranix.com/
- **Package Search**: https://search.nixos.org/packages
- **NixOS Options**: https://search.nixos.org/options
