package winusb

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

type counter struct {
	steps          []string
	wrote, checked int64
	heard          func()
}

func (c *counter) Step(step, _ string) { c.steps = append(c.steps, step) }
func (c *counter) Checked(n int64)     { c.checked += n }
func (c *counter) Wrote(n int64) {
	if c.wrote += n; c.heard != nil {
		c.heard()
	}
}

const testDisk = 300 << 20

// stream hides that something can be read at any place.
type stream struct{ io.Reader }

func write(t *testing.T, image []byte, disk *memory) (*counter, error) {
	t.Helper()
	i, rest, err := Open(stream{bytes.NewReader(image)})
	if err != nil {
		return nil, err
	}
	if i == nil || rest != nil {
		t.Fatal("this is an image of Windows")
	}
	p := &counter{}
	return p, i.Write(context.Background(), disk, disk.size, p)
}

func same(t *testing.T, got, want map[string][]byte) {
	t.Helper()
	for name, data := range want {
		if !bytes.Equal(got[name], data) {
			t.Errorf("%s is different: %d bytes and not %d", name, len(got[name]), len(data))
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s should not be there", name)
		}
	}
}

func TestWindows(t *testing.T) {
	for name, d := range map[string]disc{
		"as usual":           {},
		"small files inside": {small: 1000},
		"other order":        {order: []string{"sources/boot.wim", "boot/fonts/same.ttf", "bootmgr"}},
		"many extents":       {split: 40 * sectorSize},
		"empty folder":       {folders: []string{"support/logging/deep"}},
	} {
		t.Run(name, func(t *testing.T) {
			d.files = windowsFiles()
			image := d.build()
			disk := newDisk(t, testDisk)
			p, err := write(t, image, disk)
			if err != nil {
				t.Fatal(err)
			}
			same(t, disk.files(), d.files)
			if p.wrote != int64(len(image)) || p.checked != int64(len(image)) || !disk.synced {
				t.Errorf("%d and %d of %d bytes", p.wrote, p.checked, len(image))
			}
			if want := []string{"writing", "arranging", "flushing", "checking"}; !slices.Equal(p.steps, want) {
				t.Errorf("wrong steps %v", p.steps)
			}
		})
	}
}

func smallParts(t *testing.T, size, file int64) {
	old, oldFile := partSize, maxFile
	partSize, maxFile = size, file
	t.Cleanup(func() { partSize, maxFile = old, oldFile })
}

func TestSplit(t *testing.T) {
	smallParts(t, 2<<20, 3<<20)
	sizes := map[string][]int{"one after the other": nil, "tiny": nil, "large": {1_900_000, 100, 1_900_000, 1_900_000, 5000}, "whole clusters": nil}
	for range 300 {
		sizes["one after the other"] = append(sizes["one after the other"], 1+random.IntN(60_000))
		sizes["whole clusters"] = append(sizes["whole clusters"], 4096*(1+random.IntN(10)))
	}
	for range 60_000 {
		sizes["tiny"] = append(sizes["tiny"], 1+random.IntN(100))
	}
	for name, list := range sizes {
		t.Run(name, func(t *testing.T) {
			d := disc{files: windowsFiles()}
			big := testWIM(list, wimPacked)
			d.files["sources/install.wim"] = big
			disk := newDisk(t, testDisk)
			if _, err := write(t, d.build(), disk); err != nil {
				t.Fatal(err)
			}
			got := disk.files()
			parts := map[int][]byte{}
			for file, data := range got {
				if n, ok := strings.CutPrefix(file, "sources/install"); ok {
					number := 1
					if n = strings.TrimSuffix(n, ".swm"); n != "" {
						number = int(n[0] - '0')
						if len(n) == 2 {
							number = number*10 + int(n[1]-'0')
						}
					}
					if len(data) > int(partSize) {
						t.Errorf("%s has %d bytes", file, len(data))
					}
					parts[number] = data
					delete(got, file)
				}
			}
			delete(d.files, "sources/install.wim")
			same(t, got, d.files)

			wantFiles, wantLists := wimContent(t, "the original", big, 1, 1)
			var files, lists []string
			for n := 1; n <= len(parts); n++ {
				f, l := wimContent(t, "a part", parts[n], n, len(parts))
				files, lists = append(files, f...), append(lists, l...)
				if n > 1 && (len(l) > 0 || !bytes.Equal(parts[n][24:40], parts[1][24:40]) || len(f) == 0) {
					t.Errorf("part %d is wrong", n)
				}
			}
			slices.Sort(files)
			slices.Sort(wantFiles)
			slices.Sort(lists)
			slices.Sort(wantLists)
			if len(parts) < 2 || !slices.Equal(files, wantFiles) || !slices.Equal(lists, wantLists) {
				t.Errorf("%d parts have %d files and %d lists instead of %d and %d", len(parts), len(files), len(lists), len(wantFiles), len(wantLists))
			}
		})
	}
}

func TestRefused(t *testing.T) {
	smallParts(t, 2<<20, 3<<20)
	with := func(name string, data []byte) map[string][]byte {
		f := windowsFiles()
		f[name] = data
		return f
	}
	damaged := testWIM([]int{4_000_000}, wimPacked)
	damaged[1] = 0
	old := windowsFiles()
	delete(old, "efi/boot/bootx64.efi")
	complete := disc{files: windowsFiles()}.build()
	for name, c := range map[string]struct {
		image []byte
		size  int64
		want  string
	}{
		"old Windows":       {disc{files: old}.build(), testDisk, ErrOldWindows.Error()},
		"large file":        {disc{files: with("sources/install.esd", noise(4_000_000))}.build(), testDisk, "larger than 4 GB"},
		"solid":             {disc{files: with("sources/install.wim", testWIM([]int{4_000_000}, wimSolid))}.build(), testDisk, "cannot be split"},
		"damaged WIM":       {disc{files: with("sources/install.wim", damaged)}.build(), testDisk, "damaged"},
		"one large file":    {disc{files: with("sources/install.wim", testWIM([]int{4_000_000}, 0))}.build(), testDisk, "too large to split"},
		"small disk":        {complete, 100 << 20, "too small"},
		"does not fit":      {disc{files: with("sources/x.wim", testWIM(slices.Repeat([]int{1_000_000}, 320), 0))}.build(), testDisk, "do not fit"},
		"end is missing":    {complete[:len(complete)-3_000_000], testDisk, "not complete"},
		"list is far":       {disc{files: windowsFiles()}.withFarList(), testDisk, "add it to the library"},
		"missing in a list": {complete[:(testPartition+3)*sectorSize], testDisk, "not complete"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := write(t, c.image, newDisk(t, c.size)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v", err)
			}
		})
	}
}

// withFarList moves the partition behind what is kept of a stream.
func (d disc) withFarList() []byte {
	image := d.build()
	moved := append(bytes.Clone(image[:testPartition*sectorSize]), make([]byte, maxFront)...)
	moved = append(moved, image[testPartition*sectorSize:]...)
	partition := moved[32*sectorSize:]
	le.PutUint32(partition[188:], testPartition+maxFront/sectorSize)
	return moved
}

func TestFarListInTheLibrary(t *testing.T) {
	image := disc{files: windowsFiles()}.withFarList()
	if kind := Look(bytes.NewReader(image)); kind != Windows {
		t.Errorf("this is %s", kind)
	}
	i, _, err := Open(bytes.NewReader(image)) // can be read at any place
	if err != nil || i == nil {
		t.Fatal(err)
	}
	disk := newDisk(t, testDisk)
	if err := i.Write(context.Background(), disk, disk.size, &counter{}); err != nil {
		t.Fatal(err)
	}
	same(t, disk.files(), windowsFilesOf(i))
}

func windowsFilesOf(i *Image) map[string][]byte {
	files := map[string][]byte{}
	for _, e := range i.entries {
		if !e.folder {
			files[e.path], _ = i.content(e)
		}
	}
	return files
}

func TestRaw(t *testing.T) {
	hybrid := make([]byte, 512)
	hybrid[450], hybrid[510], hybrid[511] = 0x17, 0x55, 0xAA
	data := windowsFiles()
	delete(data, "sources/boot.wim")
	images := map[string][]byte{
		"empty": {}, "tiny": noise(100), "one sector": noise(512), "small": noise(300_000), "larger": noise(3_000_001),
		"hybrid":     disc{files: windowsFiles(), first: hybrid}.build(),
		"other data": disc{files: data}.build(),
	}
	for name, image := range images {
		t.Run(name, func(t *testing.T) {
			if kind := Look(bytes.NewReader(image)); kind != Raw {
				t.Errorf("this is %s", kind)
			}
			i, rest, err := Open(iotest.HalfReader(stream{bytes.NewReader(image)}))
			if err != nil || i != nil {
				t.Fatal(i, err)
			}
			if got, err := io.ReadAll(rest); err != nil || !bytes.Equal(got, image) {
				t.Errorf("%d of %d bytes: %v", len(got), len(image), err)
			}
		})
	}
	lost := errors.New("lost")
	for _, size := range []int{100, 2_000_000} {
		_, rest, err := Open(io.MultiReader(bytes.NewReader(noise(size)), iotest.ErrReader(lost)))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(rest); err != lost || len(got) != size {
			t.Errorf("%d of %d bytes: %v", len(got), size, err)
		}
	}
}

func TestBadDisk(t *testing.T) {
	image := disc{files: windowsFiles()}.build()
	disk := newDisk(t, testDisk)
	disk.broken = 8 << 20
	if _, err := write(t, image, disk); err == nil || !strings.Contains(err.Error(), "verification failed") {
		t.Errorf("a bad drive was not noticed: %v", err)
	}
	disk = newDisk(t, testDisk)
	disk.fail = 5 << 20
	if _, err := write(t, image, disk); !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("got %v", err)
	}
}

// After it was stopped, nothing may be left of the partitions from before.
func TestStop(t *testing.T) {
	i, _, err := Open(stream{bytes.NewReader(disc{files: windowsFiles()}.build())})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	ctx, cancel := context.WithCancelCause(context.Background())
	disk := newDisk(t, testDisk)
	p := &counter{}
	p.heard = func() {
		if p.wrote > 3_000_000 {
			cancel(stop)
		}
	}
	if err := i.Write(ctx, disk, disk.size, p); err != stop {
		t.Errorf("got %v", err)
	}
	if !bytes.Equal(disk.bytes(0, 1<<20), make([]byte, 1<<20)) {
		t.Error("the old partitions are still there")
	}
}

// Nobody knows where an image comes from: whatever is in it, this must come to
// an end without a panic.
var damagedImages = 300

func TestDamagedImages(t *testing.T) {
	smallParts(t, 2<<20, 3<<20)
	files := windowsFiles()
	maps.DeleteFunc(files, func(name string, _ []byte) bool { return strings.Contains(name, "api-ms") })
	files["sources/install.wim"] = testWIM(slices.Repeat([]int{30_000}, 150), 0)
	image := disc{files: files, small: 100}.build()
	// Everything that is not the content of a file
	lists := [][2]int{{32 * sectorSize, 3 * sectorSize}, {256 * sectorSize, 32}, {testPartition * sectorSize, 60 * sectorSize}}
	at := bytes.Index(image, files["sources/install.wim"])
	lists = append(lists, [2]int{at, wimHeader}, [2]int{at + len(files["sources/install.wim"]) - 9000, 9000})
	written := 0
	for range damagedImages {
		b := bytes.Clone(image)
		for range 1 + random.IntN(6) {
			l := lists[random.IntN(len(lists))]
			b[l[0]+random.IntN(l[1])] = byte(random.Uint32())
		}
		for s := range 60 { // so that most of them get past the checksum
			fixTag(b[(testPartition+s)*sectorSize:])
		}
		for s := range 3 {
			fixTag(b[(32+s)*sectorSize:])
		}
		i, _, err := Open(stream{bytes.NewReader(b)})
		if err != nil || i == nil {
			continue
		}
		if i.Write(context.Background(), newDisk(t, testDisk), testDisk, &counter{}) == nil {
			written++
		}
	}
	if written == 0 || written == damagedImages {
		t.Errorf("%d were written", written)
	}
}

func fixTag(d []byte) {
	d[4] = 0
	sum := byte(0)
	for _, b := range d[:16] {
		sum += b
	}
	d[4] = sum
}

func TestShortNames(t *testing.T) {
	s := shortNames{}
	for _, c := range [][2]string{
		{"bcd", "BCD        "}, {"BOOTX64.EFI", "BOOTX64 EFI"}, {"boot.stl", "BOOT    STL"}, {"bootmgr.efi", "BOOTMGR EFI"},
		{"longer name.text", "LONGER~1TEX"}, {"longer name.texts", "LONGER~2TEX"}, {".hidden", "HIDDEN~1   "}, {"a+b.txt", "A_B~1   TXT"},
		{"a_b.txt", "A_B     TXT"}, {"日本", "__~1       "}, {"a.b.c", "AB~1    C  "}, {"ab.c", "AB      C  "},
	} {
		if got := s.next(c[0]); got != c[1] {
			t.Errorf("%s is %q and not %q", c[0], got, c[1])
		}
	}
	seen := map[string]bool{}
	for range 20_000 {
		short := s.next("something else.dll")
		if seen[short] || len(short) != 11 {
			t.Fatalf("%q is there already", short)
		}
		seen[short] = true
	}
}

func TestVolume(t *testing.T) {
	for _, c := range []struct{ disk, cluster, size int64 }{
		{300 << 20, 4096, 299 << 20}, {4 << 30, 32768, 4<<30 - 1<<20}, {8_000_000_000, 32768, 7628 << 20},
		{64 << 30, 32768, 32 << 30}, {4 << 40, 32768, 32 << 30},
	} {
		v, err := newVolume(c.disk, "x")
		if err != nil || v.cluster != c.cluster || v.size != c.size || v.data%(1<<20) != 0 || v.reserved < 32 || v.reserved > 65535 || v.clusters < fewestClusters {
			t.Errorf("%d: %+v %v", c.disk, v, err)
		}
	}
}
