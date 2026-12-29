{ self, ... }:
let
  hasKixKey = builtins.pathExists (self + "/secrets/hosts/mini.pub");
in
{
  hosts.mini = {
    system = "x86_64-linux";
    stateVersion = "26.11";
    useCore = true;
    useKix = hasKixKey;
    module =
      {
        config,
        lib,
        pkgs,
        modulesPath,
        ...
      }:
      {
        imports = [
          (modulesPath + "/installer/cd-dvd/iso-image.nix")
        ]
        ++ (with self.modules.nixos; [
          shell
          rayfish
          sway
          waybar
          foot
          mako
          gtk
          fonts
          helix
          audio
          i18n
          fcitx
          fetch
          concord
        ]);

        # Live ISO should not accept remote deploy pushes.
        services.deploy-target.enable = false;

        image.baseName = lib.mkForce "island-mini";
        isoImage = {
          volumeID = "ISLAND_MINI";
          makeEfiBootable = true;
          makeUsbBootable = true;
          squashfsCompression = "zstd";
        };

        # Allow the same build to boot from either an ISO9660 image or an ext4 LABEL=ISLAND_MINI USB partition.
        fileSystems."/iso".fsType = lib.mkForce "auto";
        fileSystems."/persist" = {
          device = "/dev/mapper/mini-state";
          fsType = "ext4";
          options = [
            "nofail"
            "noatime"
            "x-systemd.requires=systemd-cryptsetup@mini\\x2dstate.service"
            "x-systemd.after=systemd-cryptsetup@mini\\x2dstate.service"
          ];
        };
        fileSystems."/var/lib/kix" = {
          device = "/persist/kix";
          fsType = "none";
          options = [
            "bind"
            "nofail"
            "x-systemd.requires-mounts-for=/persist"
          ];
        };
        fileSystems."/var/lib/rayfish" = {
          device = "/persist/rayfish";
          fsType = "none";
          options = [
            "bind"
            "nofail"
            "x-systemd.requires-mounts-for=/persist"
          ];
        };
        fileSystems."/var/lib/iwd" = {
          device = "/persist/iwd";
          fsType = "none";
          options = [
            "bind"
            "nofail"
            "x-systemd.requires-mounts-for=/persist"
          ];
        };

        environment.etc."crypttab".text = ''
          mini-state PARTLABEL=mini-state none nofail,luks,discard,x-systemd.device-timeout=5s
        '';

        boot = {
          kernelPackages = pkgs.linuxPackages_latest;
          initrd.availableKernelModules = [
            "ext4"
            "usb_storage"
            "uas"
            "xhci_pci"
            "ehci_pci"
            "ohci_pci"
          ];
          kernelModules = [
            "tcp_bbr"
            "sch_fq"
          ];
          kernel.sysctl = {
            "net.core.default_qdisc" = "fq";
            "net.ipv4.tcp_congestion_control" = "bbr";
          };
          supportedFilesystems = lib.mkForce [
            "btrfs"
            "ext4"
            "vfat"
            "ntfs"
            "exfat"
            "xfs"
          ];
        };

        hardware = {
          enableRedistributableFirmware = true;
          bluetooth.enable = true;
        };
        services.pcscd.enable = true;

        networking = {
          dhcpcd.enable = false;
          useNetworkd = true;
          firewall.enable = false;
          wireless.iwd.enable = true;
        };

        systemd.network = {
          enable = true;
          wait-online.enable = false;
          networks."20-any-dhcp" = {
            matchConfig.Name = "en* eth* wl*";
            networkConfig.DHCP = "yes";
            linkConfig.RequiredForOnline = "no";
          };
        };

        services.rayfish.enable = true;

        # Pre-wired TPROXY + conbord + geodata. When secrets/hosts/mini.pub exists,
        # unlocks gallery's concord secret via kix once the LUKS mini-state partition is unlocked.
        services.concord = {
          enable = true;
          secretName = if hasKixKey then "concord" else null;
        };
        systemd.services.concord.unitConfig = lib.mkIf hasKixKey {
          ConditionPathExists = "/var/lib/kix/host.key";
        };
        systemd.services.kix.unitConfig = lib.mkIf hasKixKey {
          ConditionPathExists = "/var/lib/kix/host.key";
        };

        services.greetd.enable = false;
        services.getty.autologinUser = config.my.name;
        programs.fish.shellAliases.usd = "uwsm start default";

        environment.systemPackages = with pkgs; [
          # Packet capture & netfilter
          tcpdump
          wireshark-cli
          termshark
          ethtool
          iproute2
          nftables
          conntrack-tools
          wireguard-tools

          # Probing, DNS, HTTP & bandwidth
          mtr
          nmap
          trippy
          doggo
          whois
          iperf3
          socat
          netcat-openbsd
          websocat
          xh
          openssl
          bandwhich
          iftop
          bmon
          nethogs
          arp-scan
          fping
          impala

          # Proxy & tunneling
          local.concord
          sing-box
          mosh
          sshuttle
          chisel

          # Disk, hardware, crypto & rescue ops
          parted
          gptfdisk
          cryptsetup
          btrfs-progs
          e2fsprogs
          dosfstools
          nvme-cli
          smartmontools
          lsof
          strace
          pciutils
          usbutils
          dmidecode
          btop
          tmux
          jq
          yq-go
          rsync
          rclone
          age
          age-plugin-yubikey
          sops
          local.induo
        ];
      };
  };
}
