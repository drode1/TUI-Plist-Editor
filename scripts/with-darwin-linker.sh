#!/bin/sh
# Run a Cargo command with Rust's Mach-O linker on Linux. No Xcode or Apple SDK.
set -eu
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
archive="$work/stub-sdks.tar.zst"
curl --disable --proto '=https' --proto-redir '=https' -fsSL \
  https://github.com/apple-cross-toolchain/apple-sdk-gen/releases/download/0.0.5/stub-sdks-27.0.tar.zst -o "$archive"
printf '%s  %s\n' ab3cbd0d1c1f4435b3d69e1c70a2154ede8f1cc1c36a3570e8332a248c72c673 "$archive" | sha256sum -c -
root=Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX.sdk
tar --zstd -xf "$archive" -C "$work" --strip-components=7 --wildcards \
  "$root/SDKSettings.json" "$root/usr/lib/*.tbd" "$root/System/Library/Frameworks/*.tbd"
export SDKROOT="$work/MacOSX.sdk"

# apple-sdk-gen 0.0.5 omits these two CoreFoundation ABI exports used by OpenTUI's clipboard.
cf="$SDKROOT/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation.tbd"
awk '{print} /^exports:/ {print "  - targets: [ arm64-macos ]\n    symbols: [ ___CFConstantStringClassReference ]\n    objc-eh-types: [ NSException ]"}' "$cf" > "$work/CoreFoundation.tbd"
mv "$work/CoreFoundation.tbd" "$cf"

rustlib=$(rustc --print target-libdir)
export CARGO_TARGET_AARCH64_APPLE_DARWIN_LINKER="${rustlib%/lib}/bin/rust-lld"
export CARGO_TARGET_AARCH64_APPLE_DARWIN_RUSTFLAGS='-C linker-flavor=ld64.lld'
"$@"
