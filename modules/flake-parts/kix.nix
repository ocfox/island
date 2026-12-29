{ inputs, ... }:
{
  imports = [ inputs.kix.flakeModules.default ];
  flake.kix.identity = "/home/ib/.config/age/kix-identity.txt";
}
