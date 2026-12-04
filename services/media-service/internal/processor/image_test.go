package processor

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/services/media-service/internal/domain"
	"golang.org/x/image/webp"
)

func makeTestImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 120, A: 255})
		}
	}
	return img
}

func TestProcessImageResizeAndWebPConversion(t *testing.T) {
	// 1. JPEG 1200x600 для аватара -> WebP 512x256
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, makeTestImage(1200, 600), &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	res, err := ProcessImage(jpgBuf.Bytes(), domain.PurposeAvatar)
	if err != nil {
		t.Fatalf("avatar jpeg failed: %v", err)
	}
	if res.MimeType != "image/webp" || res.Width != 512 || res.Height != 256 {
		t.Fatalf("unexpected avatar result: mime=%s %dx%d", res.MimeType, res.Width, res.Height)
	}
	decoded, err := webp.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatalf("output is not valid webp: %v", err)
	}
	if decoded.Bounds().Dx() != 512 || decoded.Bounds().Dy() != 256 {
		t.Fatalf("decoded webp bounds = %v, want 512x256", decoded.Bounds())
	}

	// 2. WebP на вход тоже валидно перекодируется без апскейла
	resWebp, err := ProcessImage(res.Data, domain.PurposeAvatar)
	if err != nil {
		t.Fatalf("webp input failed: %v", err)
	}
	if resWebp.Width != 512 || resWebp.Height != 256 {
		t.Fatalf("unexpected webp re-encode dims: %dx%d", resWebp.Width, resWebp.Height)
	}

	// 3. PNG 2400x1200 для публикации -> WebP 1920x960
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, makeTestImage(2400, 1200)); err != nil {
		t.Fatal(err)
	}
	resPub, err := ProcessImage(pngBuf.Bytes(), domain.PurposePublication)
	if err != nil {
		t.Fatalf("publication png failed: %v", err)
	}
	if resPub.Width != 1920 || resPub.Height != 960 || resPub.SizeBytes == 0 {
		t.Fatalf("unexpected publication result: %dx%d size=%d", resPub.Width, resPub.Height, resPub.SizeBytes)
	}
}

func TestProcessImageValidationErrors(t *testing.T) {
	// 1. Пустой файл -> INVALID_MEDIA_TYPE
	if _, err := ProcessImage(nil, domain.PurposeAvatar); err == nil {
		t.Fatal("expected error on empty input")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.Reason != apperr.ReasonInvalidMediaType {
		t.Fatalf("empty input reason = %s, want %s", appErr.Reason, apperr.ReasonInvalidMediaType)
	}

	// 2. HTML/текст вместо картинки -> INVALID_MEDIA_TYPE
	if _, err := ProcessImage([]byte("<html><script>alert(1)</script></html>"), domain.PurposePublication); err == nil {
		t.Fatal("expected error on html input")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.Reason != apperr.ReasonInvalidMediaType {
		t.Fatalf("html input reason = %s, want %s", appErr.Reason, apperr.ReasonInvalidMediaType)
	}

	// 3. Превышение лимита размера аватара (>5 МБ) -> MEDIA_TOO_LARGE
	oversized := make([]byte, MaxAvatarBytes+1)
	if _, err := ProcessImage(oversized, domain.PurposeAvatar); err == nil {
		t.Fatal("expected error on oversized avatar")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.Reason != apperr.ReasonMediaTooLarge {
		t.Fatalf("oversized reason = %s, want %s", appErr.Reason, apperr.ReasonMediaTooLarge)
	}
}
