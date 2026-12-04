package grpc

import (
	"context"

	"github.com/maltira/notely/pkg/apperr"
	mediav1 "github.com/maltira/notely/proto/gen/go/media/v1"
	"github.com/maltira/notely/services/media-service/internal/domain"
	"github.com/maltira/notely/services/media-service/internal/service"
)

type Server struct {
	mediav1.UnimplementedMediaServiceServer
	svc *service.MediaService
}

type InternalServer struct {
	mediav1.UnimplementedMediaInternalServiceServer
	svc *service.MediaService
}

func NewServer(svc *service.MediaService) *Server {
	return &Server{svc: svc}
}

func NewInternalServer(svc *service.MediaService) *InternalServer {
	return &InternalServer{svc: svc}
}

func (s *Server) UploadMedia(ctx context.Context, req *mediav1.UploadMediaRequest) (*mediav1.UploadMediaResponse, error) {
	purpose, ok := fromProtoPurpose(req.GetPurpose())
	if !ok {
		return nil, apperr.ToGRPC(apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите назначение файла: avatar или publication"))
	}
	file, err := s.svc.UploadMedia(ctx, req.GetOwnerId(), purpose, req.GetContent())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &mediav1.UploadMediaResponse{
		File: &mediav1.MediaFile{
			Id:        file.ID,
			Url:       file.URL,
			MimeType:  file.MimeType,
			SizeBytes: file.SizeBytes,
			Purpose:   toProtoPurpose(file.Purpose),
		},
	}, nil
}

func (s *InternalServer) AttachMedia(ctx context.Context, req *mediav1.AttachMediaRequest) (*mediav1.AttachMediaResponse, error) {
	purpose, ok := fromProtoPurpose(req.GetPurpose())
	if !ok {
		return nil, apperr.ToGRPC(apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите назначение файла: avatar или publication"))
	}
	urls, err := s.svc.AttachMedia(ctx, req.GetOwnerId(), req.GetEntityOwnerId(), req.GetEntityId(), purpose, req.GetMediaIds())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &mediav1.AttachMediaResponse{Urls: urls}, nil
}

func (s *InternalServer) DetachMedia(ctx context.Context, req *mediav1.DetachMediaRequest) (*mediav1.DetachMediaResponse, error) {
	purpose, ok := fromProtoPurpose(req.GetPurpose())
	if !ok {
		return nil, apperr.ToGRPC(apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите назначение файла: avatar или publication"))
	}
	if err := s.svc.DetachMedia(ctx, req.GetOwnerId(), req.GetEntityId(), purpose, req.GetMediaIds()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &mediav1.DetachMediaResponse{}, nil
}

func (s *InternalServer) DeleteMedia(ctx context.Context, req *mediav1.DeleteMediaRequest) (*mediav1.DeleteMediaResponse, error) {
	if err := s.svc.DeleteMedia(ctx, req.GetOwnerId(), req.GetMediaId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &mediav1.DeleteMediaResponse{}, nil
}

func fromProtoPurpose(p mediav1.MediaPurpose) (domain.Purpose, bool) {
	switch p {
	case mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR:
		return domain.PurposeAvatar, true
	case mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION:
		return domain.PurposePublication, true
	default:
		return "", false
	}
}

func toProtoPurpose(p domain.Purpose) mediav1.MediaPurpose {
	switch p {
	case domain.PurposeAvatar:
		return mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR
	case domain.PurposePublication:
		return mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION
	default:
		return mediav1.MediaPurpose_MEDIA_PURPOSE_UNSPECIFIED
	}
}
