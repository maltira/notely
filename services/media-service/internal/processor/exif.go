package processor

import (
	"bytes"
	"encoding/binary"
	"image"
)

// readJPEGExifOrientation извлекает значение тега EXIF Orientation (0x0112) из JPEG-заголовка.
// При отсутствии EXIF или неподдерживаемом формате возвращает 1 (без поворота).
func readJPEGExifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}

	pos := 2
	for pos+4 <= len(data) {
		if data[pos] != 0xFF {
			return 1
		}
		// пропускаем возможные fill-байты 0xFF
		for pos < len(data) && data[pos] == 0xFF {
			pos++
		}
		if pos >= len(data) {
			return 1
		}
		marker := data[pos]
		pos++

		// SOS (0xDA) или EOI (0xD9) означают конец заголовков
		if marker == 0xDA || marker == 0xD9 {
			return 1
		}
		if pos+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(data) {
			return 1
		}

		// APP1 (0xE1) с префиксом "Exif\x00\x00"
		if marker == 0xE1 && segLen > 8 {
			payload := data[pos+2 : pos+segLen]
			if bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
				if orient := parseTIFFOrientation(payload[6:]); orient >= 1 && orient <= 8 {
					return orient
				}
			}
		}
		pos += segLen
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch {
	case tiff[0] == 'I' && tiff[1] == 'I':
		order = binary.LittleEndian
	case tiff[0] == 'M' && tiff[1] == 'M':
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 1
	}
	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > len(tiff) {
		return 1
	}
	count := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	entryPos := ifdOffset + 2
	for i := 0; i < count && entryPos+12 <= len(tiff); i++ {
		tag := order.Uint16(tiff[entryPos : entryPos+2])
		if tag == 0x0112 {
			// тип SHORT (3), количество 1
			valType := order.Uint16(tiff[entryPos+2 : entryPos+4])
			valCount := order.Uint32(tiff[entryPos+4 : entryPos+8])
			if valType == 3 && valCount == 1 {
				return int(order.Uint16(tiff[entryPos+8 : entryPos+10]))
			}
			return 1
		}
		entryPos += 12
	}
	return 1
}

// applyOrientation применяет трансформацию EXIF Orientation (1..8) к изображению.
func applyOrientation(src *image.NRGBA, orient int) *image.NRGBA {
	if orient <= 1 || orient > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()

	var dst *image.NRGBA
	if orient >= 5 && orient <= 8 {
		dst = image.NewNRGBA(image.Rect(0, 0, h, w))
	} else {
		dst = image.NewNRGBA(image.Rect(0, 0, w, h))
	}

	for y := range h {
		for x := range w {
			var dx, dy int
			switch orient {
			case 2: // горизонтальное отражение
				dx, dy = w-1-x, y
			case 3: // поворот на 180°
				dx, dy = w-1-x, h-1-y
			case 4: // вертикальное отражение
				dx, dy = x, h-1-y
			case 5: // транспонирование
				dx, dy = y, x
			case 6: // поворот на 90° по часовой
				dx, dy = h-1-y, x
			case 7: // поперечное отражение
				dx, dy = h-1-y, w-1-x
			case 8: // поворот на 270° по часовой (90° против)
				dx, dy = y, w-1-x
			}
			si := src.PixOffset(b.Min.X+x, b.Min.Y+y)
			di := dst.PixOffset(dx, dy)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}
