#!/bin/sh
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
work=$1
asset=$2
rust=$3
source="$work/herdr"
base=$(python3 "$root/herdr-release.py" base)

git clone --filter=blob:none https://github.com/herdrdev/herdr.git "$source"
git -C "$source" checkout --detach "$base"
python3 "$root/herdr-release.py" apply "$source"
(cd "$source" && CARGO_TARGET_DIR="$work/cargo-target" cargo "+$rust" build --release --locked)
cp "$work/cargo-target/release/herdr" "$asset"
