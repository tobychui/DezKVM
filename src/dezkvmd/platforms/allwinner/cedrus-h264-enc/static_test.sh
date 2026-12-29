#!/usr/bin/env bash
#
# static_test.sh
#
# Builds the driver in a temporary directory and checks it WITHOUT loading it.
# Run it on the board, next to the kernel the module is meant for.
#
# Usage:
#   ./static_test.sh [--save FILE]
#
# Options:
#   --save FILE   Keep the tested module as FILE if every check passed
#
set -uo pipefail

SAVE=""
if [[ ${1:-} == --save && -n ${2:-} ]]; then SAVE="$2"
elif [[ $# -gt 0 ]]; then echo "Usage: $0 [--save FILE]" >&2; exit 2; fi

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
KVER="$(uname -r)"
KDIR="${KDIR:-/lib/modules/${KVER}/build}"
FAILED=0

# One compiler per 200 MB of free memory, small boards run out otherwise
JOBS=$(($(awk '/^MemAvailable/ {print $2}' /proc/meminfo) / 204800))
[[ $JOBS -ge 1 ]] || JOBS=1
[[ $JOBS -le $(nproc) ]] || JOBS=$(nproc)

pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*"; FAILED=1; }

[[ -d $KDIR ]] || { echo "Kernel headers not found at ${KDIR}, see README.md" >&2; exit 2; }

TMP="$(mktemp -d /tmp/cedrus-test.XXXXXX)" || exit 2
trap '[[ $TMP == /tmp/cedrus-test.* ]] && rm -rf -- "$TMP"' EXIT
cp "$HERE"/driver/*.[ch] "$HERE"/driver/Makefile "$TMP"/ || exit 2
KO="$TMP/sunxi-cedrus.ko"

# 1. Strict build. modpost also fails on symbols the kernel does not export.
if make -C "$TMP" KDIR="$KDIR" W=1 -j"$JOBS" >"$TMP/build.log" 2>&1 && [[ -f $KO ]]; then
    warnings=$(grep -cE 'warning:|WARNING:' "$TMP/build.log")
    if [[ $warnings -eq 0 ]]; then pass "builds with W=1, no warnings"
    else fail "${warnings} build warnings"; grep -E 'warning:|WARNING:' "$TMP/build.log" | head -20; fi
else
    fail "build"; tail -30 "$TMP/build.log"; exit 1
fi

# 2. Same kernel version string as the driver that ships with this kernel.
STOCK="$(modinfo -n sunxi_cedrus 2>/dev/null)"
want="$(modinfo -F vermagic "${STOCK:-sunxi_cedrus}" 2>/dev/null)"
got="$(modinfo -F vermagic "$KO")"
[[ -n $want && $got == "$want" ]] && pass "vermagic: $got" || fail "vermagic '$got', shipped driver has '$want'"

# 3. Every imported symbol is exported by the installed kernel or by a module
#    this one depends on. Checked against the installed binaries, not the
#    headers. /proc/kallsyms is no use here: it leaves out data symbols.
nm -u "$KO" | awk '{print $2}' | sort -u >"$TMP/imports"
{
    cat "/boot/System.map-${KVER}"
    for dep in $(modinfo -F depends "$KO" | tr ',' ' '); do
        ko="$(modinfo -n "$dep")" && [[ -f $ko ]] && nm "$ko"
    done
} | awk '$NF ~ /^__ksymtab_/ {print substr($NF, 11)}' | sort -u >"$TMP/exports"
missing="$(comm -23 "$TMP/imports" "$TMP/exports")"
[[ -z $missing ]] && pass "all $(wc -l <"$TMP/imports") imported symbols are exported by the installed kernel" \
    || fail "not exported: $(tr '\n' ' ' <<<"$missing")"

# 4. Binds to this board and carries the encoder.
compat="$(tr '\0' '\n' </proc/device-tree/soc/video-codec@1c0e000/compatible 2>/dev/null | head -1)"
if [[ -n $compat && $(modinfo -F alias "$KO" | grep -c "C${compat}\$") -gt 0 ]]; then pass "matches this board's video engine (${compat})"
else fail "no match for this board's video engine '${compat}'"; fi
[[ $(nm "$KO" | grep -c ' T cedrus_enc_device_run$') -eq 1 ]] && pass "encoder is linked in" || fail "encoder missing from the module"

# 5. Buffer arithmetic for every frame size, run in userspace.
extract() { awk -v start="$2" 'index($0, start) == 1 {p=1} p {print} p && /^}/ {exit}' "$HERE/driver/$1"; }
{
    extract cedrus_enc.h 'struct cedrus_enc_h264_buffer {'
    extract cedrus.h 'static inline bool cedrus_dma_usable('
    extract cedrus_enc_h264.c 'static const struct v4l2_frmsize_stepwise cedrus_enc_h264_frmsize'
    extract cedrus_enc_h264.c 'static int cedrus_enc_h264_buffer_setup('
    extract cedrus_enc_h264.c 'static void cedrus_enc_prepare_src_fmt('
    extract cedrus_enc_h264.c 'static u32 cedrus_enc_coded_size('
} >"$TMP/extracted.h"
if gcc -O2 -Wall -Werror -I"$TMP" -o "$TMP/layout_test" "$HERE/tests/layout_test.c" 2>"$TMP/layout.log" \
    && out="$("$TMP/layout_test")"; then pass "buffer layout: ${out}"
else fail "buffer layout"; cat "$TMP/layout.log"; echo "${out:-}"; fi

echo
[[ $FAILED -eq 0 ]] && echo "All static checks passed. The module was not loaded." || echo "Some checks FAILED."
[[ $FAILED -eq 0 && -n $SAVE ]] && { cp "$KO" "$SAVE" || exit 2; }
exit "$FAILED"
