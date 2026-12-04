package grpc

import (
	"context"
	"math"

	"github.com/maltira/notely/pkg/apperr"
	commonv1 "github.com/maltira/notely/proto/gen/go/common/v1"
	publicationv1 "github.com/maltira/notely/proto/gen/go/publication/v1"
	"github.com/maltira/notely/services/publication-service/internal/domain"
	"github.com/maltira/notely/services/publication-service/internal/service"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Server struct {
	publicationv1.UnimplementedPublicationServiceServer
	svc *service.PublicationService
}

func NewServer(svc *service.PublicationService) *Server {
	return &Server{svc: svc}
}

func (s *Server) CreatePublication(ctx context.Context, req *publicationv1.CreatePublicationRequest) (*publicationv1.CreatePublicationResponse, error) {
	pub, err := s.svc.CreatePublication(ctx, service.CreateInput{
		UserID:      req.GetUserId(),
		Title:       req.GetTitle(),
		ContentJSON: req.GetContentJson(),
		IsDraft:     req.GetIsDraft(),
		Categories:  req.GetCategories(),
		MediaIDs:    req.GetMediaIds(),
	})
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.CreatePublicationResponse{Publication: toProtoPub(pub)}, nil
}

func (s *Server) UpdatePublication(ctx context.Context, req *publicationv1.UpdatePublicationRequest) (*publicationv1.UpdatePublicationResponse, error) {
	pub, detached, err := s.svc.UpdatePublication(ctx, service.UpdateInput{
		ID:                req.GetId(),
		ActorID:           req.GetActorId(),
		IsAdmin:           req.GetIsAdmin(),
		Title:             req.Title,
		ContentJSON:       req.ContentJson,
		HasContent:        req.ContentJson != nil,
		IsDraft:           req.IsDraft,
		ReplaceCategories: req.GetReplaceCategories(),
		Categories:        req.GetCategories(),
		ReplaceMedia:      req.GetReplaceMedia(),
		MediaIDs:          req.GetMediaIds(),
		IsAutosave:        req.GetIsAutosave(),
	})
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.UpdatePublicationResponse{
		Publication:      toProtoPub(pub),
		DetachedMediaIds: detached,
	}, nil
}

func (s *Server) DeletePublication(ctx context.Context, req *publicationv1.DeletePublicationRequest) (*publicationv1.DeletePublicationResponse, error) {
	if err := s.svc.DeletePublication(ctx, req.GetId(), req.GetActorId(), req.GetIsAdmin()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.DeletePublicationResponse{}, nil
}

func (s *Server) GetPublication(ctx context.Context, req *publicationv1.GetPublicationRequest) (*publicationv1.GetPublicationResponse, error) {
	pub, err := s.svc.GetPublication(ctx, req.GetId(), req.ViewerId, req.GetIsAdmin())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.GetPublicationResponse{Publication: toProtoPub(pub)}, nil
}

func (s *Server) ListPublications(ctx context.Context, req *publicationv1.ListPublicationsRequest) (*publicationv1.ListPublicationsResponse, error) {
	page, limit := extractPagination(req.GetPagination())
	pubs, total, err := s.svc.ListPublications(ctx, domain.ListFilter{
		Page:         page,
		Limit:        limit,
		Search:       req.GetSearch(),
		CategoryID:   req.GetCategoryId(),
		CategoryName: req.GetCategoryName(),
	})
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.ListPublicationsResponse{
		Publications: toProtoPubs(pubs),
		Pagination:   buildPagination(page, limit, total),
	}, nil
}

func (s *Server) ListPublicationsByAuthors(ctx context.Context, req *publicationv1.ListPublicationsByAuthorsRequest) (*publicationv1.ListPublicationsByAuthorsResponse, error) {
	page, limit := extractPagination(req.GetPagination())
	pubs, total, err := s.svc.ListPublicationsByAuthors(ctx, req.GetAuthorIds(), page, limit, req.GetSearch())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.ListPublicationsByAuthorsResponse{
		Publications: toProtoPubs(pubs),
		Pagination:   buildPagination(page, limit, total),
	}, nil
}

func (s *Server) ListPublicationsByUser(ctx context.Context, req *publicationv1.ListPublicationsByUserRequest) (*publicationv1.ListPublicationsByUserResponse, error) {
	page, limit := extractPagination(req.GetPagination())
	pubs, total, err := s.svc.ListPublicationsByUser(ctx, req.GetUserId(), req.GetIsDraft(), page, limit, req.GetSearch())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.ListPublicationsByUserResponse{
		Publications: toProtoPubs(pubs),
		Pagination:   buildPagination(page, limit, total),
	}, nil
}

func (s *Server) ListCategories(ctx context.Context, req *publicationv1.ListCategoriesRequest) (*publicationv1.ListCategoriesResponse, error) {
	groups, err := s.svc.ListCategories(ctx, req.GetSearch())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	out := make([]*publicationv1.CategoryGroup, 0, len(groups))
	for _, g := range groups {
		cats := make([]*publicationv1.Category, 0, len(g.Categories))
		for _, c := range g.Categories {
			cats = append(cats, &publicationv1.Category{
				Id:                c.ID,
				Name:              c.Name,
				PublicationsCount: c.PublicationsCount,
			})
		}
		out = append(out, &publicationv1.CategoryGroup{
			Letter:     g.Letter,
			Categories: cats,
		})
	}
	return &publicationv1.ListCategoriesResponse{Groups: out}, nil
}

func (s *Server) SetFavorite(ctx context.Context, req *publicationv1.SetFavoriteRequest) (*publicationv1.SetFavoriteResponse, error) {
	isFav, count, err := s.svc.SetFavorite(ctx, req.GetUserId(), req.GetPublicationId(), req.GetIsFavorite())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.SetFavoriteResponse{
		IsFavorite:     isFav,
		FavoritesCount: count,
	}, nil
}

func (s *Server) CheckFavoritesBatch(ctx context.Context, req *publicationv1.CheckFavoritesBatchRequest) (*publicationv1.CheckFavoritesBatchResponse, error) {
	favs, err := s.svc.CheckFavoritesBatch(ctx, req.GetUserId(), req.GetPublicationIds())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.CheckFavoritesBatchResponse{Favorites: favs}, nil
}

func (s *Server) ListFavorites(ctx context.Context, req *publicationv1.ListFavoritesRequest) (*publicationv1.ListFavoritesResponse, error) {
	page, limit := extractPagination(req.GetPagination())
	pubs, total, err := s.svc.ListFavorites(ctx, req.GetUserId(), page, limit, req.GetSearch())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &publicationv1.ListFavoritesResponse{
		Publications: toProtoPubs(pubs),
		Pagination:   buildPagination(page, limit, total),
	}, nil
}

func extractPagination(p *commonv1.PaginationRequest) (int, int) {
	page, limit := 1, 20
	if p != nil {
		if p.GetPage() > 0 {
			page = int(p.GetPage())
		}
		if p.GetLimit() > 0 && p.GetLimit() <= 100 {
			limit = int(p.GetLimit())
		}
	}
	return page, limit
}

func buildPagination(page, limit int, total int64) *commonv1.PaginationResponse {
	return &commonv1.PaginationResponse{
		Page:       int32(page),
		Limit:      int32(limit),
		Total:      total,
		TotalPages: int32(math.Ceil(float64(total) / float64(limit))),
	}
}

func toProtoPub(p *domain.Publication) *publicationv1.Publication {
	cats := make([]*publicationv1.PublicationCategory, 0, len(p.Categories))
	for _, c := range p.Categories {
		cats = append(cats, &publicationv1.PublicationCategory{
			CategoryId:   c.CategoryID,
			Name:         c.Name,
			DisplayOrder: c.DisplayOrder,
		})
	}
	return &publicationv1.Publication{
		Id:             p.ID,
		UserId:         p.UserID,
		Title:          p.Title,
		ContentJson:    p.ContentJSON,
		PlainText:      p.PlainText,
		IsDraft:        p.IsDraft,
		FavoritesCount: p.FavoritesCount,
		MediaIds:       p.MediaIDs,
		Categories:     cats,
		CreatedAt:      timestamppb.New(p.CreatedAt),
		UpdatedAt:      timestamppb.New(p.UpdatedAt),
	}
}

func toProtoPubs(pubs []domain.Publication) []*publicationv1.Publication {
	out := make([]*publicationv1.Publication, 0, len(pubs))
	for i := range pubs {
		out = append(out, toProtoPub(&pubs[i]))
	}
	return out
}
