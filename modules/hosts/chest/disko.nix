{
  flake.modules.nixos.chest.disko.devices = {
    disk.disk1 = {
      type = "disk";
      device = "/dev/nvme0n1";
      content = {
        type = "gpt";
        partitions = {
          ESP = {
            type = "EF00";
            size = "256M";
            priority = 1;
            content = {
              type = "filesystem";
              format = "vfat";
              mountpoint = "/boot";
              extraArgs = [
                "-n"
                "ESP"
              ];
              mountOptions = [
                "fmask=0077"
                "dmask=0077"
              ];
            };
          };
          MBR = {
            type = "EF02";
            size = "1M";
            priority = 2;
          };
          root = {
            size = "100%";
            content = {
              type = "filesystem";
              format = "ext4";
              mountpoint = "/";
              extraArgs = [
                "-L"
                "nixos"
              ];
            };
          };
        };
      };
    };
  };
}
