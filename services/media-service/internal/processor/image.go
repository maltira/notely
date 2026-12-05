package processor

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"

	"github.com/chai2010/webp"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/services/media-service/internal/domain"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	MaxAvatarBytes      = 5 * 1024 * 1024
	MaxPublicationBytes = 10 * 1024 * 1024

	MaxAvatarDimension      = 512
	MaxPublicationDimension = 1920

	maxInputDimension = 8192
	maxInputPixels    = 20_000_000
	maxDecodedBytes   = 96 * 1024 * 1024
	webpQuality       = 82
)

type ProcessedImage struct {
	Data      []byte
	MimeType  string
	SizeBytes int64
	Width     int
	Height    int
}

// ProcessImage проверяет magic bytes и лимиты изображения, защищает от decompression bomb и OOM,
// применяет EXIF Orientation, масштабирует под целевые габариты и перекодирует в lossy WebP без метаданных.
func ProcessImage(raw []byte, purpose domain.Purpose) (*ProcessedImage, error) {
	if len(raw) == 0 {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidMediaType, "Файл изображения пустой")
	}

	var maxBytes, maxDim int
	switch purpose {
	case domain.PurposeAvatar:
		maxBytes = MaxAvatarBytes
		maxDim = MaxAvatarDimension
	case domain.PurposePublication:
		maxBytes = MaxPublicationBytes
		maxDim = MaxPublicationDimension
	default:
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректное назначение медиафайла")
	}

	if len(raw) > maxBytes {
		return nil, apperr.PayloadTooLarge(
			apperr.ReasonMediaTooLarge,
			fmt.Sprintf("Размер файла превышает допустимый лимит (%d МБ)", maxBytes/(1024*1024)),
		)
	}

	if !isAllowedImageMagic(raw) {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidMediaType, "Поддерживаются только изображения JPEG, PNG, WebP и GIF")
	}

	// сначала читаем только заголовок для защиты от decompression bomb и 16-bit OOM
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidMediaType, "Повреждённый или неподдерживаемый файл изображения")
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	estimatedRAM := pixels * bytesPerPixel(cfg.ColorModel)
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxInputDimension || cfg.Height > maxInputDimension || pixels > maxInputPixels || estimatedRAM > maxDecodedBytes {
		return nil, apperr.PayloadTooLarge(apperr.ReasonMediaTooLarge, "Слишком большое разрешение изображения")
	}

	orient := 1
	if format == "jpeg" {
		orient = readJPEGExifOrientation(raw)
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidMediaType, "Не удалось декодировать изображение")
	}

	nrgba := toNRGBA(img)
	if orient != 1 {
		nrgba = applyOrientation(nrgba, orient)
	}
	resized := resizeIfNeeded(nrgba, maxDim)
	b := resized.Bounds()

	var out bytes.Buffer
	if err := webp.Encode(&out, resized, &webp.Options{Lossless: false, Quality: webpQuality}); err != nil {
		return nil, apperr.Internal("Не удалось закодировать изображение в WebP", err)
	}

	data := out.Bytes()
	if len(data) > maxBytes {
		return nil, apperr.PayloadTooLarge(apperr.ReasonMediaTooLarge, "Итоговый размер изображения превышает допустимый лимит")
	}
	return &ProcessedImage{
		Data:      data,
		MimeType:  "image/webp",
		SizeBytes: int64(len(data)),
		Width:     b.Dx(),
		Height:    b.Dy(),
	}, nil
}

func bytesPerPixel(cm color.Model) int64 {
	switch cm {
	case color.RGBA64Model, color.NRGBA64Model:
		return 8
	case color.Gray16Model:
		return 2
	default:
		return 4
	}
}

func isAllowedImageMagic(data []byte) bool {
	if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return true
	}
	detected := http.DetectContentType(data)
	switch detected {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func toNRGBA(src image.Image) *image.NRGBA {
	b := src.Bounds()
	if nrgba, ok := src.(*image.NRGBA); ok && b.Min == (image.Point{}) {
		return nrgba
	}
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Copy(dst, image.Point{}, src, b, draw.Src, nil)
	return dst
}

func resizeIfNeeded(src *image.NRGBA, maxDim int) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxDim && h <= maxDim {
		return src
	}

	var newW, newH int
	if w >= h {
		newW = maxDim
		newH = max(1, h*maxDim/w)
	} else {
		newH = maxDim
		newW = max(1, w*maxDim/h)
	}

	dst := image.NewNRGBA(image.Rect(0, 0, newW, newH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	return dst
}
