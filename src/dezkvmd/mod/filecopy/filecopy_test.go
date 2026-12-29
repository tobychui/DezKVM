package filecopy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

type recorder struct {
	written, checked, paced int64
	results, problems       []string
	onStep                  func(step, name string)
}

func (r *recorder) Step(step, name string) {
	if r.onStep != nil {
		r.onStep(step, name)
	}
}
func (r *recorder) Wrote(n int64)               { r.written += n }
func (r *recorder) Checked(n int64)             { r.checked += n }
func (r *recorder) Result(name string)          { r.results = append(r.results, name) }
func (r *recorder) Problem(name, reason string) { r.problems = append(r.problems, name+": "+reason) }
func (r *recorder) Pace(_ context.Context, _ bool, n int64) error {
	r.paced += n
	return nil
}

type drives struct {
	t        *testing.T
	from, to *os.Root
}

func newDrives(t *testing.T) *drives {
	t.Helper()
	open := func() *os.Root {
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		return root
	}
	return &drives{t, open(), open()}
}

// put writes files, "name/" is an empty folder.
func (d *drives) put(root *os.Root, files map[string]string) {
	d.t.Helper()
	for name, content := range files {
		if strings.HasSuffix(name, "/") {
			if err := root.MkdirAll(strings.TrimSuffix(name, "/"), 0755); err != nil {
				d.t.Fatal(err)
			}
			continue
		}
		if folder := filepath.ToSlash(filepath.Dir(name)); folder != "." {
			if err := root.MkdirAll(folder, 0755); err != nil {
				d.t.Fatal(err)
			}
		}
		if err := root.WriteFile(name, []byte(content), 0644); err != nil {
			d.t.Fatal(err)
		}
	}
}

// list shows everything on a drive as "name=content", long content as its length.
func (d *drives) list(root *os.Root) string {
	d.t.Helper()
	var out []string
	err := filepath.WalkDir(root.Name(), func(name string, e os.DirEntry, err error) error {
		if err != nil || name == root.Name() {
			return err
		}
		rel, _ := filepath.Rel(root.Name(), name)
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			out = append(out, rel+"/")
			return nil
		}
		content, err := os.ReadFile(name)
		if len(content) > 40 {
			content = fmt.Appendf(nil, "%d bytes", len(content))
		}
		out = append(out, rel+"="+string(content))
		return err
	})
	if err != nil {
		d.t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func (d *drives) plan(r Request) (*Plan, error) {
	r.From, r.To = d.from, d.to
	return MakePlan(context.Background(), r)
}

func (d *drives) run(r Request) *recorder {
	d.t.Helper()
	p, err := d.plan(r)
	if err != nil {
		d.t.Fatal(err)
	}
	rec := &recorder{}
	if err := p.Run(context.Background(), rec); err != nil {
		d.t.Fatal(err)
	}
	return rec
}

func (d *drives) want(root *os.Root, want string) {
	d.t.Helper()
	if got := d.list(root); got != want {
		d.t.Errorf("got  %s\nwant %s", got, want)
	}
}

func onVolume(t *testing.T, v volume) {
	volumeOf = func(string) (volume, error) { return v, nil }
	t.Cleanup(func() { volumeOf = systemVolume })
}

func TestCopyTree(t *testing.T) {
	d := newDrives(t)
	d.put(d.from, map[string]string{"a.txt": "one", "dir/b.txt": "two", "dir/deep/er/c.txt": "", "dir/empty/": "", "not me": "x", "ü/日本.txt": "名"})
	d.put(d.to, map[string]string{"in/here/": "", "in/.dezkvm-7.part": "left behind", "in/mine.part": "not mine"})
	old := time.Date(2020, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := d.from.Chtimes("a.txt", old, old); err != nil {
		t.Fatal(err)
	}
	r := d.run(Request{Paths: []string{"/a.txt", "dir", `ü\日本.txt`}, Folder: "/in"})
	d.want(d.to, "in/ in/a.txt=one in/dir/ in/dir/b.txt=two in/dir/deep/ in/dir/deep/er/ in/dir/deep/er/c.txt= in/dir/empty/ in/here/ in/mine.part=not mine in/日本.txt=名")
	if info, err := d.to.Stat("in/a.txt"); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("the time was not kept: %v %v", info.ModTime(), err)
	}
	if r.written != 9 || r.checked != 9 || r.paced != 27 || len(r.results) != 4 || len(r.problems) != 0 {
		t.Errorf("%+v", r)
	}
}

func TestLargeFile(t *testing.T) {
	d := newDrives(t)
	for _, size := range []int{bufferSize, bufferSize*37 + 1234} { // more than one group
		content := make([]byte, size)
		rand.Read(content)
		d.put(d.from, map[string]string{"big": string(content), "small": "s"})
		r := d.run(Request{Paths: []string{"big", "small"}, Existing: Replace})
		got, err := d.to.ReadFile("big")
		if err != nil || string(got) != string(content) {
			t.Fatalf("%d bytes: differs, %v", size, err)
		}
		if r.written != int64(size)+1 || r.checked != r.written {
			t.Errorf("%d written, %d checked", r.written, r.checked)
		}
	}
	d.want(d.to, fmt.Sprintf("big=%d bytes small=s", bufferSize*37+1234))
}

func TestExistingNames(t *testing.T) {
	for existing, want := range map[Existing]string{
		Replace:  "a.txt=new b.txt=new dir/ dir/c.txt=new dir/d.txt=old",
		KeepBoth: "a (2).txt=old a (3).txt=new a.txt=old b.txt=new dir/ dir/c (2).txt=new dir/c.txt=old dir/d.txt=old",
		Skip:     "a.txt=old b.txt=new dir/ dir/c.txt=old dir/d.txt=old",
	} {
		d := newDrives(t)
		d.put(d.from, map[string]string{"a.txt": "new", "b.txt": "new", "dir/c.txt": "new"})
		d.put(d.to, map[string]string{"a.txt": "old", "dir/c.txt": "old", "dir/d.txt": "old"})
		if existing == KeepBoth {
			d.put(d.to, map[string]string{"a (2).txt": "old"})
		}
		request := Request{Paths: []string{"a.txt", "b.txt", "dir"}}
		p, err := d.plan(request)
		if err != nil || p.Exist != 2 || fmt.Sprint(p.Existing) != "[a.txt dir/c.txt]" || p.Problem(true) == nil {
			t.Fatalf("%+v, %v, %v", p, err, p.Problem(true))
		}
		request.Existing = existing
		if p, err = d.plan(request); err != nil || p.Problem(false) != nil {
			t.Fatalf("%v, %v", err, p.Problem(false))
		}
		d.run(request)
		d.want(d.to, want)
	}
}

// A folder and a file with the same name never replace each other.
func TestFolderAgainstFile(t *testing.T) {
	d := newDrives(t)
	d.put(d.from, map[string]string{"x/a": "new", "y": "new"})
	d.put(d.to, map[string]string{"x": "old", "y/b": "old"})
	r := Request{Paths: []string{"x", "y"}, Existing: Replace}
	p, err := d.plan(r)
	if err != nil || p.Omissions != 2 || p.Problem(false) == nil || p.Problem(true) != nil {
		t.Fatalf("%+v, %v", p, err)
	}
	d.run(r)
	d.want(d.to, "x=old y/ y/b=old")
	r.Existing = KeepBoth
	d.run(r)
	d.want(d.to, "x (2)/ x (2)/a=new x=old y (2)=new y/ y/b=old")
}

func TestMove(t *testing.T) {
	d := newDrives(t)
	d.put(d.from, map[string]string{"dir/a": "1", "dir/sub/b": "2", "dir/sub/taken": "new", "stays": "x"})
	d.put(d.to, map[string]string{"dir/sub/taken": "old"})
	r := d.run(Request{Paths: []string{"dir"}, Move: true, Existing: Skip})
	d.want(d.to, "dir/ dir/a=1 dir/sub/ dir/sub/b=2 dir/sub/taken=old")
	d.want(d.from, "dir/ dir/sub/ dir/sub/taken=new stays=x")
	if len(r.results) != 2 {
		t.Errorf("%+v", r)
	}
	d.run(Request{Paths: []string{"dir"}, Move: true, Existing: Replace})
	d.want(d.to, "dir/ dir/a=1 dir/sub/ dir/sub/b=2 dir/sub/taken=new")
	d.want(d.from, "stays=x")
}

func TestSameDrive(t *testing.T) {
	d := newDrives(t)
	d.to = d.from
	d.put(d.from, map[string]string{"dir/a.txt": "1", "dir/sub/b": "2", ".rc": "3"})
	d.run(Request{Paths: []string{"dir/a.txt", ".rc"}, Folder: "dir"})
	d.want(d.from, ".rc=3 dir/ dir/.rc=3 dir/a (2).txt=1 dir/a.txt=1 dir/sub/ dir/sub/b=2")
	d.run(Request{Paths: []string{"dir/sub", ".rc"}, Folder: "dir"}.with(Replace))
	d.run(Request{Paths: []string{".rc"}})
	d.want(d.from, ".rc (2)=3 .rc=3 dir/ dir/.rc=3 dir/a (2).txt=1 dir/a.txt=1 dir/sub (2)/ dir/sub (2)/b=2 dir/sub/ dir/sub/b=2")
	for _, r := range []Request{
		{Paths: []string{"dir"}, Folder: "dir/sub"},
		{Paths: []string{"dir"}, Folder: "dir"},
		{Paths: []string{"dir/a.txt"}, Folder: "dir", Move: true},
		{Paths: []string{"/"}, Folder: "dir"},
		{Paths: []string{"gone"}},
		{Paths: []string{".rc"}, Folder: "gone"},
		{Paths: []string{".rc"}, Folder: ".rc"},
	} {
		if p, err := d.plan(r); err == nil {
			t.Errorf("%+v was accepted: %+v", r, p)
		}
	}
}

func (r Request) with(e Existing) Request { r.Existing = e; return r }

func TestLimitsOfTheVolume(t *testing.T) {
	d := newDrives(t)
	d.put(d.from, map[string]string{"big": "123456789", "small": "123"})
	d.put(d.to, map[string]string{"old": "12345678901234567890"})

	onVolume(t, volume{free: 20, block: 8, maxFile: 8, windows: true})
	p, err := d.plan(Request{Paths: []string{"big", "small"}})
	if err != nil || p.Files != 1 || p.Omissions != 1 || p.Omitted[0].Name != "big" || p.Need != 8 || p.Blocked != "" {
		t.Errorf("%+v, %v", p, err)
	}
	onVolume(t, volume{free: 23, block: 8})
	p, err = d.plan(Request{Paths: []string{"big", "small"}})
	if err != nil || p.Need != 24 || p.Problem(true) == nil {
		t.Errorf("%+v, %v", p, err)
	}
	// Replacing gives space back, but only after the new file is complete
	d.put(d.to, map[string]string{"big": "1234567890123456789012345"})
	p, err = d.plan(Request{Paths: []string{"big", "small"}, Existing: Replace})
	if err != nil || p.Need != 16 || p.Problem(true) != nil {
		t.Errorf("%+v, %v", p, err)
	}
	for name, ok := range map[string]bool{"a:b": false, "a?": false, "dot.": false, "space ": false, "a\tb": false, "good name.txt": true, ".hidden": true} {
		if why := (volume{windows: true}).badName(name); (why == "") != ok {
			t.Errorf("%q: %q", name, why)
		}
		if why := (volume{}).badName(name); why != "" {
			t.Errorf("%q on ext4: %q", name, why)
		}
	}
}

func TestCancelLeavesNothingHalf(t *testing.T) {
	d := newDrives(t)
	d.put(d.from, map[string]string{"a": strings.Repeat("a", groupBytes), "b": strings.Repeat("b", groupBytes), "c": "c"})
	for _, at := range []string{Writing, Checking} {
		p, err := d.plan(Request{Paths: []string{"a", "b", "c"}, Existing: Replace})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		stop := errors.New("stop")
		r := &recorder{onStep: func(step, name string) {
			if step == at && name == "b" {
				cancel(stop)
			}
		}}
		if err := p.Run(ctx, r); !errors.Is(err, stop) {
			t.Errorf("%s: %v", at, err)
		}
		d.want(d.to, fmt.Sprintf("a=%d bytes", groupBytes))
	}
	r := d.run(Request{Paths: []string{"a", "b", "c"}, Existing: Skip}) // does the rest
	d.want(d.to, fmt.Sprintf("a=%d bytes b=%d bytes c=c", groupBytes, groupBytes))
	if len(r.results) != 2 {
		t.Errorf("%v", r.results)
	}
}

// What was written has to be what is on the drive.
func TestDamagedDrive(t *testing.T) {
	d := newDrives(t)
	d.put(d.from, map[string]string{"a": "good", "b": "good"})
	p, err := d.plan(Request{Paths: []string{"a", "b"}, Move: true})
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	r.onStep = func(step, name string) {
		if step == Checking && name == "b" {
			if err := os.WriteFile(filepath.Join(d.to.Name(), ".dezkvm-2.part"), []byte("goof"), 0644); err != nil {
				t.Error(err)
			}
		}
	}
	if err := p.Run(context.Background(), r); err == nil || !strings.Contains(err.Error(), "b was not written correctly") {
		t.Errorf("%v", err)
	}
	d.want(d.to, "")
	d.want(d.from, "a=good b=good")
}

func TestUnreadableFile(t *testing.T) {
	d := newDrives(t)
	d.put(d.from, map[string]string{"a": "1", "b": "2", "c": "3"})
	p, err := d.plan(Request{Paths: []string{"a", "b", "c"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.from.Remove("b"); err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	if err := p.Run(context.Background(), r); err != nil || len(r.results) != 2 || len(r.problems) != 1 || r.problems[0] != "b: it does not exist any more" {
		t.Errorf("%v, %+v", err, r)
	}
	d.want(d.to, "a=1 c=3")
}

// A drive must not give access to the files of this host.
func TestLinksStayOnTheDrive(t *testing.T) {
	secret := t.TempDir()
	if err := os.WriteFile(filepath.Join(secret, "shadow"), []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}
	d := newDrives(t)
	d.put(d.from, map[string]string{"dir/a": "1"})
	for link, to := range map[string]string{"dir/file": secret + "/shadow", "dir/folder": secret, "out": secret, "inside": "dir/a"} {
		if err := os.Symlink(to, filepath.Join(d.from.Name(), link)); err != nil {
			t.Skip(err) // FAT has none, and Windows needs admin rights
		}
	}
	if err := os.Symlink(secret, filepath.Join(d.to.Name(), "trap")); err != nil {
		t.Fatal(err)
	}
	p, err := d.plan(Request{Paths: []string{"dir", "out", "inside"}})
	if err != nil || p.Files != 1 || p.Omissions != 4 {
		t.Fatalf("%+v, %v", p, err)
	}
	if _, err := d.plan(Request{Paths: []string{"out/shadow"}}); err == nil {
		t.Error("a file behind a link was accepted")
	}
	if _, err := d.plan(Request{Paths: []string{"dir"}, Folder: "trap"}); err == nil {
		t.Error("a folder behind a link was accepted as target")
	}
	d.run(Request{Paths: []string{"dir", "out", "inside"}})
	if entries, _ := os.ReadDir(secret); len(entries) != 1 {
		t.Errorf("something was written outside: %v", entries)
	}
}
