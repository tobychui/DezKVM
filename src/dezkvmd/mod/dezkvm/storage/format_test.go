package storage

import "testing"

const testDisk = uint64(64) << 30

func TestComputeLayout(t *testing.T) {
	const diskMiB = uint64(testDisk >> 20)
	layout, err := computeLayout("/dev/sdx", testDisk, []PartitionSpec{
		{SizeMB: 1024, Filesystem: "fat32", Label: "BOOT"},
		{Filesystem: "exfat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if layout[0].startMiB != 1 || layout[0].endMiB != 1025 || layout[1].startMiB != 1025 || layout[1].endMiB != 0 {
		t.Errorf("wrong places: %+v", layout)
	}
	if want := (diskMiB - 1025) << 20; layout[1].sizeB != want {
		t.Errorf("the last partition has %d bytes, want %d", layout[1].sizeB, want)
	}

	// A size that fills the disk must leave the end to parted
	layout, err = computeLayout("/dev/sdx", testDisk, []PartitionSpec{{SizeMB: diskMiB - 1, Filesystem: "ext4"}})
	if err != nil || layout[0].endMiB != 0 {
		t.Errorf("a partition with the size of the disk: %+v, %v", layout, err)
	}

	for name, parts := range map[string][]PartitionSpec{
		"none":             {},
		"too large":        {{SizeMB: diskMiB, Filesystem: "exfat"}},
		"no room":          {{SizeMB: diskMiB - 1, Filesystem: "exfat"}, {Filesystem: "exfat"}},
		"size missing":     {{Filesystem: "exfat"}, {Filesystem: "exfat"}},
		"unknown system":   {{Filesystem: "zfs"}},
		"name too long":    {{Filesystem: "fat32", Label: "TWELVE CHARS"}},
		"forbidden letter": {{Filesystem: "ntfs", Label: "a;b"}},
	} {
		if _, err := computeLayout("/dev/sdx", testDisk, parts); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestResolvePartTable(t *testing.T) {
	const large = uint64(4) << 40
	for _, c := range []struct {
		requested string
		size      uint64
		fs        string
		count     int
		want      string
	}{
		{"", testDisk, "exfat", 1, "msdos"},
		{"", testDisk, "ext4", 1, "gpt"},
		{"", testDisk, "ext4", 2, "msdos"},
		{"gpt", testDisk, "exfat", 1, "gpt"},
		{"", large, "exfat", 1, "gpt"},
		{"", large, "exfat", 3, "gpt"},
		{"msdos", large, "exfat", 1, ""},
		{"bsd", testDisk, "exfat", 1, ""},
	} {
		got, err := resolvePartTable(c.requested, c.size, c.fs, c.count)
		if got != c.want || (err != nil) != (c.want == "") {
			t.Errorf("%+v: got %q, %v", c, got, err)
		}
	}
}

func TestCurrentPartitions(t *testing.T) {
	list := currentPartitions(&DiskInfo{Name: "sdx", Size: 100, FSType: "vfat", Label: "STICK"})
	if len(list) != 1 || list[0].Name != "/dev/sdx" || list[0].Label != "STICK" {
		t.Errorf("a disk without a partition table: %+v", list)
	}
	list = currentPartitions(&DiskInfo{Name: "sdx", Size: 100, Partitions: []PartitionInfo{{Name: "sdx1", Size: 40}, {Name: "sdx2", Size: 60}}})
	if len(list) != 2 || list[1].Name != "/dev/sdx2" || list[1].SizeB != 60 {
		t.Errorf("two partitions: %+v", list)
	}
	if list = currentPartitions(&DiskInfo{Name: "sdx"}); list == nil || len(list) != 0 {
		t.Errorf("an empty disk: %+v", list)
	}
}
