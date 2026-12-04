package processor

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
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

// injectJPEGExifOrientation вставляет минимальный APP1 EXIF-сегмент с тегом Orientation сразу после SOI.
func injectJPEGExifOrientation(jpg []byte, orientation uint16) []byte {
	var tiff bytes.Buffer
	// Little-endian TIFF header + 1 IFD entry (tag 0x0112, type SHORT=3, count=1, value=orientation)
	tiff.Write([]byte{'I', 'I'})
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(42))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, orientation)
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))

	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	var seg bytes.Buffer
	seg.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&seg, binary.BigEndian, uint16(len(payload)+2))
	seg.Write(payload)

	out := make([]byte, 0, len(jpg)+seg.Len())
	out = append(out, jpg[:2]...)
	out = append(out, seg.Bytes()...)
	out = append(out, jpg[2:]...)
	return out
}

func TestProcessImageResizeLossyWebPAndExifOrientation(t *testing.T) {
	// 1. JPEG 1200x600 для аватара -> lossy WebP 512x256
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, makeTestImage(1200, 600), &jpeg.Options{Quality: 90}); err != nil {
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

	// 2. EXIF Orientation = 6 (90° по часовой) поворачивает 200x100 JPEG в 100x200 WebP и удаляет EXIF
	var orientJpg bytes.Buffer
	if err := jpeg.Encode(&orientJpg, makeTestImage(200, 100), &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	withExif := injectJPEGExifOrientation(orientJpg.Bytes(), 6)
	resRot, err := ProcessImage(withExif, domain.PurposeAvatar)
	if err != nil {
		t.Fatalf("oriented jpeg failed: %v", err)
	}
	if resRot.Width != 100 || resRot.Height != 200 {
		t.Fatalf("expected rotated 100x200, got %dx%d", resRot.Width, resRot.Height)
	}
	if bytes.Contains(resRot.Data, []byte("Exif")) {
		t.Fatal("EXIF metadata must be stripped from output WebP")
	}

	// 3. WebP и GIF на вход тоже корректно перекодируются
	resWebp, err := ProcessImage(res.Data, domain.PurposeAvatar)
	if err != nil || resWebp.Width != 512 || resWebp.Height != 256 {
		t.Fatalf("webp re-encode failed: %+v err=%v", resWebp, err)
	}
	var gifBuf bytes.Buffer
	if err := gif.Encode(&gifBuf, makeTestImage(64, 48), nil); err != nil {
		t.Fatal(err)
	}
	resGif, err := ProcessImage(gifBuf.Bytes(), domain.PurposePublication)
	if err != nil || resGif.Width != 64 || resGif.Height != 48 {
		t.Fatalf("gif convert failed: %+v err=%v", resGif, err)
	}

	// 4. PNG 2400x1200 для публикации -> lossy WebP 1920x960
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

func TestProcessImageValidationAndBombs(t *testing.T) {
	// 1. Пустой файл -> 400 INVALID_MEDIA_TYPE
	if _, err := ProcessImage(nil, domain.PurposeAvatar); err == nil {
		t.Fatal("expected error on empty input")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.Reason != apperr.ReasonInvalidMediaType {
		t.Fatalf("empty input reason = %s, want %s", appErr.Reason, apperr.ReasonInvalidMediaType)
	}

	// 2. HTML вместо картинки -> 400 INVALID_MEDIA_TYPE
	if _, err := ProcessImage([]byte("<html><script>alert(1)</script></html>"), domain.PurposePublication); err == nil {
		t.Fatal("expected error on html input")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.Reason != apperr.ReasonInvalidMediaType {
		t.Fatalf("html input reason = %s, want %s", appErr.Reason, apperr.ReasonInvalidMediaType)
	}

	// 3. Битый PNG с валидными magic bytes -> 400 INVALID_MEDIA_TYPE
	corruptPNG := []byte("\x89PNG\r\n\x1a\nnot-a-valid-png-body")
	if _, err := ProcessImage(corruptPNG, domain.PurposeAvatar); err == nil {
		t.Fatal("expected error on corrupt png")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.Reason != apperr.ReasonInvalidMediaType {
		t.Fatalf("corrupt png reason = %s, want %s", appErr.Reason, apperr.ReasonInvalidMediaType)
	}

	// 4. Превышение лимита размера аватара (>5 МБ) и публикации (>10 МБ) -> 413 MEDIA_TOO_LARGE
	oversizedAv := make([]byte, MaxAvatarBytes+1)
	if _, err := ProcessImage(oversizedAv, domain.PurposeAvatar); err == nil {
		t.Fatal("expected error on oversized avatar")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.HTTPStatus != http.StatusRequestEntityTooLarge || appErr.Reason != apperr.ReasonMediaTooLarge {
		t.Fatalf("oversized avatar = %d %s, want 413 %s", appErr.HTTPStatus, appErr.Reason, apperr.ReasonMediaTooLarge)
	}

	oversizedPub := make([]byte, MaxPublicationBytes+1)
	if _, err := ProcessImage(oversizedPub, domain.PurposePublication); err == nil {
		t.Fatal("expected error on oversized pub")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.HTTPStatus != http.StatusRequestEntityTooLarge || appErr.Reason != apperr.ReasonMediaTooLarge {
		t.Fatalf("oversized pub = %d %s, want 413 %s", appErr.HTTPStatus, appErr.Reason, apperr.ReasonMediaTooLarge)
	}

	// 5. Decompression bomb: PNG с заголовком IHDR 9000x9000 отклоняется до декодирования пикселей (413)
	bombIHDR := make([]byte, 13)
	binary.BigEndian.PutUint32(bombIHDR[0:4], 9000)
	binary.BigEndian.PutUint32(bombIHDR[4:8], 9000)
	bombIHDR[8] = 8 // bit depth
	bombIHDR[9] = 2 // RGB
	var bomb bytes.Buffer
	bomb.Write([]byte("\x89PNG\r\n\x1a\n"))
	_ = binary.Write(&bomb, binary.BigEndian, uint32(len(bombIHDR)))
	bomb.Write([]byte("IHDR"))
	bomb.Write(bombIHDR)
	_ = binary.Write(&bomb, binary.BigEndian, uint32(0)) // CRC (DecodeConfig проверяет размеры)
	if _, err := ProcessImage(bomb.Bytes(), domain.PurposePublication); err == nil {
		t.Fatal("expected decompression bomb rejection")
	}
}
