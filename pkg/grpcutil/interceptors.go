package grpcutil

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/logger"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	MetadataRequestID = "x-request-id"
	MetadataUserID    = "x-user-id"
	MetadataSessionID = "x-session-id"
	MetadataClientIP  = "x-client-ip"
)

// UnaryServerInterceptor извлекает или генерирует x-request-id, ловит паники и логирует gRPC-вызовы.
func UnaryServerInterceptor(log *slog.Logger) grpc.UnaryServerInterceptor {
	if log == nil {
		log = slog.Default()
	}

	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		start := time.Now()

		reqID := extractRequestID(ctx)
		if reqID == "" {
			reqID = uuid.NewString()
		}
		ctx = logger.WithRequestID(ctx, reqID)
		_ = grpc.SetHeader(ctx, metadata.Pairs(MetadataRequestID, reqID))

		defer func() {
			if r := recover(); r != nil {
				logger.FromContext(ctx, log).Error("grpc handler panic recovered",
					slog.String("method", info.FullMethod),
					slog.Any("panic", r),
					slog.String("stack", string(debug.Stack())),
				)
				err = status.Error(codes.Internal, "Внутренняя ошибка сервера")
			}

			duration := time.Since(start)
			st, _ := status.FromError(err)
			logEntry := logger.FromContext(ctx, log)

			attrs := []any{
				slog.String("method", info.FullMethod),
				slog.String("code", st.Code().String()),
				slog.Duration("duration", duration),
			}
			if err != nil {
				attrs = append(attrs, slog.String("error", st.Message()))
				if st.Code() == codes.Internal || st.Code() == codes.Unavailable {
					logEntry.Error("grpc call failed", attrs...)
				} else {
					logEntry.Warn("grpc call returned error", attrs...)
				}
				return
			}
			logEntry.Info("grpc call completed", attrs...)
		}()

		return handler(ctx, req)
	}
}

// UnaryClientInterceptor пробрасывает x-request-id из контекста в outgoing gRPC metadata.
func UnaryClientInterceptor() grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if reqID := logger.RequestIDFromContext(ctx); reqID != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, MetadataRequestID, reqID)
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

func extractRequestID(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	vals := md.Get(MetadataRequestID)
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}
