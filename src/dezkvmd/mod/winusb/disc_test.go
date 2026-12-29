package winusb

// Makes small images like those of Windows, and reads the drives that come out.

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

/* ---- An image ---- */

type disc struct {
	files   map[string][]byte
	order   []string // of the content, the rest follows by name
	folders []string // empty ones
	small   int      // files up to this size are stored without a sector
	split   int64    // largest extent
	far     int      // sectors between the lists and the first file
	first   []byte   // the first sector
}

const testPartition = 300

func (d disc) build() []byte {
	sectors := map[int64][]byte{}
	next := int64(1) // block in the partition
	take := func(size int64) int64 {
		at := next
		next += (size + sectorSize - 1) / sectorSize
		return at
	}
	put := func(block int64, b []byte) {
		for i := int64(0); len(b) > 0; i++ {
			n := min(len(b), sectorSize)
			sectors[block+i] = b[:n]
			b = b[n:]
		}
	}
	tag := func(b []byte, id uint16) []byte {
		le.PutUint16(b, id)
		b[4] = 0
		sum := byte(0)
		for _, c := range b[:16] {
			sum += c
		}
		b[4] = sum
		return b
	}
	name := func(s string) []byte {
		units := utf16.Encode([]rune(s))
		wide := false
		for _, u := range units {
			wide = wide || u > 255
		}
		b := []byte{8}
		if wide {
			b[0] = 16
		}
		for _, u := range units {
			if wide {
				b = append(b, byte(u>>8))
			}
			b = append(b, byte(u))
		}
		return b
	}

	// All folders
	inside := map[string][]string{"": nil}
	var addFolder func(p string)
	addFolder = func(p string) {
		if _, known := inside[p]; known {
			return
		}
		inside[p] = nil
		above := p[:max(0, strings.LastIndexByte(p, '/'))]
		addFolder(above)
		inside[above] = append(inside[above], p)
	}
	for _, p := range d.folders {
		addFolder(p)
	}
	for p := range d.files {
		above := p[:max(0, strings.LastIndexByte(p, '/'))]
		addFolder(above)
		inside[above] = append(inside[above], p)
	}
	all := []string{""}
	for p, list := range inside {
		sort.Strings(list)
		all = append(all, list...)
		_ = p
	}
	sort.Strings(all)
	icb := map[string]int64{}
	for _, p := range all {
		icb[p] = take(1)
	}

	entry := func(p string, folder bool, size int64, list []byte, kind uint16) {
		b := make([]byte, sectorSize)
		b[27] = 5
		if folder {
			b[27] = 4
		}
		le.PutUint16(b[34:], kind)
		le.PutUint64(b[56:], uint64(size))
		copy(b[84:], []byte{0, 0, 0xE8, 7, 4, 5, 6, 7, 8}) // 2024-04-05 06:07:08
		le.PutUint32(b[168:], 8)                           // attributes that nobody needs
		le.PutUint32(b[172:], uint32(len(list)))
		copy(b[184:], list)
		put(icb[p], tag(b, tagFile))
	}
	extents := func(at, size int64) (list []byte) {
		step := d.split
		if step == 0 {
			step = 1 << 29
		}
		for ; size > 0; size -= step {
			list = le.AppendUint32(list, uint32(min(size, step)))
			list = le.AppendUint32(list, uint32(at))
			at += step / sectorSize
		}
		return list
	}
	for _, p := range all {
		list, folder := inside[p]
		if !folder {
			continue
		}
		b := []byte{}
		add := func(id string, target string, flags byte) {
			n := []byte{}
			if id != "" {
				n = name(id)
			}
			f := make([]byte, (38+len(n)+3)&^3)
			f[18], f[19] = flags, byte(len(n))
			le.PutUint32(f[20:], sectorSize)
			le.PutUint32(f[24:], uint32(icb[target]))
			copy(f[38:], n)
			b = append(b, tag(f, tagName)...)
		}
		add("", p[:max(0, strings.LastIndexByte(p, '/'))], 8|2)
		add("deleted.txt", p, 4)
		for _, c := range list {
			_, isFolder := inside[c]
			flags := byte(0)
			if isFolder {
				flags = 2
			}
			add(c[strings.LastIndexByte(c, '/')+1:], c, flags)
		}
		at := take(int64(len(b)))
		put(at, b)
		entry(p, true, int64(len(b)), extents(at, int64(len(b))), 0)
	}
	fileSet := make([]byte, sectorSize)
	le.PutUint32(fileSet[400:], sectorSize)
	le.PutUint32(fileSet[404:], uint32(icb[""]))
	put(0, tag(fileSet, tagFileSet))

	next += int64(d.far)
	order := append([]string{}, d.order...)
	rest := []string{}
	for p := range d.files {
		if !strings.Contains("\n"+strings.Join(d.order, "\n")+"\n", "\n"+p+"\n") {
			rest = append(rest, p)
		}
	}
	sort.Strings(rest)
	have := map[[20]byte]int64{} // the same content only once
	for _, p := range append(order, rest...) {
		data := d.files[p]
		if len(data) <= d.small {
			entry(p, false, int64(len(data)), data, 3)
			continue
		}
		sum := sha1.Sum(data)
		at, known := have[sum]
		if !known {
			at = take(int64(len(data)))
			put(at, data)
			have[sum] = at
		}
		entry(p, false, int64(len(data)), extents(at, int64(len(data))), 0)
	}

	image := make([]byte, (testPartition+next+20)*sectorSize)
	copy(image, d.first)
	for block, b := range sectors {
		copy(image[(testPartition+block)*sectorSize:], b)
	}
	partition := make([]byte, sectorSize)
	le.PutUint32(partition[188:], testPartition)
	copy(image[32*sectorSize:], tag(partition, tagPartition))
	volume := make([]byte, sectorSize)
	label := name("CCCOMA_X64FRE_EN-US_DV9")
	copy(volume[84:], label)
	volume[84+127] = byte(len(label))
	le.PutUint32(volume[212:], sectorSize)
	le.PutUint32(volume[268:], 1)
	volume[440], volume[441] = 1, 6
	copy(image[33*sectorSize:], tag(volume, tagVolume))
	copy(image[34*sectorSize:], tag(make([]byte, sectorSize), tagEnd))
	anchor := make([]byte, sectorSize)
	le.PutUint32(anchor[16:], 16*sectorSize)
	le.PutUint32(anchor[20:], 32)
	copy(image[256*sectorSize:], tag(anchor, tagAnchor))
	return image
}

var random = rand.New(rand.NewPCG(1, 2))

func noise(size int) []byte {
	b := make([]byte, 0, size+8)
	for len(b) < size {
		b = le.AppendUint64(b, random.Uint64())
	}
	return b[:size]
}

// windowsFiles is a small Windows.
func windowsFiles() map[string][]byte {
	f := map[string][]byte{
		"bootmgr": noise(400_000), "bootmgr.efi": noise(5000), "autorun.inf": []byte("[AutoRun]"),
		"efi/boot/bootx64.efi": noise(100_000), "efi/microsoft/boot/bcd": noise(16384), "boot/bcd": noise(16384),
		"sources/boot.wim": noise(3_000_000), "sources/empty.ini": {},
		"sources/Ein langer Name mit Überlänge 日本語.txt": []byte("ü"),
		"support/.hidden": []byte("x"), "support/a+b.c.txt": []byte("y"), "support/README": []byte("z"),
	}
	for i := range 700 {
		f[fmt.Sprintf("sources/api-ms-win-core-%d.dll", i)] = noise(10 + i%3000)
	}
	f["efi/microsoft/boot/fonts/same.ttf"] = noise(50_000)
	f["boot/fonts/same.ttf"] = f["efi/microsoft/boot/fonts/same.ttf"]
	f["boot/fonts/again.ttf"] = f["efi/microsoft/boot/fonts/same.ttf"]
	return f
}

/* ---- A WIM ---- */

// testWIM makes one with lists of files between and behind the files.
func testWIM(sizes []int, flags byte) []byte {
	w := make([]byte, wimHeader)
	copy(w, "MSWIM\x00\x00\x00")
	le.PutUint32(w[8:], wimHeader)
	le.PutUint32(w[12:], 0x10d00)
	le.PutUint32(w[16:], 0x40002)
	le.PutUint32(w[20:], 32768)
	copy(w[24:], "0123456789abcdef")
	le.PutUint16(w[40:], 1)
	le.PutUint16(w[42:], 1)
	le.PutUint32(w[44:], 3)
	var entries [][]byte
	add := func(size int, flags byte) {
		data := noise(size)
		b := make([]byte, wimEntry)
		resource{size: int64(size), at: int64(len(w)), unpacked: int64(size) * 2, flags: flags}.put(b)
		le.PutUint16(b[24:], 1)
		le.PutUint32(b[26:], 7)
		sum := sha1.Sum(data)
		copy(b[30:], sum[:])
		entries = append(entries, b)
		w = append(w, data...)
	}
	for i, size := range sizes {
		add(size, flags)
		if i%(len(sizes)/3+1) == 0 {
			add(9000+i, wimMetadata|wimPacked)
			w = append(w, noise(777)...) // a gap that nobody uses
		}
	}
	slices.Reverse(entries) // the table need not have the order of the files
	table := slices.Concat(entries...)
	xml := []byte("\xFF\xFE<\x00W\x00I\x00M\x00>\x00")
	resource{size: int64(len(table)), at: int64(len(w)), unpacked: int64(len(table)), flags: wimMetadata}.put(w[48:])
	w = append(w, table...)
	resource{size: int64(len(xml)), at: int64(len(w)), unpacked: int64(len(xml)), flags: wimMetadata}.put(w[72:])
	resource{size: 20, at: 5, unpacked: 1}.put(w[124:]) // checksums
	return append(w, xml...)
}

// wimContent returns the hashes of what is in a WIM, and checks each of them.
func wimContent(t *testing.T, name string, w []byte, part, parts int) (files, lists []string) {
	t.Helper()
	if string(w[:5]) != "MSWIM" || int(le.Uint16(w[40:])) != part || int(le.Uint16(w[42:])) != parts {
		t.Fatalf("%s is not part %d of %d", name, part, parts)
	}
	if spanned := le.Uint32(w[16:])&wimSpanned != 0; spanned != (parts > 1) {
		t.Errorf("%s: wrong flags %x", name, le.Uint32(w[16:]))
	}
	table, xml := readResource(w[48:]), readResource(w[72:])
	if string(w[xml.at:][:xml.size]) != "\xFF\xFE<\x00W\x00I\x00M\x00>\x00" {
		t.Errorf("%s has no XML", name)
	}
	for b := w[table.at:][:table.size]; len(b) > 0; b = b[wimEntry:] {
		r := readResource(b)
		if int(le.Uint16(b[24:])) != part || le.Uint32(b[26:]) != 7 || r.unpacked != r.size*2 {
			t.Fatalf("%s: wrong entry %+v", name, r)
		}
		sum := sha1.Sum(w[r.at:][:r.size])
		if !bytes.Equal(sum[:], b[30:50]) {
			t.Fatalf("%s: the file at %d is damaged", name, r.at)
		}
		if r.flags&wimMetadata != 0 {
			lists = append(lists, string(sum[:]))
		} else {
			files = append(files, string(sum[:]))
		}
	}
	return files, lists
}

/* ---- A disk ---- */

// memory is a disk that insists on aligned access.
type memory struct {
	t      *testing.T
	size   int64
	pages  map[int64][]byte
	broken int64 // a page that forgets what is written
	fail   int64 // where writing fails
	synced bool
}

func newDisk(t *testing.T, size int64) *memory {
	m := &memory{t: t, size: size, pages: map[int64][]byte{}, broken: -1, fail: -1}
	for i := range int64(512) { // something else was here before
		m.pages[i*diskAlign] = bytes.Repeat([]byte{0xEE}, diskAlign)
	}
	return m
}

func (m *memory) each(p []byte, at int64, do func(page int64, part []byte)) {
	if at%diskAlign != 0 || len(p)%diskAlign != 0 || at < 0 || at+int64(len(p)) > m.size {
		m.t.Fatalf("wrong access to the disk: %d at %d", len(p), at)
	}
	for ; len(p) > 0; p, at = p[diskAlign:], at+diskAlign {
		do(at, p[:diskAlign])
	}
}

func (m *memory) WriteAt(p []byte, at int64) (int, error) {
	if m.fail >= at && m.fail < at+int64(len(p)) {
		return 0, io.ErrShortWrite
	}
	m.synced = false
	m.each(p, at, func(page int64, part []byte) {
		if page != m.broken {
			m.pages[page] = bytes.Clone(part)
		}
	})
	return len(p), nil
}

func (m *memory) ReadAt(p []byte, at int64) (int, error) {
	m.each(p, at, func(page int64, part []byte) {
		clear(part)
		copy(part, m.pages[page])
	})
	return len(p), nil
}

func (m *memory) Sync() error { m.synced = true; return nil }

func (m *memory) bytes(at, size int64) []byte {
	b := make([]byte, roundUp(size+at%diskAlign, diskAlign))
	_, _ = m.ReadAt(b, at-at%diskAlign)
	return b[at%diskAlign:][:size]
}

// files reads the FAT32 partition, with other code than the one that wrote it.
func (m *memory) files() map[string][]byte {
	t := m.t
	mbr := m.bytes(0, 512)
	start := int64(binary.LittleEndian.Uint32(mbr[454:])) * 512
	if mbr[446] != 0x80 || mbr[450] != 0x0C || mbr[510] != 0x55 || mbr[511] != 0xAA {
		t.Fatal("there is no partition")
	}
	boot := m.bytes(start, 512)
	perCluster, reserved, tableSize := int64(boot[13])*512, int64(le.Uint16(boot[14:]))*512, int64(le.Uint32(boot[36:]))*512
	total := int64(le.Uint32(boot[32:])) * 512
	if start+total > m.size || int64(le.Uint32(mbr[458:]))*512 != total {
		t.Fatal("the partition is too large")
	}
	table, second := m.bytes(start+reserved, tableSize), m.bytes(start+reserved+tableSize, tableSize)
	if !bytes.Equal(table, second) || !bytes.Equal(m.bytes(start, 1536), m.bytes(start+6*512, 1536)) {
		t.Error("the copies are different")
	}
	data := start + reserved + 2*tableSize
	clusters := (total - (data - start)) / perCluster
	if clusters < fewestClusters || (clusters+2)*4 > tableSize {
		t.Errorf("wrong number of clusters: %d", clusters)
	}
	used := map[uint32]bool{}
	chain := func(c uint32) (b []byte) {
		for ; c < 0x0FFFFFF8; c = le.Uint32(table[4*c:]) {
			if c < 2 || int64(c) >= clusters+2 || used[c] {
				t.Fatalf("cluster %d is used twice or does not exist", c)
			}
			used[c] = true
			b = append(b, m.bytes(data+int64(c-2)*perCluster, perCluster)...)
		}
		return b
	}
	found := map[string][]byte{}
	var folder func(path string, first, above uint32)
	folder = func(path string, first, above uint32) {
		short, long, sum := map[string]bool{}, []uint16{}, byte(0)
		for e := chain(first); len(e) > 0 && e[0] != 0; e = e[32:] {
			if e[11] == 0x0F {
				units := []uint16{}
				for _, at := range []int{1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30} {
					if u := le.Uint16(e[at:]); u != 0 && u != 0xFFFF {
						units = append(units, u)
					}
				}
				long, sum = append(units, long...), e[13]
				continue
			}
			alias, c := string(e[:11]), uint32(le.Uint16(e[20:]))<<16|uint32(le.Uint16(e[26:]))
			if short[alias] {
				t.Errorf("two files in %q have the short name %q", path, alias)
			}
			short[alias] = true
			switch {
			case e[11] == 8:
				if path != "" || alias != "CCCOMA_X64F" {
					t.Errorf("wrong label %q", alias)
				}
				continue
			case alias == ".          ":
				if c != first {
					t.Errorf("%s does not know where it is", path)
				}
				continue
			case alias == "..         ":
				if c != above {
					t.Errorf("%s does not know what is above", path)
				}
				continue
			}
			want := byte(0)
			for _, b := range []byte(alias) {
				want = want>>1 | want<<7
				want += b
			}
			name := path + string(utf16.Decode(long))
			if want != sum || len(long) == 0 {
				t.Errorf("%s has no good long name", name)
			}
			long = nil
			if day, clock := fatTime(time.Date(2024, 4, 5, 6, 7, 8, 0, time.UTC)); le.Uint16(e[24:]) != day || le.Uint16(e[22:]) != clock {
				t.Errorf("%s has a wrong time", name)
			}
			if e[11] == 0x10 {
				self := first
				if path == "" {
					self = 0
				}
				folder(name+"/", c, self)
				continue
			}
			size := int64(le.Uint32(e[28:]))
			content := []byte{}
			if c != 0 {
				content = chain(c)
			}
			if spare := int64(len(content)) - size; spare < 0 || spare >= perCluster {
				t.Fatalf("%s has %d bytes for %d", name, len(content), size)
			}
			found[name] = content[:size]
		}
	}
	folder("", le.Uint32(boot[44:]), 0)
	info := m.bytes(start+512, 512)
	if free := int64(le.Uint32(info[488:])); free != clusters-int64(len(used)) {
		t.Errorf("%d clusters are free, not %d", clusters-int64(len(used)), free)
	}
	return found
}
