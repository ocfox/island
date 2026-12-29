{ config, lib, ... }:
let
  ramStage = [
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
  ];

  extra = [
    # Storage controllers & block devices
    "sr_mod"
    "sg"
    "hv_vmbus"
    "hv_balloon"
    "hv_utils"
    "mptspi"
    "uas"
    "dm_mod"
    "fuse"

    # Cloud & physical network interfaces
    "net_failover"
    "failover"

    # Core network protocols, sockets & netfilter
    "af_packet"
    "af_packet_diag"
    "inet_diag"
    "unix_diag"
    "raw_diag"
    "tcp_diag"
    "udp_diag"
    "ip_tunnel"
    "ip6_tunnel"
    "tunnel4"
    "tunnel6"
    "sit"
    "nf_tables"
    "nft_compat"
    "nft_chain_nat"
    "nf_nat"
    "nf_conntrack"
    "nf_conntrack_netlink"
    "nft_fib"
    "nft_fib_inet"
    "nft_fib_ipv4"
    "nft_fib_ipv6"
    "nft_masq"
    "nft_ct"
    "nft_reject"
    "nft_reject_inet"
    "nft_reject_ipv4"
    "nft_reject_ipv6"
    "x_tables"
    "xt_tcpudp"
    "xt_conntrack"
    "xt_addrtype"
    "xt_comment"
    "xt_multiport"
    "xt_nat"
    "xt_MASQUERADE"

    # Input, console & display
    "atkbd"
    "i8042"
    "serio"
    "serio_raw"
    "usbhid"
    "hid"
    "hid_generic"
    "virtio_input"
    "virtio_console"
    "virtio_gpu"
    "hyperv_keyboard"

    # Virtualization bus, hypervisor services & watchdog
    "virtio"
    "virtio_ring"
    "virtio_pci_modern_dev"
    "virtio_pci_legacy_dev"
    "virtio_balloon"
    "virtio_dma_buf"
    "virtio_mmio"
    "vsock"
    "vmw_vsock_virtio_transport_common"
    "vsock_loopback"
    "i2c_i801"
    "lpc_ich"
    "iTCO_wdt"
    "9p"
    "9pnet"
    "9pnet_virtio"
    "virtiofs"

    # Filesystems & compression
    "xfs"
    "zstd"
    "overlay"
    "zram"
  ];
in
{
  options.island = {
    acmeEmail = lib.mkOption {
      type = lib.types.str;
      description = "Default ACME registration email address.";
    };
    domains = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      description = "Canonical DNS domains used across hosts and services.";
    };
    mesh = lib.mkOption {
      type = lib.types.attrs;
      description = "Single source of truth for the Rayfish P2P mesh overlay and self-hosted iroh-relay servers.";
    };
    wireguard.kumoExits = lib.mkOption {
      type = lib.types.listOf lib.types.attrs;
      description = "Ordered list (highest priority first) of IPv4 exit WireGuard tunnels for IPv6-only kumo.";
    };
    cloudKernelModules = {
      ramStage = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        description = "Kernel modules required by the induo RAM stage.";
      };
      extra = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        description = "Additional initrd modules for generic cloud VPS hosts.";
      };
      all = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        readOnly = true;
        default = config.island.cloudKernelModules.ramStage ++ config.island.cloudKernelModules.extra;
        description = "Combined cloud VPS initrd kernel module list.";
      };
    };
  };

  config.island = {
    acmeEmail = "civet@ocfox.me";
    domains = {
      primary = "s4r.in";
      social = "ocfox.me";
      media = "wren.asia";
    };
    mesh = {
      name = "island";
      relays = [
        "https://iroh-moss.s4r.in"
        "https://iroh-reef.s4r.in"
      ];
      # Fill each host's identity-derived Rayfish IPv6 address after `ray create` / `ray join`.
      hosts = {
        gallery = "292:5dba:5f0f:c925:105d:57b:3934:89b1";
        kumo = "250:e584:ffc0:8eb2:325d:7ed5:80f0:8397";
        chest = "242:23cc:795c:5da3:625c:f80e:fd42:578d";
        kiri = "20d:82cf:7edf:4786:2fd9:28b7:20b1:d32e";
        moss = "28d:9693:1099:a5a7:c7a0:7929:9a9d:4f87";
        reef = "2a0:f76:12c6:ab87:b3df:1fb9:ab6a:6bf7";
        wren = "244:e65:5130:8f63:336a:d710:9deb:fcc1";
        mill = "2c4:fa1f:a566:4d4f:25c:a3b:89f9:9896";
      };
    };
    wireguard.kumoExits = [
      {
        name = "reef";
        iface = "wg1";
        port = 51820;
        subnet = "10.99.1.0/24";
        metric = 100;
        server = {
          host = "reef";
          ip = "10.99.1.1";
          endpointV6 = "2406:da18:1a85:4400:bf4:5ee4:68c8:479d";
          publicKey = "qYHkb/maNIiveJCDwUyKO5Ym/DTy0UkeuqsD6i26S1k=";
          secretName = "reef-wg";
        };
        client = {
          host = "kumo";
          ip = "10.99.1.2";
          publicKey = "HdZVI1t1zV8zYwRrKlxs9nOFRP6MZOBB0vARkdo/2hI=";
          secretName = "kumo-wg-reef";
        };
      }
      {
        name = "chest";
        iface = "wg0";
        port = 51820;
        subnet = "10.99.0.0/24";
        metric = 200;
        server = {
          host = "chest";
          ip = "10.99.0.1";
          endpointV6 = "2406:da14:1344:7e00:3e2a:e541:5303:12e1";
          publicKey = "OTfYejJq4WD3pqM9zbvIWMn6JYo1F5V9z5U1UvQmFkw=";
          secretName = "chest-wg";
        };
        client = {
          host = "kumo";
          ip = "10.99.0.2";
          publicKey = "4tfvxSxmkz69IABNAlWhyd80r/KabsdtotA7FTyXtxE=";
          secretName = "kumo-wg";
        };
      }
    ];
    cloudKernelModules = {
      inherit ramStage extra;
    };
  };
}
