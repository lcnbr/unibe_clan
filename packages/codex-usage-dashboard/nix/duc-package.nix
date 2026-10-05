{ duc }:

# The dashboard must not follow a directory replaced by a symlink or cross a
# same-device bind mount. Upstream Duc 1.4.6 also needs JSON escaping/comma fixes
# for directory-only exports; keep the compatibility patch pinned to our flake.
duc.overrideAttrs (old: {
  patches = (old.patches or [ ]) ++ [ ./duc-no-follow.patch ];
})
