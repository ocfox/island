{
  lib,
  stdenv,
  buildGoModule,
  makeWrapper,
  age,
  runCommand,
  writeText,
  makeInitrdNG,
  linuxPackages,
  pkgsStatic,
  grub2_efi,
  cloudModules ? [
    "virtio_pci"
    "virtio_net"
    "virtio_blk"
    "virtio_scsi"
    "virtio_rng"
    "sd_mod"
    "ena"
    "nvme"
    "nvme_core"
    "gve"
    "mana"
    "hv_netvsc"
    "hv_storvsc"
    "vmxnet3"
    "vmw_pvscsi"
    "xen_netfront"
    "xen_blkfront"
    "xen_scsifront"
    "ixgbevf"
    "e1000e"
    "e1000"
    "igb"
    "r8169"
    "tg3"
    "bnxt_en"
    "mlx4_en"
    "mlx5_core"
    "ahci"
    "ata_piix"
    "ata_generic"
    "fat"
    "vfat"
    "nls_cp437"
    "nls_iso8859_1"
    "ext4"
    "btrfs"
    "crc32c"
    "zstd_compress"
  ],
}:
let
  inherit (linuxPackages) kernel;
  ver = kernel.modDirVersion;
  version = "0.2.0";
  vendorHash = "sha256-oHIT1WYRdj1i9FsBx1BOJpmLOraqZ66LHyBVb3g67VM=";

  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.difference ./. ./package.nix;
  };

  # Single source of truth for RAM-stage kernel modules (read directly by /init).
  targetModules = cloudModules;

  modulesFile = writeText "induo-modules.list" (lib.concatStringsSep "\n" targetModules + "\n");

  modules =
    runCommand "induo-modules"
      {
        nativeBuildInputs = [ pkgsStatic.kmod ];
      }
      ''
        src=${kernel.modules}
        dst=$out/lib/modules/${ver}
        mkdir -p "$dst"

        for f in modules.builtin modules.builtin.modinfo modules.order; do
          if [ -e "$src/lib/modules/${ver}/$f" ]; then
            cp "$src/lib/modules/${ver}/$f" "$dst/$f"
          fi
        done

        for m in ${toString targetModules}; do
          for f in $(modprobe -d "$src" -S "${ver}" --show-depends "$m" 2>/dev/null | awk '{print $2}'); do
            if [ -n "$f" ] && [ -f "$f" ]; then
              rel="''${f#$src/lib/modules/${ver}/}"
              mkdir -p "$dst/$(dirname "$rel")"
              cp -n "$f" "$dst/$rel" 2>/dev/null || true
            fi
          done
        done

        depmod -b "$out" ${ver}
      '';

  udhcpcScript = writeText "udhcpc.script" ''
    #!/bin/sh
    [ "$1" = "bound" ] || [ "$1" = "renew" ] || exit 0
    [ -n "$ip" ] && ip addr add "$ip/$mask" dev "$interface" 2>/dev/null || true
    [ -n "$router" ] && ip route add default via "$router" dev "$interface" onlink 2>/dev/null || true
  '';

  # Minimal static Go binary used inside the RAM stage (no ldflags pointing at stage
  # so the stage closure never references itself).
  induoAgent = buildGoModule {
    pname = "induo-agent";
    inherit version src vendorHash;

    env.CGO_ENABLED = 0;
    ldflags = [
      "-s"
      "-w"
    ];

    doCheck = false;
  };

  initScript = writeText "init" ''
    #!/bin/sh
    export PATH=/bin:/sbin

    mkdir -p /proc /sys /dev /run /tmp /etc /etc/induo /root /root/.ssh
    mount -t proc proc /proc
    mount -t sysfs sysfs /sys
    mount -t devtmpfs devtmpfs /dev
    mkdir -p /dev/pts /dev/shm
    mount -t devpts devpts /dev/pts
    mount -t tmpfs tmpfs /run

    # Mirror early boot logs to both VNC tty0 and the first available serial console.
    log() {
      echo "$*" > /dev/tty0 2>/dev/null || true
      for tty in /dev/ttyS0 /dev/ttyAMA0; do
        [ -c "$tty" ] && echo "$*" > "$tty" 2>/dev/null || true
      done
    }

    log "=== INDUO RAM STAGE INIT ==="

    if [ -f /etc/induo/modules ]; then
      while read -r m; do
        [ -n "$m" ] && modprobe "$m" 2>/dev/null || true
      done < /etc/induo/modules
    fi
    for a in $(cat /sys/bus/pci/devices/*/modalias /sys/bus/virtio/devices/*/modalias 2>/dev/null); do
      modprobe "$a" 2>/dev/null || true
    done
    mdev -s 2>/dev/null || true

    t=0
    while [ "$t" -lt 15 ]; do
      found=0
      for d in /sys/class/net/*; do
        [ "$(basename "$d")" != "lo" ] && [ -d "$d" ] && found=1 && break
      done
      [ "$found" = 1 ] && break
      sleep 1
      t=$((t + 1))
    done

    ip link set lo up
    for d in /sys/class/net/*; do
      name=$(basename "$d")
      if [ "$name" != "lo" ] && [ -d "$d" ]; then
        ip link set "$name" up 2>/dev/null || true
        if [ ! -f /etc/induo/net.json ]; then
          udhcpc -i "$name" -t 2 -T 1 -b -s /etc/udhcpc.script 2>/dev/null || true
        fi
      fi
    done

    if [ -f /etc/induo/net.json ]; then
      jq -r '.interfaces[] | [.mac, .family, .address, (.gateway // ""), (if .dynamic then "1" else "0" end)] | @tsv' /etc/induo/net.json |
      while IFS="$(printf '\t')" read -r mac fam addr gw dyn; do
        dev=""
        for d in /sys/class/net/*; do
          [ "$(cat "$d/address" 2>/dev/null)" = "$mac" ] && dev=$(basename "$d") && break
        done
        [ -n "$dev" ] || dev=eth0
        ip link set "$dev" up 2>/dev/null || true
        [ "$dyn" = "1" ] && udhcpc -i "$dev" -t 2 -T 1 -b -s /etc/udhcpc.script 2>/dev/null || true
        ip_cmd="ip"
        [ "$fam" = "inet6" ] && ip_cmd="ip -6"
        [ -n "$addr" ] && $ip_cmd addr add "$addr" dev "$dev" 2>/dev/null || true
        if [ -n "$gw" ]; then
          $ip_cmd route add "$gw" dev "$dev" 2>/dev/null || true
          $ip_cmd route add default via "$gw" dev "$dev" onlink 2>/dev/null || true
        fi
      done
    fi

    chmod 700 /etc/induo /root /root/.ssh 2>/dev/null || true
    chmod 600 /etc/induo/host_ed25519 /root/.ssh/authorized_keys 2>/dev/null || true

    log "=== INDUO AGENT STARTING (no dropbear, pinned host key) ==="
    exec /bin/induo agent >> /dev/tty0 2>&1
  '';

  env = runCommand "induo-env" { } ''
    mkdir -p $out/bin
    for p in ${pkgsStatic.busybox} ${pkgsStatic.kmod} ${pkgsStatic.jq}; do
      for d in bin sbin; do
        [ -d "$p/$d" ] || continue
        for f in "$p/$d"/*; do
          ln -sf "$f" "$out/bin/$(basename "$f")"
        done
      done
    done
    ln -sf ${induoAgent}/bin/induo $out/bin/induo
    install -m755 ${initScript} $out/init
  '';

  initrd = makeInitrdNG {
    name = "induo-initrd";
    compressor = "cat";
    contents = [
      {
        source = "${env}/init";
        target = "/init";
      }
      {
        source = "${env}/bin";
        target = "/bin";
      }
      {
        source = "${modules}/lib/modules";
        target = "/lib/modules";
      }
      {
        source = modulesFile;
        target = "/etc/induo/modules";
      }
      {
        source = writeText "passwd" "root:x:0:0:root:/root:/bin/sh\n";
        target = "/etc/passwd";
      }
      {
        source = writeText "group" "root:x:0:\n";
        target = "/etc/group";
      }
      {
        source = udhcpcScript;
        target = "/etc/udhcpc.script";
      }
    ];
  };

  grubEarlyCfg = writeText "grub-early.cfg" ''
    insmod all_video
    insmod gzio
    insmod part_gpt
    insmod part_msdos
    insmod fat
    insmod ext2
    insmod xfs
    insmod btrfs
    search --no-floppy --file --set=root /boot/induo/kernel
    if [ -f ($root)/boot/induo/kernel ]; then
      linux ($root)/boot/induo/kernel console=tty0 console=ttyS0,115200 panic=10 net.ifnames=0 random.trust_cpu=on
      initrd ($root)/boot/induo/initrd
    fi
    boot
  '';

  grubFormat = if stdenv.hostPlatform.isAarch64 then "arm64-efi" else "x86_64-efi";

  grubEfi =
    runCommand "induo-grub-efi"
      {
        nativeBuildInputs = [ grub2_efi ];
      }
      ''
        mkdir -p $out
        grub-mkimage \
          -O ${grubFormat} \
          -o $out/grub.efi \
          -c ${grubEarlyCfg} \
          -p "/EFI/induo" \
          normal minicmd serial ls echo test cat reboot halt linux search search_fs_file search_fs_uuid search_label all_video part_msdos part_gpt fat ext2 xfs btrfs gzio zstd configfile relocator font
      '';

  stage = runCommand "induo-stage" { } ''
    mkdir -p $out
    ln -s ${kernel}/${kernel.target} $out/kernel
    ln -s ${initrd}/initrd $out/initrd
    ln -s ${grubEfi}/grub.efi $out/grub.efi
  '';
in
buildGoModule {
  pname = "induo";
  inherit version src vendorHash;

  nativeBuildInputs = [ makeWrapper ];

  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
    "-X github.com/ocfox/induo/internal/cli.DefaultStageDir=${stage}"
    "-X github.com/ocfox/induo/internal/cli.DefaultStateVersion=${lib.trivial.release}"
  ];

  postInstall = ''
    wrapProgram "$out/bin/induo" --prefix PATH : ${lib.makeBinPath [ age ]}
  '';

  passthru = {
    inherit stage induoAgent;
  };

  meta = {
    description = "Modern kexec-free NixOS remote provisioner with embedded SSH agent and streaming zstd disk writer";
    mainProgram = "induo";
  };
}
