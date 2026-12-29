package thumbnails

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// atom is a part of an MP4 file.
func atom(name string, parts ...[]byte) []byte {
	data := bytes.Join(parts, nil)
	return append(append(binary.BigEndian.AppendUint32(nil, uint32(len(data)+8)), name...), data...)
}

// The covers of the songs are shown by the file list and the music player.
func TestCoverOfM4A(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 60, 40))
	for i := range picture.Pix {
		picture.Pix[i] = 200
	}
	picture.Set(1, 1, color.Black)
	var cover bytes.Buffer
	if err := jpeg.Encode(&cover, picture, nil); err != nil {
		t.Fatal(err)
	}
	list := atom("ilst", atom("covr", atom("data", []byte{0, 0, 0, 13, 0, 0, 0, 0}, cover.Bytes())))
	song := append(atom("ftyp", []byte("M4A \x00\x00\x00\x00M4A ")), atom("moov", atom("udta", atom("meta", make([]byte, 4), list)))...)

	dir := t.TempDir()
	for name, data := range map[string][]byte{"song.m4a": song, "cut.m4a": song[:len(song)-cover.Len()/2], "plain.opus": []byte("OggS but nothing more")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	handler := NewRenderHandler(filepath.Join(dir, "cache"))
	made, err := handler.Get("device", "song.m4a", filepath.Join(dir, "song.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(made)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if size, _, err := image.DecodeConfig(f); err != nil || size.Width != 480 || size.Height != 480 {
		t.Error("the cover is", size.Width, "by", size.Height, err)
	}
	for _, name := range []string{"cut.m4a", "plain.opus"} {
		if _, err := handler.Get("device", name, filepath.Join(dir, name)); err == nil {
			t.Error(name, "has a cover")
		}
	}
}
