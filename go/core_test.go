// Copyright (c) 2026 reindex-ot
// SPDX-License-Identifier: MIT

package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeRamdiskGo(format string) []byte {
	files := []cpioFile{
		{"init", 0o100750, 0, 0, 0, []byte("#!/bin/sh\n")},
		{"default.prop", 0o100644, 0, 0, 0, []byte("ro.test=1\n")},
	}
	out, err := compress(cpioBuild(files), format)
	if err != nil {
		panic(err)
	}
	return out
}

func makeBootV02(version int) []byte {
	page := 2048
	kernel := bytes.Repeat([]byte("OLDKERNEL"), 100)
	ramdisk := makeRamdiskGo("gzip")
	var second, dtb, rec []byte
	if version == 0 {
		second = bytes.Repeat([]byte("SECOND"), 10)
	}
	if version == 2 {
		dtb = append([]byte{0xd0, 0x0d, 0xfe, 0xed}, bytes.Repeat([]byte("DTB!"), 50)...)
	}
	if version >= 1 {
		rec = bytes.Repeat([]byte("RECDTBO"), 20)
	}
	headerSize := 1632
	if version == 1 {
		headerSize = 1648
	} else if version == 2 {
		headerSize = 1660
	}
	h := make([]byte, headerSize)
	copy(h[0:8], bootMagic)
	recOff := 0
	if len(rec) > 0 {
		recOff = page + align(len(kernel), page) + align(len(ramdisk), page) + align(len(second), page)
	}
	vals := []uint32{uint32(len(kernel)), 0x10008000, uint32(len(ramdisk)), 0x11000000,
		uint32(len(second)), 0x10F00000, 0x10000100, uint32(page), uint32(version), 0x1C130001}
	for i, v := range vals {
		binary.LittleEndian.PutUint32(h[8+i*4:], v)
	}
	copy(h[64:576], []byte("console=tty0 androidboot.test=1\x00"))
	if version >= 1 {
		binary.LittleEndian.PutUint32(h[1632:], uint32(len(rec)))
		binary.LittleEndian.PutUint64(h[1636:], uint64(recOff))
		binary.LittleEndian.PutUint32(h[1644:], uint32(headerSize))
	}
	if version == 2 {
		binary.LittleEndian.PutUint32(h[1648:], uint32(len(dtb)))
		binary.LittleEndian.PutUint64(h[1652:], 0x11F00000)
	}
	var out bytes.Buffer
	out.Write(h)
	out.Write(make([]byte, page-headerSize))
	for _, part := range [][]byte{kernel, ramdisk, second} {
		out.Write(part)
		out.Write(make([]byte, align(len(part), page)-len(part)))
	}
	if len(rec) > 0 {
		out.Write(rec)
		out.Write(make([]byte, align(len(rec), page)-len(rec)))
	}
	if len(dtb) > 0 {
		out.Write(dtb)
		out.Write(make([]byte, align(len(dtb), page)-len(dtb)))
	}
	return out.Bytes()
}

func makeBootV34(version int) []byte {
	page := 4096
	kernel := bytes.Repeat([]byte("OLDKERNEL34"), 80)
	ramdisk := makeRamdiskGo("gzip")
	headerSize := 1580
	if version == 4 {
		headerSize = 1584
	}
	h := make([]byte, headerSize)
	copy(h[0:8], bootMagic)
	binary.LittleEndian.PutUint32(h[8:], uint32(len(kernel)))
	binary.LittleEndian.PutUint32(h[12:], uint32(len(ramdisk)))
	binary.LittleEndian.PutUint32(h[16:], 0x1C130001)
	binary.LittleEndian.PutUint32(h[20:], uint32(headerSize))
	binary.LittleEndian.PutUint32(h[40:], uint32(version))
	copy(h[44:44+1536], []byte("androidboot.test=v34\x00"))
	var sig []byte
	if version == 4 {
		sig = bytes.Repeat([]byte("V4SIG"), 30)
		binary.LittleEndian.PutUint32(h[1580:], uint32(len(sig)))
	}
	var out bytes.Buffer
	out.Write(h)
	out.Write(make([]byte, page-headerSize))
	out.Write(kernel)
	out.Write(make([]byte, align(len(kernel), page)-len(kernel)))
	out.Write(ramdisk)
	out.Write(make([]byte, align(len(ramdisk), page)-len(ramdisk)))
	if len(sig) > 0 {
		out.Write(sig)
		out.Write(make([]byte, align(len(sig), page)-len(sig)))
	}
	return out.Bytes()
}

func makeAK3(t *testing.T, dir string, overlay, dtb bool) (string, []byte) {
	newKernel := bytes.Repeat([]byte("NEW-KERNELSU-KERNEL"), 200)
	p := filepath.Join(dir, "ak3.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("anykernel.sh")
	w.Write([]byte("kernel.string=KernelSU test\ndevice.name1=testdevice\nsupported.versions=12 - 14\n"))
	w, _ = zw.Create("Image")
	w.Write(newKernel)
	if overlay {
		w, _ = zw.Create("ramdisk/overlay.d/test.rc")
		w.Write([]byte("on boot\n"))
	}
	if dtb {
		w, _ = zw.Create("dtb")
		w.Write(append([]byte{0xd0, 0x0d, 0xfe, 0xed}, bytes.Repeat([]byte("NEWDTB"), 10)...))
	}
	zw.Close()
	f.Close()
	return p, newKernel
}

func runCase(t *testing.T, name string, bootBytes []byte, overlay, dtb bool) {
	dir := t.TempDir()
	bootPath := filepath.Join(dir, "boot.img")
	outPath := filepath.Join(dir, "out.img")
	os.WriteFile(bootPath, bootBytes, 0644)
	ak3Path, newKernel := makeAK3(t, dir, overlay, dtb)
	if err := PatchBoot(bootPath, ak3Path, outPath, true, func(string) {}); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	orig, _ := ParseBootImage(bootBytes)
	outData, _ := os.ReadFile(outPath)
	patched, err := ParseBootImage(outData)
	if err != nil {
		t.Fatalf("%s: reparse %v", name, err)
	}
	if !bytes.Equal(patched.Kernel, newKernel) {
		t.Errorf("%s: kernel不一致", name)
	}
	if patched.HeaderVersion != orig.HeaderVersion {
		t.Errorf("%s: version変化", name)
	}
	if !bytes.Equal(patched.Cmdline, orig.Cmdline) {
		t.Errorf("%s: cmdline変化", name)
	}
	if overlay {
		rd, err := decompress(patched.Ramdisk, detectCompression(patched.Ramdisk))
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]string{}
		for _, f := range cpioParse(rd) {
			found[f.Name] = string(f.Body)
		}
		if found["overlay.d/test.rc"] != "on boot\n" {
			t.Errorf("%s: overlay未反映 %v", name, found)
		}
		if found["init"] != "#!/bin/sh\n" {
			t.Errorf("%s: 既存ramdisk消失", name)
		}
	} else if !bytes.Equal(patched.Ramdisk, orig.Ramdisk) {
		t.Errorf("%s: ramdisk変化", name)
	}
	if dtb && !strings.HasPrefix(string(patched.Dtb), "\xd0\x0d\xfe\xedNEWDTB") {
		t.Errorf("%s: dtb未反映", name)
	}
}

func TestPatchAllVersions(t *testing.T) {
	for _, v := range []int{0, 1, 2} {
		runCase(t, "v02", makeBootV02(v), false, false)
	}
	runCase(t, "v2-overlay", makeBootV02(2), true, false)
	runCase(t, "v2-dtb", makeBootV02(2), false, true)
	for _, v := range []int{3, 4} {
		runCase(t, "v34", makeBootV34(v), false, false)
	}
}

func TestLZ4Roundtrip(t *testing.T) {
	sample := bytes.Repeat([]byte("hello kernelsu "), 5000)
	out, err := lz4Decompress(lz4FrameCompress(sample))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, sample) {
		t.Fatal("lz4 roundtrip不一致")
	}
	rd := makeRamdiskGo("lz4")
	if detectCompression(rd) != "lz4" {
		t.Fatal("lz4検出失敗")
	}
}

func TestXZRamdisk(t *testing.T) {
	rd := makeRamdiskGo("xz")
	data, err := decompress(rd, "xz")
	if err != nil {
		t.Fatal(err)
	}
	if files := cpioParse(data); len(files) == 0 || files[0].Name != "init" {
		t.Fatal("xz ramdisk parse失敗")
	}
}

func TestAVBFooterRemoveAndKeep(t *testing.T) {
	boot := makeBootV02(2)
	blob := []byte("VBMETA-BLOB-TEST")
	footer := make([]byte, 64)
	copy(footer[0:4], []byte("AVBf"))
	binary.BigEndian.PutUint32(footer[4:8], 1)
	binary.BigEndian.PutUint64(footer[12:20], uint64(len(boot)))
	binary.BigEndian.PutUint64(footer[20:28], uint64(len(boot)))
	binary.BigEndian.PutUint64(footer[28:36], uint64(len(blob)))
	withAVB := append(append(append([]byte{}, boot...), blob...), footer...)

	parsed, err := ParseBootImage(withAVB)
	if err != nil || !parsed.HasAVBFooter {
		t.Fatalf("AVB検出失敗: %v", err)
	}
	dir := t.TempDir()
	bootPath := filepath.Join(dir, "boot.img")
	os.WriteFile(bootPath, withAVB, 0644)
	ak3Path, _ := makeAK3(t, dir, false, false)

	// 取り除く (既定)
	outRemove := filepath.Join(dir, "remove.img")
	if err := PatchBoot(bootPath, ak3Path, outRemove, true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(outRemove)
	if bytes.Contains(data, []byte("AVBf")) && bytes.Equal(data[len(data)-64:len(data)-60], []byte("AVBf")) {
		t.Error("AVBフッタが残っています (remove)")
	}
	// 保持する
	outKeep := filepath.Join(dir, "keep.img")
	if err := PatchBoot(bootPath, ak3Path, outKeep, false, func(string) {}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(outKeep)
	if !bytes.Equal(data[len(data)-64:len(data)-60], []byte("AVBf")) {
		t.Fatal("AVBフッタが保持されていません")
	}
	f := data[len(data)-64:]
	origSize := binary.BigEndian.Uint64(f[12:20])
	vbOff := binary.BigEndian.Uint64(f[20:28])
	vbSize := binary.BigEndian.Uint64(f[28:36])
	if int(origSize) != len(data)-64-len(blob) || int(vbOff) != int(origSize) || int(vbSize) != len(blob) {
		t.Errorf("フッタのサイズ情報が不正: orig=%d off=%d size=%d", origSize, vbOff, vbSize)
	}
	if !bytes.Equal(data[vbOff:vbOff+vbSize], blob) {
		t.Error("vbmeta blobが保持されていません")
	}
	if p, err := ParseBootImage(data); err != nil || len(p.Kernel) == 0 {
		t.Errorf("保持後の再パース失敗: %v", err)
	}
}
