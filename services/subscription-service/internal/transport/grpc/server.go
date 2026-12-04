package grpc

import (
	"context"
	"math"

	"github.com/maltira/notely/pkg/apperr"
	commonv1 "github.com/maltira/notely/proto/gen/go/common/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/subscription-service/internal/domain"
	"github.com/maltira/notely/services/subscription-service/internal/service"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Server struct {
	subscriptionv1.UnimplementedSubscriptionServiceServer
	svc *service.SubscriptionService
}

type InternalServer struct {
	subscriptionv1.UnimplementedSubscriptionInternalServiceServer
	svc *service.SubscriptionService
}

func NewServer(svc *service.SubscriptionService) *Server {
	return &Server{svc: svc}
}

func NewInternalServer(svc *service.SubscriptionService) *InternalServer {
	return &InternalServer{svc: svc}
}

func (s *Server) Subscribe(ctx context.Context, req *subscriptionv1.SubscribeRequest) (*subscriptionv1.SubscribeResponse, error) {
	if err := s.svc.Subscribe(ctx, req.GetUserId(), req.GetTargetId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &subscriptionv1.SubscribeResponse{}, nil
}

func (s *Server) Unsubscribe(ctx context.Context, req *subscriptionv1.UnsubscribeRequest) (*subscriptionv1.UnsubscribeResponse, error) {
	if err := s.svc.Unsubscribe(ctx, req.GetUserId(), req.GetTargetId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &subscriptionv1.UnsubscribeResponse{}, nil
}

func (s *Server) ListSubscriptions(ctx context.Context, req *subscriptionv1.ListSubscriptionsRequest) (*subscriptionv1.ListSubscriptionsResponse, error) {
	page, limit := extractPagination(req.GetPagination())
	items, total, err := s.svc.ListSubscriptions(ctx, req.GetUserId(), page, limit)
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &subscriptionv1.ListSubscriptionsResponse{
		Items:      toProtoItems(items),
		Pagination: buildPagination(page, limit, total),
	}, nil
}

func (s *Server) ListSubscribers(ctx context.Context, req *subscriptionv1.ListSubscribersRequest) (*subscriptionv1.ListSubscribersResponse, error) {
	page, limit := extractPagination(req.GetPagination())
	items, total, err := s.svc.ListSubscribers(ctx, req.GetUserId(), page, limit)
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &subscriptionv1.ListSubscribersResponse{
		Items:      toProtoItems(items),
		Pagination: buildPagination(page, limit, total),
	}, nil
}

func (s *Server) CheckBatchSubscribed(ctx context.Context, req *subscriptionv1.CheckBatchSubscribedRequest) (*subscriptionv1.CheckBatchSubscribedResponse, error) {
	res, err := s.svc.CheckBatchSubscribed(ctx, req.GetUserId(), req.GetTargetIds())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &subscriptionv1.CheckBatchSubscribedResponse{Subscribed: res}, nil
}

func (s *Server) GetStats(ctx context.Context, req *subscriptionv1.GetStatsRequest) (*subscriptionv1.GetStatsResponse, error) {
	st, err := s.svc.GetStats(ctx, req.GetUserId())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &subscriptionv1.GetStatsResponse{
		FollowersCount: st.FollowersCount,
		FollowingCount: st.FollowingCount,
	}, nil
}

func (s *InternalServer) GetFollowingIDs(ctx context.Context, req *subscriptionv1.GetFollowingIDsRequest) (*subscriptionv1.GetFollowingIDsResponse, error) {
	ids, nextCursor, hasMore, err := s.svc.GetFollowingIDs(ctx, req.GetUserId(), req.GetCursor(), int(req.GetLimit()))
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &subscriptionv1.GetFollowingIDsResponse{
		TargetIds:  ids,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

func (s *InternalServer) GetSubscriberIDs(ctx context.Context, req *subscriptionv1.GetSubscriberIDsRequest) (*subscriptionv1.GetSubscriberIDsResponse, error) {
	ids, nextCursor, hasMore, err := s.svc.GetSubscriberIDs(ctx, req.GetAuthorId(), req.GetCursor(), int(req.GetLimit()))
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &subscriptionv1.GetSubscriberIDsResponse{
		SubscriberIds: ids,
		NextCursor:    nextCursor,
		HasMore:       hasMore,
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

func toProtoItems(items []domain.Subscription) []*subscriptionv1.SubscriptionItem {
	out := make([]*subscriptionv1.SubscriptionItem, 0, len(items))
	for _, it := range items {
		out = append(out, &subscriptionv1.SubscriptionItem{
			UserId:    it.UserID,
			TargetId:  it.TargetID,
			CreatedAt: timestamppb.New(it.CreatedAt),
		})
	}
	return out
}
