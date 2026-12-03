#!/usr/bin/env python3
# Copyright (c) 2026 reindex-ot
# SPDX-License-Identifier: MIT
"""合成boot.img / AnyKernel3 zipでの検証 (実機イメージは使わない)。"""
import gzip
import os
import struct
import sys
import tempfile
import zipfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import kernelsu_ak3_patcher as k


def align(size, page):
    return (size + page - 1) & ~(page - 1)


def make_ramdisk(fmt="gzip"):
    files = [("init", 0o100750, 0, 0, 0, b"#!/bin/sh\n"),
             ("default.prop", 0o100644, 0, 0, 0, b"ro.test=1\n")]
    return k.compress(k.cpio_build(files), fmt)


def make_boot_v02(version, page=2048):
    kernel = b"OLDKERNEL" * 100
    ramdisk = make_ramdisk()
    second = b"SECOND" * 10 if version == 0 else b""
    dtb = b"\xd0\x0d\xfe\xed" + b"DTB!" * 50 if version == 2 else b""
    rec = b"RECDTBO" * 20 if version >= 1 else b""
    header_size = 1660 if version == 2 else 1648 if version == 1 else 1632
    h = bytearray(header_size)
    h[0:8] = k.BOOT_MAGIC
    rec_off = page + align(len(kernel), page) + align(len(ramdisk), page) + align(len(second), page) if rec else 0
    struct.pack_into("<10I", h, 8, len(kernel), 0x10008000, len(ramdisk), 0x11000000,
                     len(second), 0x10F00000, 0x10000100, page, version, 0x1C130001)
    h[64:576] = b"console=tty0 androidboot.test=1\x00".ljust(512, b"\x00")
    if version >= 1:
        struct.pack_into("<I", h, 1632, len(rec))
        struct.pack_into("<Q", h, 1636, rec_off)
        struct.pack_into("<I", h, 1644, header_size)
    if version == 2:
        struct.pack_into("<I", h, 1648, len(dtb))
        struct.pack_into("<Q", h, 1652, 0x11F00000)
    out = bytearray(h + b"\x00" * (page - header_size))
    for part in (kernel, ramdisk, second):
        out += part + b"\x00" * (align(len(part), page) - len(part))
    if rec:
        out += rec + b"\x00" * (align(len(rec), page) - len(rec))
    if dtb:
        out += dtb + b"\x00" * (align(len(dtb), page) - len(dtb))
    return bytes(out), kernel, ramdisk


def make_boot_v34(version):
    page = 4096
    kernel = b"OLDKERNEL34" * 80
    ramdisk = make_ramdisk()
    header_size = 1584 if version == 4 else 1580
    h = bytearray(header_size)
    h[0:8] = k.BOOT_MAGIC
    struct.pack_into("<I", h, 8, len(kernel))
    struct.pack_into("<I", h, 12, len(ramdisk))
    struct.pack_into("<I", h, 16, 0x1C130001)
    struct.pack_into("<I", h, 20, header_size)
    struct.pack_into("<I", h, 40, version)
    h[44:44 + 1536] = b"androidboot.test=v34\x00".ljust(1536, b"\x00")
    sig = b"V4SIG" * 30 if version == 4 else b""
    if version == 4:
        struct.pack_into("<I", h, 1580, len(sig))
    out = bytearray(h + b"\x00" * (page - header_size))
    out += kernel + b"\x00" * (align(len(kernel), page) - len(kernel))
    out += ramdisk + b"\x00" * (align(len(ramdisk), page) - len(ramdisk))
    if sig:
        out += sig + b"\x00" * (align(len(sig), page) - len(sig))
    return bytes(out), kernel, ramdisk


def make_ak3(path, with_overlay=False, with_dtb=False):
    new_kernel = b"NEW-KERNELSU-KERNEL" * 200
    with zipfile.ZipFile(path, "w") as z:
        z.writestr("anykernel.sh",
                   'kernel.string=KernelSU test\n'
                   'do.devicecheck=1\ndevice.name1=testdevice\n'
                   'supported.versions=12 - 14\nBLOCK=/dev/block/by-name/boot;\n')
        z.writestr("Image", new_kernel)
        z.writestr("tools/magiskboot", b"dummy")
        z.writestr("META-INF/com/google/android/update-binary", b"dummy")
        if with_overlay:
            z.writestr("ramdisk/overlay.d/test.rc", b"on boot\n")
        if with_dtb:
            z.writestr("dtb", b"\xd0\x0d\xfe\xedNEWDTB" * 10)
    return new_kernel


def run_case(name, boot_bytes, tmp, **ak3kw):
    boot_path = os.path.join(tmp, f"boot-{name}.img")
    ak3_path = os.path.join(tmp, f"ak3-{name}.zip")
    out_path = os.path.join(tmp, f"out-{name}.img")
    with open(boot_path, "wb") as f:
        f.write(boot_bytes)
    new_kernel = make_ak3(ak3_path, **ak3kw)
    logs = []
    k.patch_boot(boot_path, ak3_path, out_path, log=logs.append)
    orig = k.BootImage(boot_bytes)
    patched = k.BootImage(open(out_path, "rb").read())
    assert patched.kernel == new_kernel, f"{name}: kernel不一致"
    assert patched.header_version == orig.header_version, f"{name}: version変化"
    assert patched.cmdline == orig.cmdline, f"{name}: cmdline変化"
    assert patched.os_version == orig.os_version, f"{name}: os_version変化"
    if ak3kw.get("with_overlay"):
        files = dict((f[0], f[5]) for f in k.cpio_parse(k.decompress(patched.ramdisk, k.detect_compression(patched.ramdisk))))
        assert files.get("overlay.d/test.rc") == b"on boot\n", f"{name}: overlay未反映 {list(files)}"
        assert files.get("init") == b"#!/bin/sh\n", f"{name}: 既存ramdisk消失"
    else:
        assert patched.ramdisk == orig.ramdisk, f"{name}: ramdisk変化"
    if ak3kw.get("with_dtb"):
        assert patched.dtb.startswith(b"\xd0\x0d\xfe\xedNEWDTB"), f"{name}: dtb未反映"
    print(f"OK: {name} (v{orig.header_version}, {len(boot_bytes)} -> {os.path.getsize(out_path)} bytes)")


def main():
    # LZ4 frame ラウンドトリップ
    sample = (b"hello kernelsu " * 5000)
    assert k.lz4_decompress(k.lz4_compress_frame(sample)) == sample
    print("OK: lz4 frame roundtrip")
    # lz4 ramdisk
    rd = make_ramdisk("lz4")
    assert k.detect_compression(rd) == "lz4"
    assert k.cpio_parse(k.decompress(rd, "lz4"))[0][0] == "init"
    print("OK: lz4 ramdisk")

    with tempfile.TemporaryDirectory() as tmp:
        for ver in (0, 1, 2):
            boot, _, _ = make_boot_v02(ver)
            run_case(f"v{ver}", boot, tmp)
        boot, _, _ = make_boot_v02(2)
        run_case("v2-overlay", boot, tmp, with_overlay=True)
        run_case("v2-dtb", boot, tmp, with_dtb=True)
        for ver in (3, 4):
            boot, _, _ = make_boot_v34(ver)
            run_case(f"v{ver}", boot, tmp)
    # AVBフッタ: 除去 (既定) と保持の両方
    import struct as _st
    boot, _, _ = make_boot_v02(2)
    blob = b"VBMETA-BLOB-TEST"
    footer = bytearray(64)
    footer[0:4] = b"AVBf"
    _st.pack_into(">I", footer, 4, 1)
    _st.pack_into(">Q", footer, 12, len(boot))
    _st.pack_into(">Q", footer, 20, len(boot))
    _st.pack_into(">Q", footer, 28, len(blob))
    with tempfile.TemporaryDirectory() as tmp:
        bp = os.path.join(tmp, "boot.img"); ap = os.path.join(tmp, "ak3.zip")
        open(bp, "wb").write(boot + blob + bytes(footer))
        make_ak3(ap)
        out_r = os.path.join(tmp, "r.img"); out_k = os.path.join(tmp, "k.img")
        k.patch_boot(bp, ap, out_r, log=lambda *a: None)
        assert open(out_r, "rb").read()[-64:-60] != b"AVBf", "AVBが除去されていません"
        k.patch_boot(bp, ap, out_k, log=lambda *a: None, remove_avb=False)
        data = open(out_k, "rb").read()
        assert data[-64:-60] == b"AVBf", "AVBが保持されていません"
        orig = _st.unpack_from(">Q", data, len(data) - 64 + 12)[0]
        assert orig == len(data) - 64 - len(blob), "フッタのサイズ情報が不正です"
        assert data[orig:orig + len(blob)] == blob, "vbmeta blobが保持されていません"
    print("OK: avb remove/keep")
    print("ALL TESTS PASSED")


if __name__ == "__main__":
    main()
