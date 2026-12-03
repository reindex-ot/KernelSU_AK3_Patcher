#!/usr/bin/env python3
# -*- coding: utf-8 -*-
# Copyright (c) 2026 reindex-ot
# SPDX-License-Identifier: MIT
"""
KernelSU AnyKernel3 -> boot.img patcher (PC版)

KernelSU公式ドキュメントの手動パッチ手順
  magiskboot unpack boot.img / kernel を Image に差し替え / magiskboot repack
を、magiskboot無し・Python標準ライブラリだけでPC上で行うツール。

対応:
  - Android boot.img ヘッダ v0 / v1 / v2 / v3 / v4
  - AnyKernel3 zip内のカーネル探索 (Image, Image.gz, Image.lz4, Image.gz-dtb,
    zImage, kernel など、ルート優先・サブフォルダも探索)
  - anykernel.sh のプロパティ表示 (kernel.string / supported.versions 等)
  - zip内に dtb ファイルがあれば v2 の dtb セクション / v0-v1 の dt 領域へ反映
  - zip内に ramdisk/ オーバーレイがあれば ramdisk (cpio) へ重ねる
    圧縮形式: raw / gzip / xz / lzma / bzip2 / lz4(frame・legacy・raw block)
  - AVBフッタ検出時は警告して取り除く (カーネル差し替え時点で署名は無効になるため)
  - id (SHA-1) の再計算 (v0-v2)、ページ整列、cmdline / os_version 等の保持

使い方:
  GUI : 引数なしで実行 (ダブルクリック想定)
  CLI : python3 kernelsu_ak3_patcher.py patch boot.img AnyKernel3.zip -o new-boot.img
        python3 kernelsu_ak3_patcher.py info  boot.img
        python3 kernelsu_ak3_patcher.py info  AnyKernel3.zip
"""
import argparse
import bz2
import gzip
import hashlib
import io
import lzma
import os
import struct
import sys
import zipfile

BOOT_MAGIC = b"ANDROID!"
AVB_FOOTER_MAGIC = b"AVBf"
LZ4_FRAME_MAGIC = 0x184D2204
LZ4_LEGACY_MAGIC = 0x184C2102

KERNEL_CANDIDATES = (
    "image", "image.gz", "image.lz4", "image.xz", "image.lzma", "image.bz2",
    "image.gz-dtb", "image.lz4-dtb", "image-dtb",
    "zimage", "zimage-dtb", "kernel", "kernel.gz", "kernel.lz4",
)


# --------------------------------------------------------------------------
# LZ4 (frame / legacy / raw block) - 純Python実装
# --------------------------------------------------------------------------
def lz4_block_decompress(data: bytes, max_size=None) -> bytes:
    out = bytearray()
    i, n = 0, len(data)
    while i < n:
        token = data[i]; i += 1
        lit_len = token >> 4
        if lit_len == 15:
            while True:
                b = data[i]; i += 1; lit_len += b
                if b != 255:
                    break
        out += data[i:i + lit_len]; i += lit_len
        if i >= n:
            break
        offset = data[i] | (data[i + 1] << 8); i += 2
        if offset == 0:
            raise ValueError("LZ4: offset 0")
        match_len = token & 0x0F
        if match_len == 15:
            while True:
                b = data[i]; i += 1; match_len += b
                if b != 255:
                    break
        match_len += 4
        start = len(out) - offset
        if start < 0:
            raise ValueError("LZ4: 不正なoffset")
        for k in range(match_len):
            out.append(out[start + k])
        if max_size and len(out) > max_size:
            raise ValueError("LZ4: 展開サイズ超過")
    return bytes(out)


def lz4_block_compress_literals(data: bytes) -> bytes:
    """マッチを使わずリテラルのみでエンコードする ( valid なLZ4 block )。"""
    out = bytearray()
    lit = len(data)
    if lit < 15:
        out.append(lit << 4)
    else:
        out.append(0xF0)
        rest = lit - 15
        while rest >= 255:
            out.append(255); rest -= 255
        out.append(rest)
    out += data
    return bytes(out)


def _lz4_frame_decompress(data: bytes) -> bytes:
    if len(data) < 7 or struct.unpack_from("<I", data, 0)[0] != LZ4_FRAME_MAGIC:
        raise ValueError("LZ4 frame magic不一致")
    flg = data[4]
    has_content_size = (flg >> 3) & 1
    has_checksum = (flg >> 2) & 1
    has_block_checksum = (flg >> 4) & 1
    pos = 7 + (8 if has_content_size else 0)  # magic(4)+FLG+BD+ [content size] (HCは末尾1byte分をpos計算に含む近似ではなく下で調整)
    # 正確には: magic4, FLG1, BD1, contentSize(0/8), HC1
    pos = 4 + 2 + (8 if has_content_size else 0) + 1
    out = bytearray()
    while pos + 4 <= len(data):
        block_size = struct.unpack_from("<I", data, pos)[0]; pos += 4
        if block_size == 0:
            break
        uncompressed = bool(block_size & 0x80000000)
        block_size &= 0x7FFFFFFF
        block = data[pos:pos + block_size]; pos += block_size
        if has_block_checksum:
            pos += 4
        out += block if uncompressed else lz4_block_decompress(block)
    return bytes(out)


def _lz4_frame_compress(data: bytes) -> bytes:
    # FLG: version=01, block independence=1, content checksumなし, content sizeなし
    flg = 0x40 | 0x20
    bd = 0x70  # max block 64KB指定 (ブロック側はそれ以下に分割)
    header = struct.pack("<IBB", LZ4_FRAME_MAGIC, flg, bd)
    # header checksum: xxhashは使えないため、簡易にFLG/BDから作る代わりに
    # 復号側 (Android側 magiskboot / 本ツールの展開) が検証しない形式として
    # HC byte は (xxhash32(header)>>8)&0xFF が本来必要。純Python xxhash32 を実装して正しく付ける。
    hc = (_xxhash32(header[4:]) >> 8) & 0xFF
    out = bytearray(header + bytes([hc]))
    for i in range(0, len(data), 65536):
        chunk = data[i:i + 65536]
        comp = lz4_block_compress_literals(chunk)
        if len(comp) >= len(chunk):
            out += struct.pack("<I", len(chunk) | 0x80000000) + chunk
        else:
            out += struct.pack("<I", len(comp)) + comp
    out += struct.pack("<I", 0)
    return bytes(out)


def _xxhash32(data: bytes, seed: int = 0) -> int:
    PRIME32_1, PRIME32_2, PRIME32_3, PRIME32_4, PRIME32_5 = 2654435761, 2246822519, 3266489917, 668265263, 374761393
    MASK = 0xFFFFFFFF
    def rol(x, r): return ((x << r) | (x >> (32 - r))) & MASK
    n = len(data); i = 0
    if n >= 16:
        v1 = (seed + PRIME32_1 + PRIME32_2) & MASK
        v2 = (seed + PRIME32_2) & MASK
        v3 = seed & MASK
        v4 = (seed - PRIME32_1) & MASK
        limit = n - 16
        while i <= limit:
            for vname in range(4):
                k = struct.unpack_from("<I", data, i)[0]; i += 4
                if vname == 0: v1 = rol((v1 + k * PRIME32_2) & MASK, 13) * PRIME32_1 & MASK
                elif vname == 1: v2 = rol((v2 + k * PRIME32_2) & MASK, 13) * PRIME32_1 & MASK
                elif vname == 2: v3 = rol((v3 + k * PRIME32_2) & MASK, 13) * PRIME32_1 & MASK
                else: v4 = rol((v4 + k * PRIME32_2) & MASK, 13) * PRIME32_1 & MASK
        h = (rol(v1, 1) + rol(v2, 7) + rol(v3, 12) + rol(v4, 18)) & MASK
    else:
        h = (seed + PRIME32_5) & MASK
    h = (h + n) & MASK
    while i + 4 <= n:
        h = rol((h + struct.unpack_from("<I", data, i)[0] * PRIME32_3) & MASK, 17) * PRIME32_4 & MASK; i += 4
    while i < n:
        h = rol((h + data[i] * PRIME32_5) & MASK, 11) * PRIME32_1 & MASK; i += 1
    h ^= h >> 15; h = h * PRIME32_2 & MASK; h ^= h >> 13; h = h * PRIME32_3 & MASK; h ^= h >> 16
    return h & MASK


def _lz4_legacy_decompress(data: bytes) -> bytes:
    pos = 4
    out = bytearray()
    while pos + 4 <= len(data):
        size = struct.unpack_from("<I", data, pos)[0]; pos += 4
        if size == 0:
            break
        out += lz4_block_decompress(data[pos:pos + size], max_size=8 * 1024 * 1024)
        pos += size
    return bytes(out)


def lz4_decompress(data: bytes) -> bytes:
    magic = struct.unpack_from("<I", data, 0)[0] if len(data) >= 4 else 0
    if magic == LZ4_FRAME_MAGIC:
        return _lz4_frame_decompress(data)
    if magic == LZ4_LEGACY_MAGIC:
        return _lz4_legacy_decompress(data)
    # skippable frame を飛ばす
    if 0x184D2A50 <= magic <= 0x184D2A5F:
        size = struct.unpack_from("<I", data, 4)[0]
        return lz4_decompress(data[8 + size:])
    return lz4_block_decompress(data)


def lz4_compress_frame(data: bytes) -> bytes:
    return _lz4_frame_compress(data)


# --------------------------------------------------------------------------
# 圧縮形式の検出と展開/再圧縮 (ramdisk用)
# --------------------------------------------------------------------------
def detect_compression(data: bytes) -> str:
    if data[:2] == b"\x1f\x8b":
        return "gzip"
    if data[:6] == b"\xfd7zXZ\x00":
        return "xz"
    if data[:3] == b"BZh":
        return "bzip2"
    if len(data) >= 4:
        magic = struct.unpack_from("<I", data, 0)[0]
        if magic in (LZ4_FRAME_MAGIC, LZ4_LEGACY_MAGIC) or 0x184D2A50 <= magic <= 0x184D2A5F:
            return "lz4"
        if data[:4] == b"\x02\x21\x4c\x18":
            return "lz4-legacy"
    if data[:3] == b"\x5d\x00\x00" or (data and data[0] == 0x5D):
        return "lzma"
    if data[:7] == b"0707010" or data[:6] == b"070701":
        return "raw"
    return "raw"


def decompress(data: bytes, fmt: str) -> bytes:
    if fmt == "gzip":
        return gzip.decompress(data)
    if fmt == "xz":
        return lzma.decompress(data, format=lzma.FORMAT_XZ)
    if fmt == "lzma":
        return lzma.decompress(data, format=lzma.FORMAT_ALONE)
    if fmt == "bzip2":
        return bz2.decompress(data)
    if fmt in ("lz4", "lz4-legacy"):
        return lz4_decompress(data)
    return data


def compress(data: bytes, fmt: str) -> bytes:
    if fmt == "gzip":
        return gzip.compress(data, compresslevel=9, mtime=0)
    if fmt == "xz":
        return lzma.compress(data, format=lzma.FORMAT_XZ, preset=6)
    if fmt == "lzma":
        return lzma.compress(data, format=lzma.FORMAT_ALONE, preset=6)
    if fmt == "bzip2":
        return bz2.compress(data, compresslevel=9)
    if fmt in ("lz4", "lz4-legacy"):
        return lz4_compress_frame(data)
    return data


# --------------------------------------------------------------------------
# cpio (newc) の読み書き - ramdiskオーバーレイ用
# --------------------------------------------------------------------------
def cpio_parse(data: bytes):
    files = []  # (name, mode, uid, gid, mtime, body)
    pos = 0
    while pos + 110 <= len(data):
        header = data[pos:pos + 110]
        if header[:6] != b"070701":
            break
        fields = [int(header[6 + i * 8:14 + i * 8], 16) for i in range(13)]
        _, mode, uid, gid, _, mtime, fsize, _, _, _, _, namesize, _ = fields
        pos += 110
        name = data[pos:pos + namesize - 1].decode("utf-8", "surrogateescape")
        pos += namesize
        pos = (pos + 3) & ~3
        body = data[pos:pos + fsize]
        pos += fsize
        pos = (pos + 3) & ~3
        if name == "TRAILER!!!":
            break
        files.append((name, mode, uid, gid, mtime, body))
    return files


def cpio_build(files) -> bytes:
    out = bytearray()
    ino = 1
    def pad():
        while len(out) % 4:
            out.append(0)
    for name, mode, uid, gid, mtime, body in files:
        name_b = name.encode("utf-8", "surrogateescape") + b"\x00"
        is_link = (mode & 0o170000) == 0o120000
        fields = [ino, mode, uid, gid, 2 if not is_link else 1, mtime, len(body),
                  0, 0, 0, 0, len(name_b), 0]
        ino += 1
        out += b"070701" + b"".join(b"%08x" % f for f in fields)
        out += name_b; pad()
        out += body; pad()
    name_b = b"TRAILER!!!\x00"
    fields = [ino, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, len(name_b), 0]
    out += b"070701" + b"".join(b"%08x" % f for f in fields)
    out += name_b; pad()
    while len(out) % 512:
        out.append(0)
    return bytes(out)


def overlay_ramdisk(ramdisk_raw: bytes, overlay: dict) -> bytes:
    """overlay: {パス: (bytes, mode)} をramdisk cpioへ重ね、元の圧縮形式で返す。"""
    if not ramdisk_raw:
        raise ValueError("ramdiskが空のためオーバーレイできません (v3/v4のgeneric ramdisk等)")
    fmt = detect_compression(ramdisk_raw)
    cpio_data = decompress(ramdisk_raw, fmt)
    files = cpio_parse(cpio_data)
    if not files and cpio_data[:6] != b"070701":
        raise ValueError("ramdiskがcpio形式ではありません")
    index = {f[0].lstrip("./"): i for i, f in enumerate(files)}
    for path, (body, mode) in sorted(overlay.items()):
        key = path.lstrip("./")
        if key in index:
            old = files[index[key]]
            files[index[key]] = (old[0], mode or old[1], old[2], old[3], old[4], body)
        else:
            files.append((key, mode or 0o100644, 0, 0, 0, body))
    return compress(cpio_build(files), fmt)


# --------------------------------------------------------------------------
# boot.img の解析と再構築
# --------------------------------------------------------------------------
def align(size: int, page: int) -> int:
    return (size + page - 1) & ~(page - 1) if page else size


class BootImage:
    def __init__(self, data: bytes):
        self.original = data
        self.has_avb_footer = False
        if len(data) < 4096:
            raise ValueError("ファイルが小さすぎます (boot.imgではありません)")
        if data[:8] != BOOT_MAGIC:
            raise ValueError("ANDROID! マジックがありません (boot.imgではありません)")
        # header_version は全バージョン共通でオフセット40。
        # ただしv0では同位置が非公式dt_sizeの場合があるため、v3/v4はheader_sizeでも裏付ける
        v_at_40 = struct.unpack_from("<I", data, 40)[0]
        header_size_at_20 = struct.unpack_from("<I", data, 20)[0]
        if v_at_40 in (3, 4) and header_size_at_20 in (1580, 1584):
            self.header_version = v_at_40
        elif v_at_40 in (0, 1, 2):
            self.header_version = v_at_40
        else:
            self.header_version = 0  # v0 + dt_size とみなす
        if self.header_version not in (0, 1, 2, 3, 4):
            raise ValueError(f"未対応のboot header version: {self.header_version}")
        self._parse()
        self._check_avb_footer()

    def _check_avb_footer(self):
        # AVB footer はファイル末尾64byte
        self.avb_footer = None
        self.avb_blob = b""
        if len(self.original) >= 64 and self.original[-64:-60] == AVB_FOOTER_MAGIC:
            self.has_avb_footer = True
            footer = self.original[-64:]
            self.avb_footer = footer
            self.avb_original_size = struct.unpack_from(">Q", footer, 12)[0]
            vbmeta_off = struct.unpack_from(">Q", footer, 20)[0]
            vbmeta_size = struct.unpack_from(">Q", footer, 28)[0]
            if 0 < vbmeta_off and 0 < vbmeta_size and vbmeta_off + vbmeta_size <= len(self.original) - 64:
                self.avb_blob = self.original[vbmeta_off:vbmeta_off + vbmeta_size]

    def append_avb_footer(self, new_data: bytes) -> bytes:
        # 元のvbmeta blobとフッタを、サイズ情報を更新して付け直す
        if not self.avb_footer:
            return new_data
        footer = bytearray(self.avb_footer)
        struct.pack_into(">Q", footer, 12, len(new_data))
        struct.pack_into(">Q", footer, 20, len(new_data))
        struct.pack_into(">Q", footer, 28, len(self.avb_blob))
        return new_data + self.avb_blob + bytes(footer)

    def _parse(self):
        d = self.original
        if self.header_version <= 2:
            (self.kernel_size, self.kernel_addr, self.ramdisk_size, self.ramdisk_addr,
             self.second_size, self.second_addr, self.tags_addr, self.page_size,
             self.dt_size_or_version, self.os_version) = struct.unpack_from("<10I", d, 8)
            self.name = d[48:64]
            self.cmdline = d[64:576]
            self.id = d[576:608]
            self.extra_cmdline = d[608:1632]
            self.recovery_dtbo_size = 0; self.recovery_dtbo_offset = 0
            self.dtb_size = 0; self.dtb_addr = 0
            if self.header_version >= 1:
                self.recovery_dtbo_size = struct.unpack_from("<I", d, 1632)[0]
                self.recovery_dtbo_offset = struct.unpack_from("<Q", d, 1636)[0]
                self.header_size = struct.unpack_from("<I", d, 1644)[0]
            if self.header_version >= 2:
                self.dtb_size = struct.unpack_from("<I", d, 1648)[0]
                self.dtb_addr = struct.unpack_from("<Q", d, 1652)[0]
            page = self.page_size
            off = page
            self.kernel = d[off:off + self.kernel_size]; off += align(self.kernel_size, page)
            self.ramdisk = d[off:off + self.ramdisk_size]; off += align(self.ramdisk_size, page)
            self.second = d[off:off + self.second_size]; off += align(self.second_size, page)
            self.recovery_dtbo = b""
            if self.header_version >= 1 and self.recovery_dtbo_size:
                self.recovery_dtbo = d[self.recovery_dtbo_offset:self.recovery_dtbo_offset + self.recovery_dtbo_size]
                off = max(off, self.recovery_dtbo_offset + align(self.recovery_dtbo_size, page))
            self.dtb = b""
            if self.header_version >= 2 and self.dtb_size:
                self.dtb = d[off:off + self.dtb_size]; off += align(self.dtb_size, page)
            elif self.header_version == 0 and self.dt_size_or_version:
                # 非公式 v0+dt
                self.dtb = d[off:off + self.dt_size_or_version]
            self.signature = b""
        else:
            self.page_size = 4096
            self.kernel_size, self.ramdisk_size = struct.unpack_from("<2I", d, 8)
            self.os_version = struct.unpack_from("<I", d, 16)[0]
            self.header_size = struct.unpack_from("<I", d, 20)[0]
            self.cmdline = d[44:44 + 1536]
            self.extra_cmdline = b""
            self.name = b"\x00" * 16
            self.kernel_addr = self.ramdisk_addr = self.second_addr = self.tags_addr = 0
            self.second = b""; self.recovery_dtbo = b""; self.dtb = b""
            self.dt_size_or_version = self.header_version
            page = self.page_size
            off = page
            self.kernel = d[off:off + self.kernel_size]; off += align(self.kernel_size, page)
            self.ramdisk = d[off:off + self.ramdisk_size]; off += align(self.ramdisk_size, page)
            self.signature = b""
            if self.header_version == 4:
                sig_size = struct.unpack_from("<I", d, 1580)[0]
                self.signature = d[off:off + sig_size]

    # -- 再構築 ------------------------------------------------------------
    def repack(self, kernel: bytes, ramdisk=None, dtb=None) -> bytes:
        page = self.page_size
        ramdisk = self.ramdisk if ramdisk is None else ramdisk
        out = bytearray()
        if self.header_version <= 2:
            dtb_data = self.dtb if dtb is None else dtb
            if self.header_version < 2 and dtb is not None:
                dt_size_field = len(dtb_data)  # v0+dt / v1は末尾dtとして扱う
            else:
                dt_size_field = self.dt_size_or_version if self.header_version == 0 else self.header_version
            header = bytearray(1660 if self.header_version == 2 else 1648 if self.header_version == 1 else 1632)
            header[0:8] = BOOT_MAGIC
            # recovery_dtbo のオフセットはレイアウト確定後に計算
            kernel_off = page
            ramdisk_off = kernel_off + align(len(kernel), page)
            second_off = ramdisk_off + align(len(ramdisk), page)
            rec_off = second_off + align(len(self.second), page) if self.recovery_dtbo else 0
            struct.pack_into("<10I", header, 8,
                             len(kernel), self.kernel_addr, len(ramdisk), self.ramdisk_addr,
                             len(self.second), self.second_addr, self.tags_addr, page,
                             dt_size_field if self.header_version == 0 else self.header_version,
                             self.os_version)
            header[48:64] = self.name
            header[64:576] = self.cmdline
            header[608:1632] = self.extra_cmdline
            if self.header_version >= 1:
                struct.pack_into("<I", header, 1632, len(self.recovery_dtbo))
                struct.pack_into("<Q", header, 1636, rec_off)
                struct.pack_into("<I", header, 1644, 1648)
            if self.header_version >= 2:
                struct.pack_into("<I", header, 1644, 1660)
                struct.pack_into("<I", header, 1648, len(dtb_data))
                struct.pack_into("<Q", header, 1652, self.dtb_addr)
            # id 再計算 (AOSP mkbootimg方式: SHA-1)
            sha = hashlib.sha1()
            for part in (kernel, ramdisk, self.second):
                sha.update(part); sha.update(struct.pack("<I", len(part)))
            if self.header_version >= 1:
                sha.update(self.recovery_dtbo); sha.update(struct.pack("<I", len(self.recovery_dtbo)))
            if self.header_version >= 2:
                sha.update(dtb_data); sha.update(struct.pack("<I", len(dtb_data)))
            header[576:608] = sha.digest() + b"\x00" * 12
            out += header
            out += b"\x00" * (page - len(header))
            for part in (kernel, ramdisk, self.second):
                out += part; out += b"\x00" * (align(len(part), page) - len(part))
            if self.recovery_dtbo:
                out += self.recovery_dtbo
                out += b"\x00" * (align(len(self.recovery_dtbo), page) - len(self.recovery_dtbo))
            if dtb_data and self.header_version >= 1:
                out += dtb_data; out += b"\x00" * (align(len(dtb_data), page) - len(dtb_data))
            elif dtb_data and self.header_version == 0:
                out += dtb_data; out += b"\x00" * (align(len(dtb_data), page) - len(dtb_data))
        else:
            header = bytearray(self.header_size)
            header[0:8] = BOOT_MAGIC
            struct.pack_into("<I", header, 8, len(kernel))
            struct.pack_into("<I", header, 12, len(ramdisk))
            struct.pack_into("<I", header, 16, self.os_version)
            struct.pack_into("<I", header, 20, self.header_size)
            struct.pack_into("<I", header, 40, self.header_version)
            header[44:44 + 1536] = self.cmdline
            if self.header_version == 4:
                struct.pack_into("<I", header, 1580, len(self.signature))
            out += header
            out += b"\x00" * (page - len(header))
            out += kernel; out += b"\x00" * (align(len(kernel), page) - len(kernel))
            out += ramdisk; out += b"\x00" * (align(len(ramdisk), page) - len(ramdisk))
            if self.header_version == 4 and self.signature:
                out += self.signature
                out += b"\x00" * (align(len(self.signature), page) - len(self.signature))
        return bytes(out)

    def info_lines(self):
        lines = [
            f"header version : v{self.header_version}",
            f"page size      : {self.page_size}",
            f"kernel         : {len(self.kernel):,} bytes",
            f"ramdisk        : {len(self.ramdisk):,} bytes"
            + (f" ({detect_compression(self.ramdisk)})" if self.ramdisk else ""),
        ]
        if self.second:
            lines.append(f"second         : {len(self.second):,} bytes")
        if self.recovery_dtbo:
            lines.append(f"recovery_dtbo  : {len(self.recovery_dtbo):,} bytes")
        if self.dtb:
            lines.append(f"dtb            : {len(self.dtb):,} bytes")
        if self.signature:
            lines.append(f"signature (v4) : {len(self.signature):,} bytes")
        cmd = (self.cmdline + self.extra_cmdline).split(b"\x00")[0].decode("utf-8", "replace")
        lines.append(f"cmdline        : {cmd}")
        osv = self.os_version
        if osv:
            a, b, c = (osv >> 25) & 0x7F, (osv >> 18) & 0x7F, (osv >> 11) & 0x7F
            year, month = 2000 + ((osv >> 4) & 0x7F), osv & 0x0F
            lines.append(f"os version     : {a}.{b}.{c} / patch {year}-{month:02d}")
        if self.has_avb_footer:
            lines.append("AVB footer     : あり")
        return lines


# --------------------------------------------------------------------------
# AnyKernel3 zip の解析
# --------------------------------------------------------------------------
class AnyKernel3:
    def __init__(self, path):
        self.path = path
        self.zf = zipfile.ZipFile(path)
        self.names = self.zf.namelist()
        self.props = {}
        self._parse_anykernel_sh()
        self.kernel_name, self.kernel = self._find_kernel()
        self.dtb_name, self.dtb = self._find_dtb()
        self.overlay = self._find_overlay()
        self.has_dtbo = any(os.path.basename(n).lower() == "dtbo.img" for n in self.names)

    def _parse_anykernel_sh(self):
        for name in self.names:
            if os.path.basename(name).lower() == "anykernel.sh":
                text = self.zf.read(name).decode("utf-8", "replace")
                for line in text.splitlines():
                    line = line.strip().rstrip(";")
                    if "=" in line and not line.startswith("#"):
                        k, v = line.split("=", 1)
                        self.props[k.strip()] = v.strip().strip('"').strip("'")
                break

    def _find_kernel(self):
        best = None
        for name in self.names:
            base = os.path.basename(name).lower()
            if base in KERNEL_CANDIDATES:
                depth = name.count("/")
                score = (depth, KERNEL_CANDIDATES.index(base))
                if best is None or score < best[0]:
                    best = (score, name)
        if best is None:
            raise ValueError("zip内にカーネル (Image / zImage 等) が見つかりません。"
                             "AnyKernel3形式のzipか確認してください")
        name = best[1]
        return name, self.zf.read(name)

    def _find_dtb(self):
        for name in self.names:
            if os.path.basename(name).lower() == "dtb":
                return name, self.zf.read(name)
        return None, None

    def _find_overlay(self):
        overlay = {}
        for name in self.names:
            parts = name.split("/")
            if "ramdisk" in parts[:-1] and not name.endswith("/"):
                idx = parts.index("ramdisk")
                rel = "/".join(parts[idx + 1:])
                if rel and rel not in (".placeholder", "placeholder"):
                    info = self.zf.getinfo(name)
                    mode = (info.external_attr >> 16) or 0o100644
                    overlay[rel] = (self.zf.read(name), mode)
        return overlay

    def info_lines(self):
        lines = []
        if self.props.get("kernel.string"):
            lines.append(f"kernel.string  : {self.props['kernel.string']}")
        vers = [v for k, v in sorted(self.props.items()) if k.startswith("supported.version")]
        if vers:
            lines.append(f"supported vers : {', '.join(vers)}")
        patch = [v for k, v in sorted(self.props.items()) if k.startswith("supported.patchlevel")]
        if patch:
            lines.append(f"patchlevels    : {', '.join(patch)}")
        devices = [v for k, v in sorted(self.props.items()) if k.startswith("device.name")]
        if devices:
            lines.append(f"device names   : {', '.join(devices)} (PCでは照合できません。対象機種か目視確認を)")
        lines.append(f"kernel file    : {self.kernel_name} ({len(self.kernel):,} bytes)")
        if self.dtb_name:
            lines.append(f"dtb file       : {self.dtb_name} ({len(self.dtb):,} bytes)")
        if self.overlay:
            lines.append(f"ramdisk overlay: {len(self.overlay)} files")
        if self.has_dtbo:
            lines.append("dtbo.img       : zip内にありますが boot.img 対象外です (別パーティション)")
        return lines


# --------------------------------------------------------------------------
# パッチ本体
# --------------------------------------------------------------------------
def default_output_path():
    # exe (凍結時) / スクリプトと同じディレクトリの Patched_boot.img
    if getattr(sys, "frozen", False):
        base = os.path.dirname(os.path.abspath(sys.executable))
    else:
        base = os.path.dirname(os.path.abspath(__file__))
    return os.path.join(base, "Patched_boot.img")


def patch_boot(boot_path, ak3_path, out_path, log=print, remove_avb=True):
    with open(boot_path, "rb") as f:
        boot_data = f.read()
    boot = BootImage(boot_data)
    log("== boot.img ==")
    for line in boot.info_lines():
        log("  " + line)
    ak3 = AnyKernel3(ak3_path)
    log("== AnyKernel3 zip ==")
    for line in ak3.info_lines():
        log("  " + line)

    if boot.has_avb_footer and remove_avb:
        log("警告: AVBフッタを取り除きます。vbmeta側で検証を無効化していないと起動しません")

    ramdisk = None
    if ak3.overlay:
        ramdisk = overlay_ramdisk(boot.ramdisk, ak3.overlay)
        log(f"ramdiskオーバーレイ適用: {len(ak3.overlay)}ファイル")

    new_data = boot.repack(kernel=ak3.kernel, ramdisk=ramdisk, dtb=ak3.dtb)
    if boot.has_avb_footer and not remove_avb:
        new_data = boot.append_avb_footer(new_data)
        log("AVBフッターを保持しました (サイズ情報のみ更新。vbmeta内のハッシュは元のbootのままなので検証は通りません)")
    # 検証: 再パースしてカーネルが一致すること
    check = BootImage(new_data)
    if check.kernel != ak3.kernel:
        raise ValueError("検証失敗: 再パースしたカーネルがzipのカーネルと一致しません")
    if check.header_version != boot.header_version:
        raise ValueError("検証失敗: header versionが変わりました")
    with open(out_path, "wb") as f:
        f.write(new_data)
    log(f"完了: {out_path} ({len(new_data):,} bytes, 元 {len(boot_data):,} bytes)")
    log("焼く前に元のboot.imgのバックアップを必ず残してください")
    return out_path


# --------------------------------------------------------------------------
# CLI / GUI
# --------------------------------------------------------------------------
def main_cli(argv):
    parser = argparse.ArgumentParser(description="KernelSU AnyKernel3 zip を boot.img に適用する")
    sub = parser.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("patch", help="パッチを適用する")
    p.add_argument("boot", help="元の boot.img")
    p.add_argument("ak3", help="KernelSU AnyKernel3 zip")
    p.add_argument("-o", "--output", default=None, help="出力先 (既定: 本体と同じ場所の Patched_boot.img)")
    p.add_argument("--keep-avb", action="store_true", help="AVBフッターを保持する (既定は取り除く)")
    i = sub.add_parser("info", help="boot.img / AnyKernel3 zip の中身を表示する")
    i.add_argument("file")
    args = parser.parse_args(argv)

    if args.cmd == "patch":
        out = args.output or default_output_path()
        patch_boot(args.boot, args.ak3, out, remove_avb=not args.keep_avb)
        return 0
    if args.cmd == "info":
        with open(args.file, "rb") as f:
            head = f.read(8)
        if head == BOOT_MAGIC:
            with open(args.file, "rb") as f:
                boot = BootImage(f.read())
            print("\n".join(boot.info_lines()))
        elif zipfile.is_zipfile(args.file):
            ak3 = AnyKernel3(args.file)
            print("\n".join(ak3.info_lines()))
        else:
            print("boot.img でも zip でもありません", file=sys.stderr)
            return 1
        return 0
    return 0


def main_gui():
    import tkinter as tk
    from tkinter import filedialog, messagebox, scrolledtext

    root = tk.Tk()
    root.title("KernelSU AnyKernel3 Patcher")
    root.geometry("640x480")
    vars_ = {"boot": tk.StringVar(), "ak3": tk.StringVar(), "out": tk.StringVar(value=default_output_path())}
    avb_var = tk.BooleanVar(value=True)

    def row(label, var, is_save=False):
        frame = tk.Frame(root); frame.pack(fill="x", padx=10, pady=4)
        tk.Label(frame, text=label, width=16, anchor="w").pack(side="left")
        tk.Entry(frame, textvariable=var).pack(side="left", fill="x", expand=True)
        def pick():
            if is_save:
                path = filedialog.asksaveasfilename(defaultextension=".img",
                                                    filetypes=[("boot image", "*.img"), ("all", "*.*")])
            else:
                path = filedialog.askopenfilename()
            if path:
                var.set(path)
        tk.Button(frame, text="選択", command=pick).pack(side="left", padx=4)

    row("boot.img", vars_["boot"])
    row("AnyKernel3 zip", vars_["ak3"])
    row("出力先", vars_["out"], is_save=True)
    tk.Checkbutton(root, text="AVBフッターを取り除く", variable=avb_var).pack(anchor="w", padx=10)
    log_box = scrolledtext.ScrolledText(root, height=18)
    log_box.pack(fill="both", expand=True, padx=10, pady=6)

    def log(msg):
        log_box.insert("end", str(msg) + "\n"); log_box.see("end"); root.update_idletasks()

    def run():
        boot, ak3, out = vars_["boot"].get(), vars_["ak3"].get(), vars_["out"].get()
        if not boot or not ak3:
            messagebox.showwarning("未選択", "boot.img と AnyKernel3 zip を選んでください")
            return
        if not out:
            out = default_output_path()
            vars_["out"].set(out)
        try:
            patch_boot(boot, ak3, out, log=log, remove_avb=avb_var.get())
            messagebox.showinfo("完了", f"出力しました:\n{out}")
        except Exception as e:
            log(f"エラー: {e}")
            messagebox.showerror("エラー", str(e))

    tk.Button(root, text="パッチ適用", command=run, height=2).pack(pady=6)
    root.mainloop()


if __name__ == "__main__":
    if len(sys.argv) > 1:
        sys.exit(main_cli(sys.argv[1:]))
    main_gui()
