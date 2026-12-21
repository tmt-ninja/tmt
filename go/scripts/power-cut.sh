#!/bin/sh
# Proves that what Colab's page store confirmed survives a power cut (#8101).
# It runs the writing test on an ext4 file system whose every write and flush
# Linux's dm-log-writes keeps, then opens the disk as it was at each flush.
# At the end it types until a small ext4 file system is full, and goes on.
# Needs Linux, root through sudo and the module: without them it fails, and it
# never skips.
# Usage: go/scripts/power-cut.sh
set -eu
cd "$(dirname -- "$0")/.."
[ "$(uname -s)" = Linux ] || {
  echo 'power-cut: this needs Linux with dm-log-writes.' >&2
  exit 1
}
retry=$(pwd)/../scripts/retry-command.sh
if ! modinfo dm-log-writes > /dev/null 2>&1; then
  "$retry" 3 5 sudo apt-get update
  "$retry" 3 5 sudo apt-get install -y --no-install-recommends "linux-modules-extra-$(uname -r)"
fi
sudo modprobe loop
sudo modprobe dm-log-writes

work=$(mktemp -d)
device="tmt-power-cut-$$"
data='' log='' made='' mounted='' small=''
release() {
  [ -z "$small" ] || sudo umount "$work/small" || return 1
  small=''
  [ -z "$mounted" ] || sudo umount "$work/mount" || return 1
  mounted=''
  [ -z "$made" ] || sudo dmsetup remove --retry "$device" || return 1
  made=''
  [ -z "$data" ] || sudo losetup -d "$data" || return 1
  data=''
  [ -z "$log" ] || sudo losetup -d "$log" || return 1
  log=''
}
finish() {
  status=$?
  trap - EXIT
  if release; then
    sudo rm -rf "${work:?}"
  else
    echo "power-cut: $work is still in use and stays." >&2
    status=1
  fi
  exit "$status"
}
trap finish EXIT

CGO_ENABLED=0 go test -trimpath -c -tags powercut -o "$work/page.test" ./internal/adapters/colab/page
mkdir "$work/mount" "$work/home" "$work/tmp"
truncate -s 32M "$work/data.img"
truncate -s 2G "$work/log.img"
mkfs.ext4 -q -F -E nodiscard,lazy_itable_init=0,lazy_journal_init=0 "$work/data.img"
cp --sparse=always "$work/data.img" "$work/disk.img"
data=$(sudo losetup --find --show "$work/data.img")
log=$(sudo losetup --find --show "$work/log.img")
sudo dmsetup create "$device" --table "0 $(sudo blockdev --getsz "$data") log-writes $data $log"
made=1
sudo mount "/dev/mapper/$device" "$work/mount"
mounted=1

# The page store is on, and the tests run once instead of with it off as well.
run() {
  sudo env -i PATH="$PATH" HOME="$work/home" TMPDIR="$work/tmp" TMT_TEST_COLAB_PAGE_STORE=1 \
    TMT_POWER_CUT_MOUNT="$work/mount" TMT_POWER_CUT_DEVICE="$device" TMT_POWER_CUT_TEXTS="$work/texts.json" \
    TMT_POWER_CUT_DISK="$work/disk.img" TMT_POWER_CUT_LOG="$work/log.img" \
    TMT_FULL_DISK_MOUNT="$work/small" \
    "$work/page.test" -test.run "^$1\$" -test.timeout "$2" -test.v
}
run TestPowerCutWrites 4m
release
sync
run TestPowerCutReplay 9m > "$work/replay.txt" 2>&1 || {
  grep -v '^=== RUN\|--- PASS' "$work/replay.txt" >&2
  exit 1
}
grep 'power cuts over' "$work/replay.txt"

mkdir "$work/small"
truncate -s 32M "$work/small.img"
mkfs.ext4 -q -F -m 0 "$work/small.img"
sudo mount -o loop "$work/small.img" "$work/small"
small=1
run TestFullDisk 2m
