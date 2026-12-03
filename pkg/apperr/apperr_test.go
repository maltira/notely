package apperr

import (
	"errors"
	"net/http"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRoundTripGRPCAndHTTP(t *testing.T) {
	orig := PermissionDenied(ReasonUserBlocked, "Пользователь заблокирован")

	grpcErr := ToGRPC(orig)
	st, ok := status.FromError(grpcErr)
	if !ok {
		t.Fatalf("expected grpc status error, got %v", grpcErr)
	}
	if st.Code() != codes.PermissionDenied {
		t.Fatalf("grpc code = %v, want PermissionDenied", st.Code())
	}

	code, resp := ToHTTPResponse(grpcErr, "req-42")
	if code != http.StatusForbidden {
		t.Fatalf("http code = %d, want 403", code)
	}
	if resp.Reason != ReasonUserBlocked || resp.Error != "Пользователь заблокирован" || resp.RequestID != "req-42" {
		t.Fatalf("unexpected http response: %+v", resp)
	}
}

func TestInternalErrorHidesDetails(t *testing.T) {
	grpcErr := ToGRPC(errors.New("raw sql connection refused"))

	code, resp := ToHTTPResponse(grpcErr, "req-99")
	if code != http.StatusInternalServerError {
		t.Fatalf("http code = %d, want 500", code)
	}
	if resp.Reason != ReasonInternalError {
		t.Fatalf("reason = %q, want %q", resp.Reason, ReasonInternalError)
	}
	if resp.Error != "Внутренняя ошибка сервера" {
		t.Fatalf("unexpected leaked error message: %q", resp.Error)
	}
}
