// Package winresource builds the single data-only AMD64 COFF object used
// when linking the desktop launcher. No resource compiler, timestamps or
// checked-in .syso files are needed. See Microsoft's PE/COFF resource format:
// https://learn.microsoft.com/windows/win32/debug/pe-format#the-rsrc-section
package winresource

import (
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

var le = binary.LittleEndian

func word(b []byte, w int) []byte     { return le.AppendUint16(b, uint16(w)) }
func dword(b []byte, d uint32) []byte { return le.AppendUint32(b, d) }
func align(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}
func utf(s string) []byte {
	b := []byte{}
	for _, w := range utf16.Encode([]rune(s)) {
		b = le.AppendUint16(b, w)
	}
	return word(b, 0)
}

// Version strings count UTF-16 code units; binary values count bytes.
// Every nested VERSIONINFO value or child starts on a DWORD boundary.
func block(key string, kind int, value []byte, children ...[]byte) []byte {
	n := len(value)
	if kind == 1 {
		n /= 2
	}
	b := word(word(word(nil, 0), n), kind)
	b = append(align(append(b, utf(key)...)), value...)
	for _, child := range children {
		b = append(align(b), child...)
	}
	le.PutUint16(b, uint16(len(b)))
	return b
}

func versionInfo(version string) ([]byte, error) {
	version = strings.TrimPrefix(version, "v")
	match := regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:-rc\.([0-9]+))?$`).FindStringSubmatch(version)
	if match == nil {
		return nil, errors.New("invalid Windows version")
	}
	var parts [4]uint32
	for k, s := range match[1:] {
		if s == "" {
			continue
		}
		n, err := strconv.ParseUint(s, 10, 16)
		if err != nil {
			return nil, fmt.Errorf("invalid Windows version component %q: %w", s, err)
		}
		parts[k] = uint32(n)
	}
	hi, lo := parts[0]<<16|parts[1], parts[2]<<16|parts[3]
	var flags uint32
	if match[4] != "" {
		flags = 2
	} // VS_FF_PRERELEASE
	var fixed []byte
	for _, v := range []uint32{0xfeef04bd, 0x10000, hi, lo, hi, lo, 0x3f, flags, 0x40004, 1, 0, 0, 0} {
		fixed = dword(fixed, v)
	}
	var fields [][]byte
	for _, kv := range [][2]string{
		{"FileDescription", "SFA 文件回传与归档"},
		{"FileVersion", version},
		{"InternalName", "SFA"},
		{"OriginalFilename", "SFA.exe"},
		{"ProductName", "Syncthing File Archiver"},
		{"ProductVersion", version},
	} {
		fields = append(fields, block(kv[0], 1, utf(kv[1])))
	}
	strings := block("StringFileInfo", 1, nil, block("080404B0", 1, nil, fields...))
	vars := block("VarFileInfo", 1, nil, block("Translation", 0, word(word(nil, 0x804), 1200)))
	return block("VS_VERSION_INFO", 0, fixed, strings, vars), nil
}

type resourceType struct {
	kind   int
	values [][]byte
}

// Build returns an AMD64 .syso containing a multi-resolution icon group
// plus native version metadata for Explorer and Task Manager.
func Build(version string) ([]byte, error) {
	info, err := versionInfo(version)
	if err != nil {
		return nil, err
	}
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 128, 256}
	group := word(word(word(nil, 0), 1), len(sizes))
	var images [][]byte
	for j, n := range sizes {
		dib := icon(n)
		images = append(images, dib)
		group = append(group, byte(n), byte(n), 0, 0) // 0 denotes 256 pixels
		group = word(word(group, 1), 32)
		group = word(dword(group, uint32(len(dib))), j+1)
	}
	return object([]resourceType{{3, images}, {14, [][]byte{group}}, {16, [][]byte{info}}}), nil
}

func object(types []resourceType) []byte {
	// Resource IDs at each level are sorted. Offsets to directories have
	// the high bit set; data entries use a single ADDR32NB relocation.
	var section []byte
	directory := func(n int) int {
		off := len(section)
		section = append(section, make([]byte, 16+8*n)...)
		le.PutUint16(section[off+14:], uint16(n))
		return off
	}
	entry := func(off, index, id, to int, dir bool) {
		p := off + 16 + index*8
		value := uint32(to)
		if dir {
			value |= 1 << 31
		}
		le.PutUint32(section[p:], uint32(id))
		le.PutUint32(section[p+4:], value)
	}
	root := directory(len(types))
	var payloads [][]byte
	var entries []int
	for j, t := range types {
		ids := directory(len(t.values))
		entry(root, j, t.kind, ids, true)
		for k, data := range t.values {
			lang := directory(1)
			entry(ids, k, k+1, lang, true)
			at := len(section)
			section = append(section, make([]byte, 16)...)
			entry(lang, 0, 0x804, at, false)
			entries = append(entries, at)
			payloads = append(payloads, data)
		}
	}
	var reloc []byte
	for k, data := range payloads {
		p := entries[k]
		le.PutUint32(section[p:], uint32(len(section)))
		le.PutUint32(section[p+4:], uint32(len(data)))
		section = align(append(section, data...))
		reloc = word(dword(dword(reloc, uint32(p)), 0), 3)
	}
	// IMAGE_FILE_HEADER followed by one IMAGE_SECTION_HEADER.
	header := make([]byte, 60)
	le.PutUint16(header, 0x8664)
	le.PutUint16(header[2:], 1)
	le.PutUint32(header[8:], uint32(len(header)+len(section)+len(reloc)))
	le.PutUint32(header[12:], 2) // section symbol + auxiliary record
	copy(header[20:], ".rsrc")
	le.PutUint32(header[36:], uint32(len(section)))
	le.PutUint32(header[40:], uint32(len(header)))
	le.PutUint32(header[44:], uint32(len(header)+len(section)))
	le.PutUint16(header[52:], uint16(len(entries)))
	le.PutUint32(header[56:], 0x40300040) // read only, DWORD aligned, initialized data
	symbol := make([]byte, 36)
	copy(symbol, ".rsrc")
	le.PutUint16(symbol[12:], 1)
	symbol[16], symbol[17] = 3, 1
	le.PutUint32(symbol[18:], uint32(len(section)))
	le.PutUint16(symbol[22:], uint16(len(entries)))
	out := append(append(header, section...), reloc...)
	return dword(append(out, symbol...), 4) // empty COFF string table
}
