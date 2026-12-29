#!/usr/bin/env bash
#
# prepare_kernel.sh
#
# Makes a directory to build kernel modules in, for an Armbian kernel whose
# headers package is no longer in the repository. install_driver.sh runs it on
# the H3 when the headers are not installed.
#
# It takes the build system from the kernel.org source of the same version, and
# the headers from the running kernel itself (CONFIG_IKHEADERS). Those include
# Armbian's patches, so the module fits the kernel exactly. Nothing outside of
# the directory is changed.
#
# Needs about 150 MB of download, 100 MB of space and 3 minutes.
#
# Usage:
#   sudo ./prepare_kernel.sh DIRECTORY
#
set -euo pipefail

[[ $# -eq 1 && $1 == /* ]] || { sed -n '2,/^set -euo/p' "$0" | sed -e '/^set -euo/d' -e 's/^# \{0,1\}//'; exit 2; }

DIR=$1
KVER="$(uname -r)"
VERSION="${KVER%%-*}"
NAME="linux-${VERSION}"
URL="https://cdn.kernel.org/pub/linux/kernel/v${VERSION%%.*}.x"
MODULES="/lib/modules/${KVER}/kernel"
READY="${DIR}/.prepared-${KVER}"
KHEADERS=/sys/kernel/kheaders.tar.xz

die() { echo "prepare_kernel.sh: $*" >&2; exit 1; }

if [[ -e $READY ]]; then exit 0; fi
[[ $EUID -eq 0 ]] || die "run this script as root"
[[ -f /boot/config-$KVER && -f /boot/System.map-$KVER ]] || die "/boot has no config and System.map of ${KVER}"
# Only ever replace a directory that this script made
if [[ -d $DIR && -n $(ls -A "$DIR") ]]; then
    [[ -f $DIR/.prepare_kernel ]] || die "${DIR} is not empty"
    rm -rf -- "$DIR"
fi
mkdir -p "$DIR"
: >"$DIR/.prepare_kernel"
[[ $(df --output=avail -k "$DIR" | tail -1) -gt 307200 ]] || die "less than 300 MB free in ${DIR}"

TMP="$(mktemp -d)"
UNLOAD=0
cleanup() {
    rm -rf -- "$TMP"
    if [[ $UNLOAD -eq 1 ]]; then rmmod kheaders 2>/dev/null || true; fi
}
trap cleanup EXIT

echo "Downloading the source of Linux ${VERSION}"
want="$(curl -fsS --retry 3 "$URL/sha256sums.asc" | awk -v f="${NAME}.tar.xz" '$2 == f {print $1}')"
[[ $want =~ ^[0-9a-f]{64}$ ]] || die "kernel.org has no checksum for ${NAME}.tar.xz"
# Unpacked while downloading, and only what a module build needs. Nothing of it
# runs before the checksum is right.
mkfifo "$TMP/pipe"
sha256sum <"$TMP/pipe" >"$TMP/sum" &
curl -fsS "$URL/${NAME}.tar.xz" | tee "$TMP/pipe" | xz -dc |
    tar -x -C "$DIR" --no-same-owner --strip-components=1 --wildcards --wildcards-match-slash \
        "$NAME/Makefile" "$NAME/Kbuild" "$NAME/Kconfig" '*/Kconfig*' \
        "$NAME/scripts/*" "$NAME/include/*" "$NAME/tools/include/*" "$NAME/kernel/*" \
        "$NAME/arch/arm/Makefile" "$NAME/arch/arm/include/*" \
        "$NAME/arch/arm/tools/*" "$NAME/arch/arm/kernel/*"
wait $!
[[ $(cut -d' ' -f1 "$TMP/sum") == "$want" ]] || die "the checksum of ${NAME}.tar.xz is wrong"

echo "Preparing the build"
cd "$DIR"
# These two are only for building a kernel, and need more packages and sources
sed -i 's/^prepare: tools\/bpf\/resolve_btfids$/# &/' Makefile
sed -i '/SECURITY_SELINUX/s/^/# /' scripts/Makefile
cp "/boot/config-$KVER" .config
make ARCH=arm LOCALVERSION= olddefconfig >"$TMP/log" 2>&1 &&
    make -j2 ARCH=arm LOCALVERSION= modules_prepare >"$TMP/log" 2>&1 ||
    { tail -20 "$TMP/log" >&2; die "could not prepare the kernel source"; }

# The headers of the running kernel, over the ones from kernel.org
if [[ ! -e $KHEADERS ]]; then
    modprobe kheaders || die "this kernel does not include its headers"
    UNLOAD=1
fi
tar -xJf "$KHEADERS" --no-same-owner -C "$DIR"
grep -qF "\"${KVER}\"" include/generated/utsrelease.h || die "the headers are not those of ${KVER}"

# What the kernel and the media modules export, so that the build can tell when
# something is missing. This kernel has no symbol versions, hence the zeros.
{
    awk '$3 ~ /^__ksymtab_/ {print substr($3, 11) "\tvmlinux"}' "/boot/System.map-$KVER"
    find "$MODULES/drivers/media/"{v4l2-core,common/videobuf2,mc} -name '*.ko' | while read -r ko; do
        name="${ko#"$MODULES"/}"
        nm "$ko" | awk -v m="${name%.ko}" '$3 ~ /^__ksymtab_/ {print substr($3, 11) "\t" m}'
    done
} | sort -u | awk -F'\t' '{printf "0x00000000\t%s\t%s\tEXPORT_SYMBOL_GPL\t\n", $1, $2}' >Module.symvers

: >"$READY"
echo "Ready: ${DIR}"
