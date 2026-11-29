package admin

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestBadgePNGRequiresTransparentArtwork(t *testing.T) {
	for _, tc := range []struct {
		name        string
		left, right uint8
		valid       bool
	}{
		{"transparent background", 0, 180, true},
		{"fully transparent", 0, 0, false},
		{"opaque background", 255, 255, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
			img.SetNRGBA(0, 0, color.NRGBA{A: tc.left})
			img.SetNRGBA(1, 0, color.NRGBA{R: 200, A: tc.right})
			var input bytes.Buffer
			if err := png.Encode(&input, img); err != nil {
				t.Fatal(err)
			}
			input.WriteString("trailing data")
			result, err := badgePNG(input.Bytes())
			if (err == nil) != tc.valid {
				t.Fatalf("validation returned %v", err)
			}
			if !tc.valid {
				return
			}
			if bytes.HasSuffix(result, []byte("trailing data")) {
				t.Fatal("trailing data retained")
			}
			decoded, err := png.Decode(bytes.NewReader(result))
			if err != nil {
				t.Fatal(err)
			}
			for x := 0; x < 2; x++ {
				_, _, _, want := img.At(x, 0).RGBA()
				_, _, _, got := decoded.At(x, 0).RGBA()
				if got != want {
					t.Fatalf("pixel %d alpha = %d, want %d", x, got, want)
				}
			}
		})
	}
}
