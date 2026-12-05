package handler

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/maltira/notely/pkg/apperr"
	mediav1 "github.com/maltira/notely/proto/gen/go/media/v1"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
)

const (
	maxUploadRequestBytes = 11 * 1024 * 1024
	maxAvatarUploadBytes  = 5 * 1024 * 1024
	maxPubUploadBytes     = 10 * 1024 * 1024
	minUploadTimeout      = 30 * time.Second
)

type MediaFileDTO struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	MimeType  string `json:"mime_type"`
	SizeBytes int64  `json:"size_bytes"`
	Purpose   string `json:"purpose"`
}

type MediaHandler struct {
	media   mediav1.MediaServiceClient
	timeout time.Duration
}

func NewMediaHandler(media mediav1.MediaServiceClient, timeout time.Duration) *MediaHandler {
	if timeout < minUploadTimeout {
		timeout = minUploadTimeout
	}
	return &MediaHandler{media: media, timeout: timeout}
}

func (h *MediaHandler) Upload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUploadRequestBytes)
	if err := c.Request.ParseMultipartForm(maxUploadRequestBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(c, apperr.PayloadTooLarge(apperr.ReasonMediaTooLarge, "Размер файла превышает допустимый лимит"))
			return
		}
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Ожидается multipart/form-data с полями file и purpose"))
		return
	}
	cleanupForm := func() {
		if c.Request.MultipartForm != nil {
			_ = c.Request.MultipartForm.RemoveAll()
			c.Request.MultipartForm = nil
		}
	}
	defer cleanupForm()

	purposeStr := strings.ToLower(strings.TrimSpace(c.PostForm("purpose")))
	var (
		purpose  mediav1.MediaPurpose
		maxBytes int64
	)
	switch purposeStr {
	case "avatar":
		purpose = mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR
		maxBytes = maxAvatarUploadBytes
	case "publication":
		purpose = mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION
		maxBytes = maxPubUploadBytes
	default:
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Поле purpose должно быть avatar или publication"))
		return
	}

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Необходимо передать файл в поле file"))
		return
	}
	defer file.Close()

	if header.Size > maxBytes {
		writeError(c, apperr.PayloadTooLarge(apperr.ReasonMediaTooLarge, fmt.Sprintf("Размер файла превышает допустимый лимит (%d МБ)", maxBytes/(1024*1024))))
		return
	}

	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(c, apperr.PayloadTooLarge(apperr.ReasonMediaTooLarge, fmt.Sprintf("Размер файла превышает допустимый лимит (%d МБ)", maxBytes/(1024*1024))))
			return
		}
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Не удалось прочитать загруженный файл"))
		return
	}
	if int64(len(data)) > maxBytes {
		writeError(c, apperr.PayloadTooLarge(apperr.ReasonMediaTooLarge, fmt.Sprintf("Размер файла превышает допустимый лимит (%d МБ)", maxBytes/(1024*1024))))
		return
	}
	if len(data) == 0 {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidMediaType, "Файл изображения пустой"))
		return
	}

	filename := header.Filename
	_ = file.Close()
	// освобождаем multipart-буфер до gRPC-вызова, чтобы не держать две копии файла в RAM
	cleanupForm()

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.media.UploadMedia(ctx, &mediav1.UploadMediaRequest{
		OwnerId:  c.GetString(middleware.CtxUserID),
		Purpose:  purpose,
		Filename: filename,
		Content:  data,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	f := resp.GetFile()
	c.JSON(http.StatusCreated, gin.H{
		"media": MediaFileDTO{
			ID:        f.GetId(),
			URL:       f.GetUrl(),
			MimeType:  f.GetMimeType(),
			SizeBytes: f.GetSizeBytes(),
			Purpose:   mapMediaPurpose(f.GetPurpose()),
		},
	})
}

func mapMediaPurpose(p mediav1.MediaPurpose) string {
	switch p {
	case mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR:
		return "avatar"
	case mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION:
		return "publication"
	default:
		return ""
	}
}
