default:
    @just --list

# Switch system configuration (e.g. just switch, just switch wren, just switch kumo)
switch host="": (_rebuild "switch" host)

# Test system configuration without modifying bootloader
test host="": (_rebuild "test" host)

# Check all flake outputs and configurations
check:
    nix flake check

# Show kix secret status across all hosts
status *args:
    nix run .#kix-status -- {{ args }}

# Seal secrets for all hosts
seal *args:
    nix run .#kix-seal -- {{ args }}

# Edit or create an encrypted secret (e.g. just edit concord, just edit secrets/test.age)
edit file *args:
    nix run .#kix-edit -- {{ file }} {{ args }}

# Update custom packages in pkgs/ (e.g. just update, just update zen-browser)
update *args:
    ./pkgs/update.py {{ args }}

# Build the portable Nix To-Go live ISO image (mini)
iso:
    nix build .#mini-iso

# Unified rebuild dispatcher
_rebuild action host:
    #!/usr/bin/env bash
    set -euo pipefail

    if [ -z "{{ host }}" ]; then
        sudo nixos-rebuild {{ action }} --flake .
        exit 0
    fi

    nixos-rebuild {{ action }} \
        --flake ".#{{ host }}" \
        --target-host "{{ host }}" \
        --sudo \
        --use-substitutes
