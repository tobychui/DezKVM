package winusb

/*
	fat32.go - the file system on the drive

	The firmware of a computer can only read FAT32, so everything is in one
	partition of that kind:

	  0      partition table
	  1 MiB  boot sector, two copies of the table of clusters
	  data   the files, then the folders

	The files are written first. The tables follow from where they went.
*/

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	diskSector     = 512
	partitionStart = 1 << 20
	// partitionMax is the largest FAT32 partition that Windows itself makes
	partitionMax   = 32 << 30
	largestCluster = 32 << 10
	fewestClusters = 65525 // with less it would be FAT16
	firstCluster   = 2
	endOfFile      = 0x0FFFFFFF

	maxFolderEntries = 65536
	nameUnits        = 13 // characters in one entry of a long name
)

// maxFile is where a file on FAT32 ends.
var maxFile = int64(1<<32 - 1)

// run is a row of clusters.
type run struct{ first, count uint32 }

// node is a file or folder on the drive.
type node struct {
	name     string
	folder   bool
	time     time.Time
	size     int64
	runs     []run
	children []*node
}

type volume struct {
	size     int64 // of the partition
	cluster  int64 // bytes
	reserved int64 // sectors in front of the tables
	table    int64 // sectors of one table
	data     int64 // where the clusters start on the disk
	clusters uint32
	next     uint32 // the first free cluster
	used     uint32 // by files and folders, known when the tables are made
	label    string
}

// newVolume plans the file system for a disk.
func newVolume(disk int64, label string) (*volume, error) {
	v := &volume{size: min(disk-partitionStart, partitionMax) &^ (1<<20 - 1), next: firstCluster, label: cleanLabel(label)}
	for v.cluster = largestCluster; v.cluster >= diskAlign; v.cluster /= 2 {
		// A little too large is fine
		v.table = (v.size/v.cluster + firstCluster + 127) / 128
		v.data = partitionStart + (32+2*v.table)*diskSector
		v.data = (v.data + 1<<20 - 1) &^ (1<<20 - 1)
		v.reserved = (v.data-partitionStart)/diskSector - 2*v.table
		v.clusters = uint32(max(0, partitionStart+v.size-v.data) / v.cluster)
		if v.clusters >= fewestClusters {
			return v, nil
		}
	}
	return nil, errors.New("the USB drive is too small")
}

func (v *volume) need(size int64) uint32 { return uint32((size + v.cluster - 1) / v.cluster) }

func (v *volume) at(cluster uint32) int64 {
	return v.data + int64(cluster-firstCluster)*v.cluster
}

// take reserves the next clusters.
func (v *volume) take(size int64) (run, error) {
	n := v.need(size)
	if n > v.clusters-(v.next-firstCluster) {
		return run{}, errTooSmall
	}
	r := run{v.next, n}
	v.next += n
	return r, nil
}

// cleanLabel makes a name for the drive out of that of the disc.
func cleanLabel(label string) string {
	label = strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return -1
	}, strings.ToUpper(label))
	if label == "" {
		label = "WINDOWS"
	}
	return label[:min(len(label), 11)]
}

/* ---- Tables ---- */

// tables returns the table of clusters: every one names the next of its file.
func (v *volume) tables(root *node) []byte {
	v.used = 0
	b := make([]byte, v.table*diskSector)
	set := func(cluster, next uint32) { le.PutUint32(b[4*cluster:], next) }
	set(0, 0x0FFFFFF8)
	set(1, endOfFile)
	var walk func(n *node)
	walk = func(n *node) {
		last := uint32(0)
		for _, r := range n.runs {
			v.used += r.count
			for c := r.first; c < r.first+r.count; c++ {
				if last != 0 {
					set(last, c)
				}
				last = c
			}
		}
		if last != 0 {
			set(last, endOfFile)
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(root)
	return b
}

// reservedPart returns the sectors in front of the tables.
func (v *volume) reservedPart(root *node) []byte {
	b := make([]byte, v.reserved*diskSector)
	boot := b[:diskSector]
	putMessage(boot, 90)
	copy(boot, "\xEB\x58\x90MSWIN4.1") // jumps to the message
	le.PutUint16(boot[11:], diskSector)
	boot[13] = byte(v.cluster / diskSector)
	le.PutUint16(boot[14:], uint16(v.reserved))
	boot[16] = 2 // tables
	boot[21] = 0xF8
	le.PutUint16(boot[24:], 63)
	le.PutUint16(boot[26:], 255)
	le.PutUint32(boot[28:], partitionStart/diskSector)
	le.PutUint32(boot[32:], uint32(v.size/diskSector))
	le.PutUint32(boot[36:], uint32(v.table))
	le.PutUint32(boot[44:], root.runs[0].first)
	le.PutUint16(boot[48:], 1) // the sector with the free space
	le.PutUint16(boot[50:], 6) // the copy of the first sectors
	boot[64], boot[66] = 0x80, 0x29
	_, _ = rand.Read(boot[67:71]) // serial number
	copy(boot[71:], fmt.Sprintf("%-11sFAT32   ", v.label))

	free := b[diskSector:][:diskSector]
	copy(free, "RRaA")
	copy(free[484:], "rrAa")
	le.PutUint32(free[488:], v.clusters-v.used)
	le.PutUint32(free[492:], v.next)
	free[510], free[511] = 0x55, 0xAA
	b[2*diskSector+510], b[2*diskSector+511] = 0x55, 0xAA

	copy(b[6*diskSector:], b[:3*diskSector])
	return b
}

// partitionTable returns everything in front of the partition.
func (v *volume) partitionTable() []byte {
	b := make([]byte, partitionStart)
	putMessage(b, 0)
	_, _ = rand.Read(b[440:444]) // tells Windows the disks apart
	b[440] |= 1
	p := b[446:]
	copy(p, "\x80\xFE\xFF\xFF\x0C\xFE\xFF\xFF") // can be started, FAT32
	le.PutUint32(p[8:], partitionStart/diskSector)
	le.PutUint32(p[12:], uint32(v.size/diskSector))
	return b
}

// noUEFI is shown by computers that start from the drive in the old way.
const noUEFI = "This USB drive starts Windows Setup only in UEFI mode.\r\nPlease change the boot mode in the settings of this computer.\r\n"

// putMessage makes a sector that prints noUEFI and stops.
func putMessage(sector []byte, at int) {
	code := []byte{
		0xFC,       // cld
		0x31, 0xC0, // xor ax, ax
		0x8E, 0xD8, // mov ds, ax
		0xBE, 0, 0, // mov si, message
		0xAC,       // next: lodsb
		0x84, 0xC0, // test al, al
		0x74, 0x09, // jz stop
		0xB4, 0x0E, // mov ah, 0x0E
		0xBB, 0x07, 0x00, // mov bx, 7
		0xCD, 0x10, // int 0x10
		0xEB, 0xF2, // jmp next
		0xF4,       // stop: hlt
		0xEB, 0xFD, // jmp stop
	}
	le.PutUint16(code[6:], uint16(0x7C00+at+len(code)))
	copy(sector[at:], code)
	copy(sector[at+len(code):], noUEFI)
	sector[510], sector[511] = 0x55, 0xAA
}

/* ---- Folders ---- */

// placeFolders reserves clusters for all folders.
func (v *volume) placeFolders(n *node) error {
	entries := 2 // itself and the one above, or the label at the top
	for _, c := range n.children {
		entries += 1 + (len(utf16.Encode([]rune(c.name)))+nameUnits-1)/nameUnits
	}
	if entries > maxFolderEntries {
		return errors.New("a folder has too many files")
	}
	r, err := v.take(int64(entries) * 32)
	if err != nil {
		return err
	}
	n.runs = []run{r}
	for _, c := range n.children {
		if c.folder {
			if err := v.placeFolders(c); err != nil {
				return err
			}
		}
	}
	return nil
}

// folderData returns the entries of a folder. above is 0 for the one at the
// top.
func (v *volume) folderData(n *node, above uint32, top bool) ([]byte, error) {
	var b []byte
	add := func(short string, attributes byte, t time.Time, first uint32, size int64) {
		e := make([]byte, 32)
		copy(e, short)
		e[11] = attributes
		day, clock := fatTime(t)
		le.PutUint16(e[14:], clock)
		le.PutUint16(e[16:], day)
		le.PutUint16(e[18:], day)
		le.PutUint16(e[20:], uint16(first>>16))
		le.PutUint16(e[22:], clock)
		le.PutUint16(e[24:], day)
		le.PutUint16(e[26:], uint16(first))
		le.PutUint32(e[28:], uint32(size))
		b = append(b, e...)
	}
	if top {
		add(fmt.Sprintf("%-11s", v.label), 8, n.time, 0, 0)
	} else {
		add(".          ", 0x10, n.time, n.runs[0].first, 0)
		add("..         ", 0x10, n.time, above, 0)
	}
	short := shortNames{}
	for _, c := range n.children {
		units := utf16.Encode([]rune(c.name))
		if len(units) > 255 {
			return nil, fmt.Errorf("the name of the file %.40s… is too long", c.name)
		}
		alias := short.next(c.name)
		b = appendLongName(b, units, alias)
		first := uint32(0)
		if len(c.runs) > 0 {
			first = c.runs[0].first
		}
		if c.folder {
			add(alias, 0x10, c.time, first, 0)
		} else {
			add(alias, 0x20, c.time, first, c.size)
		}
	}
	return append(b, make([]byte, int64(n.runs[0].count)*v.cluster-int64(len(b)))...), nil
}

// appendLongName adds the entries with the real name, the last part first.
func appendLongName(b []byte, units []uint16, alias string) []byte {
	sum := byte(0)
	for i := range 11 {
		sum = sum>>1 | sum<<7
		sum += alias[i]
	}
	parts := slices.Collect(slices.Chunk(units, nameUnits))
	for i, part := range slices.Backward(parts) {
		e := make([]byte, 32)
		e[0], e[11], e[13] = byte(i+1), 0x0F, sum
		if i == len(parts)-1 {
			e[0] |= 0x40
		}
		for k := range nameUnits {
			c := uint16(0xFFFF)
			if k < len(part) {
				c = part[k]
			} else if k == len(part) {
				c = 0
			}
			at := 1 + 2*k
			if k >= 5 {
				at = 14 + 2*(k-5)
			}
			if k >= 11 {
				at = 28 + 2*(k-11)
			}
			le.PutUint16(e[at:], c)
		}
		b = append(b, e...)
	}
	return b
}

// shortNames makes the names with 8 and 3 characters that every file has,
// all different in one folder.
type shortNames map[string]int

func (s shortNames) next(name string) string {
	clean := func(part string, length int) string {
		part = strings.Map(func(r rune) rune {
			switch {
			case r == ' ' || r == '.':
				return -1
			case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("$%'-_@~`!(){}^#&", r):
				return r
			}
			return '_'
		}, strings.ToUpper(part))
		return part[:min(len(part), length)]
	}
	base, end := name, ""
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		base, end = name[:dot], name[dot+1:]
	}
	whole := clean(base, 9)
	end3 := clean(end, 3)
	if len(whole) <= 8 && len(clean(end, 4)) <= 3 && strings.EqualFold(name, strings.TrimSuffix(whole+"."+end3, ".")) {
		if short := fmt.Sprintf("%-8s%-3s", whole, end3); s[short] == 0 {
			s[short] = 1
			return short
		}
	}
	count := "~" + whole[:min(len(whole), 2)] // goes on where the last one ended
	for {
		s[count]++
		tail := fmt.Sprintf("~%d", s[count])
		short := fmt.Sprintf("%-8s%-3s", whole[:min(len(whole), 8-len(tail))]+tail, end3)
		if s[short] == 0 {
			s[short] = 1
			return short
		}
	}
}

func fatTime(t time.Time) (day, clock uint16) {
	if t.Year() < 1980 || t.Year() > 2107 {
		t = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return uint16((t.Year()-1980)<<9 | int(t.Month())<<5 | t.Day()), uint16(t.Hour()<<11 | t.Minute()<<5 | t.Second()/2)
}
