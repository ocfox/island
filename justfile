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

# Initialize LUKS2 mini-state partition, generate kix PQ host key, seal concord, and sync mini to USB
mini-init-luks dev="/dev/disk/by-partlabel/mini-state":
    #!/usr/bin/env bash
    set -euo pipefail
    sudo nix shell nixpkgs#cryptsetup nixpkgs#e2fsprogs nixpkgs#age --command bash -c '
        set -euo pipefail
        dev="{{ dev }}"
        cryptsetup luksFormat --type luks2 --label mini-state "$dev"
        cryptsetup open "$dev" mini-state
        trap "umount /tmp/mini-state-mnt 2>/dev/null || true; cryptsetup close mini-state 2>/dev/null || true; rmdir /tmp/mini-state-mnt 2>/dev/null || true" EXIT
        mkfs.ext4 -F -L mini-state /dev/mapper/mini-state
        mkdir -p /tmp/mini-state-mnt
        mount /dev/mapper/mini-state /tmp/mini-state-mnt
        mkdir -p /tmp/mini-state-mnt/{kix,tailscale,iwd}
        chmod 700 /tmp/mini-state-mnt/kix
        age-keygen -o /tmp/mini-state-mnt/kix/host.key
        chmod 600 /tmp/mini-state-mnt/kix/host.key
        age-keygen -y /tmp/mini-state-mnt/kix/host.key > secrets/hosts/mini.pub
        chown "$(stat -c %u:%g secrets/hosts)" secrets/hosts/mini.pub
        sync
    '
    git add secrets/hosts/mini.pub
    just seal --host mini
    just mini-sync-usb

# Sync built NixOS mini kernel/initrd/squashfs and Limine entry onto ISLAND_ESP + ISLAND_MINI USB
mini-sync-usb:
    #!/usr/bin/env bash
    set -euo pipefail
    iso_out=$(nix build .#mini-iso --no-link --print-out-paths)
    toplevel=$(nix eval --raw .#nixosConfigurations.mini.config.system.build.toplevel)
    kernel=$(nix eval --raw .#nixosConfigurations.mini.config.system.build.kernel)/bzImage
    initrd=$(nix eval --raw .#nixosConfigurations.mini.config.system.build.initialRamdisk)/initrd
    sudo bash -c '
        set -euo pipefail
        mkdir -p /tmp/mini-iso-src /tmp/usb-esp-sync /tmp/usb-mini-sync
        trap "umount /tmp/mini-iso-src /tmp/usb-esp-sync /tmp/usb-mini-sync 2>/dev/null || true; rmdir /tmp/mini-iso-src /tmp/usb-esp-sync /tmp/usb-mini-sync 2>/dev/null || true" EXIT
        mount -o ro "'"$iso_out"'/iso/island-mini.iso" /tmp/mini-iso-src
        mount LABEL=ISLAND_ESP /tmp/usb-esp-sync
        mount LABEL=ISLAND_MINI /tmp/usb-mini-sync
        mkdir -p /tmp/usb-esp-sync/boot/mini
        cp -f "'"$kernel"'" /tmp/usb-esp-sync/boot/mini/bzImage
        cp -f "'"$initrd"'" /tmp/usb-esp-sync/boot/mini/initrd
        cp -f /tmp/mini-iso-src/nix-store.squashfs /tmp/usb-mini-sync/nix-store.squashfs
        sed -i "s|cmdline: init=[^ ]*|cmdline: init='"$toplevel"'/init|" /tmp/usb-esp-sync/limine.conf
        sync
    '
    echo "Synced mini ($toplevel) to USB."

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
