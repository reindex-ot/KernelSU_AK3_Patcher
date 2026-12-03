// Copyright (c) 2026 reindex-ot
// SPDX-License-Identifier: MIT

package main

// KernelSU AnyKernel3 -> boot.img patcher core (Go port, stdlib + ulikunitz/xz only)
// Python版 kernelsu_ak3_patcher.py と同じ仕様。

import (
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	bzip2w "github.com/dsnet/compress/bzip2"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

var bootMagic = []byte("ANDROID!")

const (
	lz4FrameMagic  = 0x184D2204
	lz4LegacyMagic = 0x184C2102
)

func align(size, page int) int {
	if page == 0 {
		return size
	}
	return (size + page - 1) &^ (page - 1)
}

// ---------------- LZ4 ----------------

func lz4BlockDecompress(data []byte) ([]byte, error) {
	var out []byte
	i := 0
	for i < len(data) {
		token := data[i]
		i++
		litLen := int(token >> 4)
		if litLen == 15 {
			for {
				if i >= len(data) {
					return nil, fmt.Errorf("LZ4: 不正な形式")
				}
				b := data[i]
				i++
				litLen += int(b)
				if b != 255 {
					break
				}
			}
		}
		if i+litLen > len(data) {
			return nil, fmt.Errorf("LZ4: リテラル超過")
		}
		out = append(out, data[i:i+litLen]...)
		i += litLen
		if i >= len(data) {
			break
		}
		offset := int(data[i]) | int(data[i+1])<<8
		i += 2
		if offset == 0 {
			return nil, fmt.Errorf("LZ4: offset 0")
		}
		matchLen := int(token & 0x0F)
		if matchLen == 15 {
			for {
				b := data[i]
				i++
				matchLen += int(b)
				if b != 255 {
					break
				}
			}
		}
		matchLen += 4
		start := len(out) - offset
		if start < 0 {
			return nil, fmt.Errorf("LZ4: 不正なoffset")
		}
		for k := 0; k < matchLen; k++ {
			out = append(out, out[start+k])
		}
	}
	return out, nil
}

func lz4BlockCompressLiterals(data []byte) []byte {
	var out []byte
	lit := len(data)
	if lit < 15 {
		out = append(out, byte(lit<<4))
	} else {
		out = append(out, 0xF0)
		rest := lit - 15
		for rest >= 255 {
			out = append(out, 255)
			rest -= 255
		}
		out = append(out, byte(rest))
	}
	return append(out, data...)
}

func xxhash32(data []byte, seed uint32) uint32 {
	const p1, p2, p3, p4, p5 = 2654435761, 2246822519, 3266489917, 668265263, 374761393
	rol := func(x uint32, r uint) uint32 { return x<<r | x>>(32-r) }
	n := len(data)
	i := 0
	var h uint32
	if n >= 16 {
		v1 := seed + p1 + p2
		v2 := seed + p2
		v3 := seed
		v4 := seed - p1
		for i+16 <= n {
			v1 = rol(v1+binary.LittleEndian.Uint32(data[i:])*p2, 13) * p1
			v2 = rol(v2+binary.LittleEndian.Uint32(data[i+4:])*p2, 13) * p1
			v3 = rol(v3+binary.LittleEndian.Uint32(data[i+8:])*p2, 13) * p1
			v4 = rol(v4+binary.LittleEndian.Uint32(data[i+12:])*p2, 13) * p1
			i += 16
		}
		h = rol(v1, 1) + rol(v2, 7) + rol(v3, 12) + rol(v4, 18)
	} else {
		h = seed + p5
	}
	h += uint32(n)
	for i+4 <= n {
		h = rol(h+binary.LittleEndian.Uint32(data[i:])*p3, 17) * p4
		i += 4
	}
	for i < n {
		h = rol(h+uint32(data[i])*p5, 11) * p1
		i++
	}
	h ^= h >> 15
	h *= p2
	h ^= h >> 13
	h *= p3
	h ^= h >> 16
	return h
}

func lz4FrameDecompress(data []byte) ([]byte, error) {
	flg := data[4]
	hasContentSize := (flg>>3)&1 == 1
	hasBlockChecksum := (flg>>4)&1 == 1
	pos := 4 + 2
	if hasContentSize {
		pos += 8
	}
	pos++ // HC
	var out []byte
	for pos+4 <= len(data) {
		bs := binary.LittleEndian.Uint32(data[pos:])
		pos += 4
		if bs == 0 {
			break
		}
		uncomp := bs&0x80000000 != 0
		size := int(bs & 0x7FFFFFFF)
		if pos+size > len(data) {
			return nil, fmt.Errorf("LZ4 frame: ブロック超過")
		}
		block := data[pos : pos+size]
		pos += size
		if hasBlockChecksum {
			pos += 4
		}
		if uncomp {
			out = append(out, block...)
		} else {
			d, err := lz4BlockDecompress(block)
			if err != nil {
				return nil, err
			}
			out = append(out, d...)
		}
	}
	return out, nil
}

func lz4FrameCompress(data []byte) []byte {
	var hdr [6]byte
	binary.LittleEndian.PutUint32(hdr[0:], lz4FrameMagic)
	hdr[4] = 0x40 | 0x20 // version=01, block independence
	hdr[5] = 0x70
	hc := byte((xxhash32(hdr[4:], 0) >> 8) & 0xFF)
	out := append([]byte{}, hdr[:]...)
	out = append(out, hc)
	for i := 0; i < len(data); i += 65536 {
		end := i + 65536
		if end > len(data) {
			end = len(data)
		}
		chunk := data[i:end]
		comp := lz4BlockCompressLiterals(chunk)
		var sz [4]byte
		if len(comp) >= len(chunk) {
			binary.LittleEndian.PutUint32(sz[:], uint32(len(chunk))|0x80000000)
			out = append(out, sz[:]...)
			out = append(out, chunk...)
		} else {
			binary.LittleEndian.PutUint32(sz[:], uint32(len(comp)))
			out = append(out, sz[:]...)
			out = append(out, comp...)
		}
	}
	var end [4]byte
	return append(out, end[:]...)
}

func lz4Decompress(data []byte) ([]byte, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("LZ4: データ不足")
	}
	magic := binary.LittleEndian.Uint32(data)
	switch {
	case magic == lz4FrameMagic:
		return lz4FrameDecompress(data)
	case magic == lz4LegacyMagic:
		var out []byte
		pos := 4
		for pos+4 <= len(data) {
			size := int(binary.LittleEndian.Uint32(data[pos:]))
			pos += 4
			if size == 0 {
				break
			}
			d, err := lz4BlockDecompress(data[pos : pos+size])
			if err != nil {
				return nil, err
			}
			out = append(out, d...)
			pos += size
		}
		return out, nil
	case magic >= 0x184D2A50 && magic <= 0x184D2A5F:
		size := int(binary.LittleEndian.Uint32(data[4:]))
		return lz4Decompress(data[8+size:])
	default:
		return lz4BlockDecompress(data)
	}
}

// ---------------- compression ----------------

func detectCompression(data []byte) string {
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		return "gzip"
	}
	if len(data) >= 6 && bytes.Equal(data[:6], []byte("\xfd7zXZ\x00")) {
		return "xz"
	}
	if len(data) >= 3 && bytes.Equal(data[:3], []byte("BZh")) {
		return "bzip2"
	}
	if len(data) >= 4 {
		magic := binary.LittleEndian.Uint32(data)
		if magic == lz4FrameMagic || magic == lz4LegacyMagic || (magic >= 0x184D2A50 && magic <= 0x184D2A5F) {
			return "lz4"
		}
	}
	if len(data) >= 1 && data[0] == 0x5D {
		return "lzma"
	}
	return "raw"
}

func decompress(data []byte, format string) ([]byte, error) {
	switch format {
	case "gzip":
		r, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(r)
	case "xz":
		r, err := xz.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(r)
	case "lzma":
		r, err := lzma.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(r)
	case "bzip2":
		return io.ReadAll(bzip2.NewReader(bytes.NewReader(data)))
	case "lz4":
		return lz4Decompress(data)
	default:
		return data, nil
	}
}

func compress(data []byte, format string) ([]byte, error) {
	var buf bytes.Buffer
	switch format {
	case "gzip":
		w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		w.Write(data)
		w.Close()
		return buf.Bytes(), nil
	case "xz":
		w, err := xz.NewWriter(&buf)
		if err != nil {
			return nil, err
		}
		w.Write(data)
		w.Close()
		return buf.Bytes(), nil
	case "lzma":
		w, err := lzma.NewWriter(&buf)
		if err != nil {
			return nil, err
		}
		w.Write(data)
		w.Close()
		return buf.Bytes(), nil
	case "bzip2":
		bw, err := bzip2w.NewWriter(&buf, &bzip2w.WriterConfig{Level: 9})
		if err != nil {
			return nil, err
		}
		bw.Write(data)
		bw.Close()
		return buf.Bytes(), nil
	case "lz4":
		return lz4FrameCompress(data), nil
	default:
		return data, nil
	}
}

// ---------------- cpio (newc) ----------------

type cpioFile struct {
	Name string
	Mode uint32
	UID  uint32
	GID  uint32
	Time uint32
	Body []byte
}

func cpioParse(data []byte) []cpioFile {
	var files []cpioFile
	pos := 0
	for pos+110 <= len(data) {
		hdr := data[pos : pos+110]
		if string(hdr[:6]) != "070701" {
			break
		}
		f := make([]uint32, 13)
		for i := 0; i < 13; i++ {
			v, err := strconv.ParseUint(string(hdr[6+i*8:14+i*8]), 16, 32)
			if err != nil {
				return files
			}
			f[i] = uint32(v)
		}
		mode, uid, gid, mtime, fsize, namesize := f[1], f[2], f[3], f[5], f[6], f[11]
		pos += 110
		if pos+int(namesize) > len(data) {
			break
		}
		name := string(data[pos : pos+int(namesize)-1])
		pos += int(namesize)
		pos = (pos + 3) &^ 3
		if pos+int(fsize) > len(data) {
			break
		}
		body := append([]byte{}, data[pos:pos+int(fsize)]...)
		pos += int(fsize)
		pos = (pos + 3) &^ 3
		if name == "TRAILER!!!" {
			break
		}
		files = append(files, cpioFile{name, mode, uid, gid, mtime, body})
	}
	return files
}

func cpioBuild(files []cpioFile) []byte {
	var out bytes.Buffer
	ino := uint32(1)
	pad := func() {
		for out.Len()%4 != 0 {
			out.WriteByte(0)
		}
	}
	writeEntry := func(name string, mode, uid, gid, nlink, mtime uint32, body []byte) {
		nameB := append([]byte(name), 0)
		fields := []uint32{ino, mode, uid, gid, nlink, mtime, uint32(len(body)), 0, 0, 0, 0, uint32(len(nameB)), 0}
		ino++
		out.WriteString("070701")
		for _, v := range fields {
			fmt.Fprintf(&out, "%08x", v)
		}
		out.Write(nameB)
		pad()
		out.Write(body)
		pad()
	}
	for _, f := range files {
		nlink := uint32(2)
		if f.Mode&0o170000 == 0o120000 {
			nlink = 1
		}
		writeEntry(f.Name, f.Mode, f.UID, f.GID, nlink, f.Time, f.Body)
	}
	nameB := []byte("TRAILER!!!\x00")
	out.WriteString("070701")
	for _, v := range []uint32{ino, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, uint32(len(nameB)), 0} {
		fmt.Fprintf(&out, "%08x", v)
	}
	out.Write(nameB)
	pad()
	for out.Len()%512 != 0 {
		out.WriteByte(0)
	}
	return out.Bytes()
}

func overlayRamdisk(ramdiskRaw []byte, overlay map[string]overlayFile) ([]byte, error) {
	if len(ramdiskRaw) == 0 {
		return nil, fmt.Errorf("%s", T("err_ramdisk_empty"))
	}
	format := detectCompression(ramdiskRaw)
	cpioData, err := decompress(ramdiskRaw, format)
	if err != nil {
		return nil, err
	}
	files := cpioParse(cpioData)
	index := map[string]int{}
	for i, f := range files {
		index[strings.TrimLeft(f.Name, "./")] = i
	}
	keys := make([]string, 0, len(overlay))
	for k := range overlay {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		ov := overlay[key]
		k := strings.TrimLeft(key, "./")
		if idx, ok := index[k]; ok {
			old := files[idx]
			mode := ov.Mode
			if mode == 0 {
				mode = old.Mode
			}
			files[idx] = cpioFile{old.Name, mode, old.UID, old.GID, old.Time, ov.Body}
		} else {
			mode := ov.Mode
			if mode == 0 {
				mode = 0o100644
			}
			files = append(files, cpioFile{k, mode, 0, 0, 0, ov.Body})
		}
	}
	return compress(cpioBuild(files), format)
}

// ---------------- boot.img ----------------

type BootImage struct {
	HeaderVersion int
	PageSize      int
	Kernel        []byte
	Ramdisk       []byte
	Second        []byte
	RecoveryDtbo  []byte
	Dtb           []byte
	Signature     []byte
	Cmdline       []byte
	ExtraCmdline  []byte
	Name          []byte
	OSVersion     uint32
	HeaderSize    int
	kernelAddr    uint32
	ramdiskAddr   uint32
	secondAddr    uint32
	tagsAddr      uint32
	dtbAddr       uint64
	dtSizeV0      uint32
	HasAVBFooter  bool
	avbFooter     []byte // 元の64byteフッタ
	avbBlob       []byte // vbmeta blob (フッタ手前のデータ)
}

func u32(d []byte, off int) uint32 { return binary.LittleEndian.Uint32(d[off:]) }
func u64(d []byte, off int) uint64 { return binary.LittleEndian.Uint64(d[off:]) }

func ParseBootImage(d []byte) (*BootImage, error) {
	if len(d) < 4096 {
		return nil, fmt.Errorf("%s", T("err_too_small"))
	}
	if !bytes.Equal(d[:8], bootMagic) {
		return nil, fmt.Errorf("%s", T("err_not_boot"))
	}
	b := &BootImage{}
	v40 := u32(d, 40)
	hs20 := u32(d, 20)
	if (v40 == 3 || v40 == 4) && (hs20 == 1580 || hs20 == 1584) {
		b.HeaderVersion = int(v40)
	} else if v40 <= 2 {
		b.HeaderVersion = int(v40)
	} else {
		b.HeaderVersion = 0
	}
	if len(d) >= 64 && bytes.Equal(d[len(d)-64:len(d)-60], []byte("AVBf")) {
		b.HasAVBFooter = true
		footer := d[len(d)-64:]
		b.avbFooter = append([]byte{}, footer...)
		vbmetaOff := int(binary.BigEndian.Uint64(footer[20:28]))
		vbmetaSize := int(binary.BigEndian.Uint64(footer[28:36]))
		if vbmetaOff > 0 && vbmetaSize > 0 && vbmetaOff+vbmetaSize <= len(d)-64 {
			b.avbBlob = append([]byte{}, d[vbmetaOff:vbmetaOff+vbmetaSize]...)
		}
	}
	if b.HeaderVersion <= 2 {
		kernelSize := int(u32(d, 8))
		b.kernelAddr = u32(d, 12)
		ramdiskSize := int(u32(d, 16))
		b.ramdiskAddr = u32(d, 20)
		secondSize := int(u32(d, 24))
		b.secondAddr = u32(d, 28)
		b.tagsAddr = u32(d, 32)
		b.PageSize = int(u32(d, 36))
		b.dtSizeV0 = u32(d, 40)
		b.OSVersion = u32(d, 44)
		b.Name = append([]byte{}, d[48:64]...)
		b.Cmdline = append([]byte{}, d[64:576]...)
		b.ExtraCmdline = append([]byte{}, d[608:1632]...)
		var recSize int
		var recOff uint64
		if b.HeaderVersion >= 1 {
			recSize = int(u32(d, 1632))
			recOff = u64(d, 1636)
			b.HeaderSize = int(u32(d, 1644))
		}
		if b.HeaderVersion >= 2 {
			b.dtbAddr = u64(d, 1652)
		}
		page := b.PageSize
		off := page
		get := func(size int) []byte {
			if off+size > len(d) {
				return nil
			}
			return append([]byte{}, d[off:off+size]...)
		}
		b.Kernel = get(kernelSize)
		off += align(kernelSize, page)
		b.Ramdisk = get(ramdiskSize)
		off += align(ramdiskSize, page)
		b.Second = get(secondSize)
		off += align(secondSize, page)
		if b.HeaderVersion >= 1 && recSize > 0 {
			if int(recOff)+recSize <= len(d) {
				b.RecoveryDtbo = append([]byte{}, d[recOff:int(recOff)+recSize]...)
			}
			if int(recOff)+align(recSize, page) > off {
				off = int(recOff) + align(recSize, page)
			}
		}
		if b.HeaderVersion >= 2 {
			dtbSize := int(u32(d, 1648))
			b.Dtb = get(dtbSize)
		} else if b.HeaderVersion == 0 && b.dtSizeV0 > 0 && b.dtSizeV0 < uint32(len(d)) {
			b.Dtb = get(int(b.dtSizeV0))
		}
	} else {
		b.PageSize = 4096
		kernelSize := int(u32(d, 8))
		ramdiskSize := int(u32(d, 12))
		b.OSVersion = u32(d, 16)
		b.HeaderSize = int(u32(d, 20))
		b.Cmdline = append([]byte{}, d[44:44+1536]...)
		b.ExtraCmdline = []byte{}
		b.Name = make([]byte, 16)
		page := b.PageSize
		off := page
		b.Kernel = append([]byte{}, d[off:off+kernelSize]...)
		off += align(kernelSize, page)
		b.Ramdisk = append([]byte{}, d[off:off+ramdiskSize]...)
		off += align(ramdiskSize, page)
		if b.HeaderVersion == 4 {
			sigSize := int(u32(d, 1580))
			if off+sigSize <= len(d) {
				b.Signature = append([]byte{}, d[off:off+sigSize]...)
			}
		}
	}
	return b, nil
}

func (b *BootImage) Repack(kernel, ramdisk, dtb []byte) []byte {
	if ramdisk == nil {
		ramdisk = b.Ramdisk
	}
	page := b.PageSize
	var out bytes.Buffer
	if b.HeaderVersion <= 2 {
		dtbData := b.Dtb
		if dtb != nil {
			dtbData = dtb
		}
		headerSize := 1632
		if b.HeaderVersion == 1 {
			headerSize = 1648
		} else if b.HeaderVersion == 2 {
			headerSize = 1660
		}
		header := make([]byte, headerSize)
		copy(header[0:8], bootMagic)
		recOff := 0
		if len(b.RecoveryDtbo) > 0 {
			recOff = page + align(len(kernel), page) + align(len(ramdisk), page) + align(len(b.Second), page)
		}
		dtField := uint32(b.HeaderVersion)
		if b.HeaderVersion == 0 {
			if dtb != nil {
				dtField = uint32(len(dtbData))
			} else {
				dtField = b.dtSizeV0
			}
		}
		vals := []uint32{uint32(len(kernel)), b.kernelAddr, uint32(len(ramdisk)), b.ramdiskAddr,
			uint32(len(b.Second)), b.secondAddr, b.tagsAddr, uint32(page), dtField, b.OSVersion}
		for i, v := range vals {
			binary.LittleEndian.PutUint32(header[8+i*4:], v)
		}
		copy(header[48:64], b.Name)
		copy(header[64:576], b.Cmdline)
		copy(header[608:1632], b.ExtraCmdline)
		if b.HeaderVersion >= 1 {
			binary.LittleEndian.PutUint32(header[1632:], uint32(len(b.RecoveryDtbo)))
			binary.LittleEndian.PutUint64(header[1636:], uint64(recOff))
			binary.LittleEndian.PutUint32(header[1644:], uint32(headerSize))
		}
		if b.HeaderVersion >= 2 {
			binary.LittleEndian.PutUint32(header[1648:], uint32(len(dtbData)))
			binary.LittleEndian.PutUint64(header[1652:], b.dtbAddr)
		}
		sha := sha1.New()
		for _, part := range [][]byte{kernel, ramdisk, b.Second} {
			sha.Write(part)
			var sz [4]byte
			binary.LittleEndian.PutUint32(sz[:], uint32(len(part)))
			sha.Write(sz[:])
		}
		if b.HeaderVersion >= 1 {
			sha.Write(b.RecoveryDtbo)
			var sz [4]byte
			binary.LittleEndian.PutUint32(sz[:], uint32(len(b.RecoveryDtbo)))
			sha.Write(sz[:])
		}
		if b.HeaderVersion >= 2 {
			sha.Write(dtbData)
			var sz [4]byte
			binary.LittleEndian.PutUint32(sz[:], uint32(len(dtbData)))
			sha.Write(sz[:])
		}
		copy(header[576:608], sha.Sum(nil))
		out.Write(header)
		out.Write(make([]byte, page-len(header)))
		for _, part := range [][]byte{kernel, ramdisk, b.Second} {
			out.Write(part)
			out.Write(make([]byte, align(len(part), page)-len(part)))
		}
		if len(b.RecoveryDtbo) > 0 {
			out.Write(b.RecoveryDtbo)
			out.Write(make([]byte, align(len(b.RecoveryDtbo), page)-len(b.RecoveryDtbo)))
		}
		if len(dtbData) > 0 && b.HeaderVersion >= 1 {
			out.Write(dtbData)
			out.Write(make([]byte, align(len(dtbData), page)-len(dtbData)))
		} else if len(dtbData) > 0 && b.HeaderVersion == 0 {
			out.Write(dtbData)
			out.Write(make([]byte, align(len(dtbData), page)-len(dtbData)))
		}
	} else {
		header := make([]byte, b.HeaderSize)
		copy(header[0:8], bootMagic)
		binary.LittleEndian.PutUint32(header[8:], uint32(len(kernel)))
		binary.LittleEndian.PutUint32(header[12:], uint32(len(ramdisk)))
		binary.LittleEndian.PutUint32(header[16:], b.OSVersion)
		binary.LittleEndian.PutUint32(header[20:], uint32(b.HeaderSize))
		binary.LittleEndian.PutUint32(header[40:], uint32(b.HeaderVersion))
		copy(header[44:44+1536], b.Cmdline)
		if b.HeaderVersion == 4 {
			binary.LittleEndian.PutUint32(header[1580:], uint32(len(b.Signature)))
		}
		out.Write(header)
		out.Write(make([]byte, page-len(header)))
		out.Write(kernel)
		out.Write(make([]byte, align(len(kernel), page)-len(kernel)))
		out.Write(ramdisk)
		out.Write(make([]byte, align(len(ramdisk), page)-len(ramdisk)))
		if b.HeaderVersion == 4 && len(b.Signature) > 0 {
			out.Write(b.Signature)
			out.Write(make([]byte, align(len(b.Signature), page)-len(b.Signature)))
		}
	}
	return out.Bytes()
}

// appendAVBFooter は元のvbmeta blobとフッタを、サイズ情報を更新して付け直す。
// vbmeta内のハッシュは元のbootに対するものなので検証は通らない点は変わらない。
func (b *BootImage) appendAVBFooter(newData []byte) []byte {
	if len(b.avbFooter) != 64 {
		return newData
	}
	footer := append([]byte{}, b.avbFooter...)
	binary.BigEndian.PutUint64(footer[12:20], uint64(len(newData)))
	binary.BigEndian.PutUint64(footer[20:28], uint64(len(newData)))
	binary.BigEndian.PutUint64(footer[28:36], uint64(len(b.avbBlob)))
	out := append([]byte{}, newData...)
	out = append(out, b.avbBlob...)
	out = append(out, footer...)
	return out
}

func (b *BootImage) InfoLines() []string {
	lines := []string{
		fmt.Sprintf("header version : v%d", b.HeaderVersion),
		fmt.Sprintf("page size      : %d", b.PageSize),
		fmt.Sprintf("kernel         : %d bytes", len(b.Kernel)),
	}
	rd := fmt.Sprintf("ramdisk        : %d bytes", len(b.Ramdisk))
	if len(b.Ramdisk) > 0 {
		rd += " (" + detectCompression(b.Ramdisk) + ")"
	}
	lines = append(lines, rd)
	if len(b.Second) > 0 {
		lines = append(lines, fmt.Sprintf("second         : %d bytes", len(b.Second)))
	}
	if len(b.RecoveryDtbo) > 0 {
		lines = append(lines, fmt.Sprintf("recovery_dtbo  : %d bytes", len(b.RecoveryDtbo)))
	}
	if len(b.Dtb) > 0 {
		lines = append(lines, fmt.Sprintf("dtb            : %d bytes", len(b.Dtb)))
	}
	if len(b.Signature) > 0 {
		lines = append(lines, fmt.Sprintf("signature (v4) : %d bytes", len(b.Signature)))
	}
	cmd := string(bytes.SplitN(append(append([]byte{}, b.Cmdline...), b.ExtraCmdline...), []byte{0}, 2)[0])
	lines = append(lines, "cmdline        : "+cmd)
	if b.OSVersion != 0 {
		osv := b.OSVersion
		lines = append(lines, fmt.Sprintf("os version     : %d.%d.%d / "+T("patch_level_word")+" %d-%02d",
			(osv>>25)&0x7F, (osv>>18)&0x7F, (osv>>11)&0x7F, 2000+((osv>>4)&0x7F), osv&0x0F))
	}
	if b.HasAVBFooter {
		lines = append(lines, "AVB footer     : "+T("avb_footer_note"))
	}
	return lines
}

// ---------------- AnyKernel3 zip ----------------

var kernelCandidates = []string{
	"image", "image.gz", "image.lz4", "image.xz", "image.lzma", "image.bz2",
	"image.gz-dtb", "image.lz4-dtb", "image-dtb",
	"zimage", "zimage-dtb", "kernel", "kernel.gz", "kernel.lz4",
}

type overlayFile struct {
	Body []byte
	Mode uint32
}

type AnyKernel3 struct {
	Props       map[string]string
	KernelName  string
	Kernel      []byte
	DtbName     string
	Dtb         []byte
	Overlay     map[string]overlayFile
	HasDtbo     bool
}

func OpenAnyKernel3(zipPath string) (*AnyKernel3, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	a := &AnyKernel3{Props: map[string]string{}, Overlay: map[string]overlayFile{}}
	readFile := func(f *zip.File) []byte {
		rc, err := f.Open()
		if err != nil {
			return nil
		}
		defer rc.Close()
		data, _ := io.ReadAll(rc)
		return data
	}
	bestScore := -1
	var bestName string
	var bestData []byte
	for _, f := range zr.File {
		base := strings.ToLower(path.Base(f.Name))
		if base == "anykernel.sh" {
			for _, line := range strings.Split(string(readFile(f)), "\n") {
				line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ";"))
				if strings.HasPrefix(line, "#") {
					continue
				}
				if idx := strings.Index(line, "="); idx > 0 {
					k := strings.TrimSpace(line[:idx])
					v := strings.Trim(strings.TrimSpace(line[idx+1:]), "\"'")
					a.Props[k] = v
				}
			}
		}
		if base == "dtbo.img" {
			a.HasDtbo = true
		}
		if base == "dtb" && a.Dtb == nil {
			a.DtbName = f.Name
			a.Dtb = readFile(f)
		}
		for ci, cand := range kernelCandidates {
			if base == cand {
				score := strings.Count(f.Name, "/")*100 + ci
				if bestScore < 0 || score < bestScore {
					bestScore = score
					bestName = f.Name
					bestData = readFile(f)
				}
			}
		}
		parts := strings.Split(f.Name, "/")
		for i, p := range parts {
			if p == "ramdisk" && i < len(parts)-1 {
				rel := strings.Join(parts[i+1:], "/")
				if rel != "" && rel != ".placeholder" && rel != "placeholder" && !strings.HasSuffix(f.Name, "/") {
					mode := uint32(f.ExternalAttrs >> 16)
					a.Overlay[rel] = overlayFile{readFile(f), mode}
				}
				break
			}
		}
	}
	if bestData == nil {
		return nil, fmt.Errorf("%s", T("err_no_kernel"))
	}
	a.KernelName = bestName
	a.Kernel = bestData
	return a, nil
}

func (a *AnyKernel3) InfoLines() []string {
	var lines []string
	if v := a.Props["kernel.string"]; v != "" {
		lines = append(lines, "kernel.string  : "+v)
	}
	var vers, patchLv, devices []string
	for k, v := range a.Props {
		if strings.HasPrefix(k, "supported.version") {
			vers = append(vers, v)
		}
		if strings.HasPrefix(k, "supported.patchlevel") {
			patchLv = append(patchLv, v)
		}
		if strings.HasPrefix(k, "device.name") {
			devices = append(devices, v)
		}
	}
	sort.Strings(vers)
	sort.Strings(patchLv)
	sort.Strings(devices)
	if len(vers) > 0 {
		lines = append(lines, "supported vers : "+strings.Join(vers, ", "))
	}
	if len(patchLv) > 0 {
		lines = append(lines, "patchlevels    : "+strings.Join(patchLv, ", "))
	}
	if len(devices) > 0 {
		lines = append(lines, "device names   : "+strings.Join(devices, ", ")+T("device_note"))
	}
	lines = append(lines, fmt.Sprintf("kernel file    : %s (%d bytes)", a.KernelName, len(a.Kernel)))
	if a.DtbName != "" {
		lines = append(lines, fmt.Sprintf("dtb file       : %s (%d bytes)", a.DtbName, len(a.Dtb)))
	}
	if len(a.Overlay) > 0 {
		lines = append(lines, fmt.Sprintf("ramdisk overlay: %d files", len(a.Overlay)))
	}
	if a.HasDtbo {
		lines = append(lines, "dtbo.img       : "+T("dtbo_note"))
	}
	return lines
}

// ---------------- patch ----------------

// DefaultOutputPath は exe と同じディレクトリの Patched_boot.img を返す。
func DefaultOutputPath() string {
	exe, err := os.Executable()
	if err == nil && exe != "" {
		if abs, err := filepath.Abs(exe); err == nil {
			return filepath.Join(filepath.Dir(abs), "Patched_boot.img")
		}
	}
	return "Patched_boot.img"
}

func PatchBoot(bootPath, ak3Path, outPath string, removeAVB bool, log func(string)) error {
	bootData, err := os.ReadFile(bootPath)
	if err != nil {
		return err
	}
	boot, err := ParseBootImage(bootData)
	if err != nil {
		return err
	}
	log("== boot.img ==")
	for _, l := range boot.InfoLines() {
		log("  " + l)
	}
	ak3, err := OpenAnyKernel3(ak3Path)
	if err != nil {
		return err
	}
	log("== AnyKernel3 zip ==")
	for _, l := range ak3.InfoLines() {
		log("  " + l)
	}
	if boot.HasAVBFooter && removeAVB {
		log(T("avb_warning"))
	}
	var ramdisk []byte
	if len(ak3.Overlay) > 0 {
		ramdisk, err = overlayRamdisk(boot.Ramdisk, ak3.Overlay)
		if err != nil {
			return err
		}
		log(fmt.Sprintf(T("overlay_applied"), len(ak3.Overlay)))
	}
	newData := boot.Repack(ak3.Kernel, ramdisk, ak3.Dtb)
	if boot.HasAVBFooter && !removeAVB {
		newData = boot.appendAVBFooter(newData)
		log(T("avb_kept_log"))
	}
	check, err := ParseBootImage(newData)
	if err != nil {
		return fmt.Errorf(T("err_verify"), err)
	}
	if !bytes.Equal(check.Kernel, ak3.Kernel) {
		return fmt.Errorf("%s", T("err_kernel_mismatch"))
	}
	if check.HeaderVersion != boot.HeaderVersion {
		return fmt.Errorf("%s", T("err_version_changed"))
	}
	if err := os.WriteFile(outPath, newData, 0644); err != nil {
		return err
	}
	log(fmt.Sprintf(T("done_log"), outPath, len(newData), len(bootData)))
	log(T("backup_warning"))
	return nil
}
