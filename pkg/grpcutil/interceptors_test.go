package grpcutil

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/maltira/notely/pkg/logger"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestUnaryServerInterceptorExtractsRequestID(t *testing.T) {
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	interceptor := UnaryServerInterceptor(log)

	inCtx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(MetadataRequestID, "req-abc"))
	var gotReqID string

	_, err := interceptor(inCtx, nil, &grpc.UnaryServerInfo{FullMethod: "/test/Ping"}, func(ctx context.Context, _ any) (any, error) {
		gotReqID = logger.RequestIDFromContext(ctx)
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotReqID != "req-abc" {
		t.Fatalf("request id = %q, want req-abc", gotReqID)
	}
}

func TestUnaryServerInterceptorRecoversPanic(t *testing.T) {
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	interceptor := UnaryServerInterceptor(log)

	_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/test/Boom"}, func(context.Context, any) (any, error) {
		panic("boom")
	})
	st, _ := status.FromError(err)
	if st.Code() != codes.Internal {
		t.Fatalf("code = %v, want Internal", st.Code())
	}
}
