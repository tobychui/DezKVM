package agents

/*
	pictures.go - makes pictures of the screen small enough for an agent
*/

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"

	"github.com/nfnt/resize"
)

const (
	// No Claude model shrinks a picture of this size, so the agent sees the
	// same pixels that it names.
	maxWidth  = 1280
	maxHeight = 720

	jpegQuality = 85
)

// fit returns the size after shrinking into 1280x720.
func fit(size image.Point) image.Point {
	w, h := size.X, size.Y
	if w > maxWidth {
		w, h = maxWidth, (h*maxWidth+w/2)/w
	}
	if h > maxHeight {
		w, h = (w*maxHeight+h/2)/h, maxHeight
	}
	return image.Pt(max(w, 1), max(h, 1))
}

func encode(img image.Image) ([]byte, error) {
	if size := fit(img.Bounds().Size()); size != img.Bounds().Size() {
		img = resize.Resize(uint(size.X), uint(size.Y), img, resize.Bilinear)
	}
	var b bytes.Buffer
	err := jpeg.Encode(&b, img, &jpeg.Options{Quality: jpegQuality})
	return b.Bytes(), err
}

// cut returns a part of the picture. The part is given in pixels of the shrunk
// picture and comes in the full detail of the original.
func cut(img image.Image, part image.Rectangle) (image.Image, error) {
	b := img.Bounds()
	size := fit(b.Size())
	part = part.Intersect(image.Rectangle{Max: size})
	if part.Dx() < 8 || part.Dy() < 8 {
		return nil, fmt.Errorf("this part is too small or not on the screen, which has %d x %d pixels", size.X, size.Y)
	}
	inFull := image.Rect(part.Min.X*b.Dx()/size.X, part.Min.Y*b.Dy()/size.Y, part.Max.X*b.Dx()/size.X, part.Max.Y*b.Dy()/size.Y).Add(b.Min)
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return nil, errors.New("this picture cannot be cut")
	}
	return sub.SubImage(inFull), nil
}
