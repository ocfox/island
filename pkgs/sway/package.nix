{
  sway,
  sway-unwrapped,
}:

sway.override {
  sway-unwrapped = sway-unwrapped.overrideAttrs (old: {
    patches = (old.patches or [ ]) ++ [
      ./xwayland-ignore-scale.patch
      ./hdr-edid-metadata.patch
    ];
  });
}
