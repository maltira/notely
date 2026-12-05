package apperr

import (
	"errors"
	"net/http"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const Domain = "notely"

// Машинные коды причин ошибок единого протокола API.
const (
	ReasonInvalidArgument      = "INVALID_ARGUMENT"
	ReasonInvalidCredentials   = "INVALID_CREDENTIALS"
	ReasonUnauthorized         = "UNAUTHORIZED"
	ReasonTokenExpired         = "TOKEN_EXPIRED"
	ReasonTwoFactorRequired    = "TWO_FACTOR_REQUIRED"
	ReasonInvalidTwoFactorCode = "INVALID_TWO_FACTOR_CODE"
	ReasonUserBlocked          = "USER_BLOCKED"
	ReasonForbidden            = "FORBIDDEN"
	ReasonNotFound             = "NOT_FOUND"
	ReasonAlreadyExists        = "ALREADY_EXISTS"
	ReasonSelfSubscribe        = "SELF_SUBSCRIBE"
	ReasonTooManyCategories    = "TOO_MANY_CATEGORIES"
	ReasonInvalidMediaType     = "INVALID_MEDIA_TYPE"
	ReasonMediaTooLarge        = "MEDIA_TOO_LARGE"
	ReasonRateLimited          = "RATE_LIMITED"
	ReasonInternalError        = "INTERNAL_ERROR"
	ReasonServiceUnavailable   = "SERVICE_UNAVAILABLE"
)

// Error представляет доменную ошибку с привязкой к HTTP-статусу, gRPC-коду и машинному reason.
type Error struct {
	HTTPStatus int
	GRPCCode   codes.Code
	Reason     string
	Message    string
	Err        error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error {
	return e.Err
}

// HTTPResponse описывает единый формат JSON-ошибки для api-gateway и nginx.
type HTTPResponse struct {
	Code      int    `json:"code"`
	Error     string `json:"error"`
	Reason    string `json:"reason"`
	RequestID string `json:"request_id,omitempty"`
}

func InvalidArgument(reason, message string) *Error {
	if reason == "" {
		reason = ReasonInvalidArgument
	}
	return &Error{HTTPStatus: http.StatusBadRequest, GRPCCode: codes.InvalidArgument, Reason: reason, Message: message}
}

func PayloadTooLarge(reason, message string) *Error {
	if reason == "" {
		reason = ReasonMediaTooLarge
	}
	return &Error{HTTPStatus: http.StatusRequestEntityTooLarge, GRPCCode: codes.InvalidArgument, Reason: reason, Message: message}
}

func Unauthenticated(reason, message string) *Error {
	if reason == "" {
		reason = ReasonUnauthorized
	}
	return &Error{HTTPStatus: http.StatusUnauthorized, GRPCCode: codes.Unauthenticated, Reason: reason, Message: message}
}

func PermissionDenied(reason, message string) *Error {
	if reason == "" {
		reason = ReasonForbidden
	}
	return &Error{HTTPStatus: http.StatusForbidden, GRPCCode: codes.PermissionDenied, Reason: reason, Message: message}
}

func NotFound(reason, message string) *Error {
	if reason == "" {
		reason = ReasonNotFound
	}
	return &Error{HTTPStatus: http.StatusNotFound, GRPCCode: codes.NotFound, Reason: reason, Message: message}
}

func Conflict(reason, message string) *Error {
	if reason == "" {
		reason = ReasonAlreadyExists
	}
	return &Error{HTTPStatus: http.StatusConflict, GRPCCode: codes.AlreadyExists, Reason: reason, Message: message}
}

func RateLimited(message string) *Error {
	if message == "" {
		message = "Слишком много запросов, попробуйте позже"
	}
	return &Error{HTTPStatus: http.StatusTooManyRequests, GRPCCode: codes.ResourceExhausted, Reason: ReasonRateLimited, Message: message}
}

func Internal(message string, err error) *Error {
	if message == "" {
		message = "Внутренняя ошибка сервера"
	}
	return &Error{HTTPStatus: http.StatusInternalServerError, GRPCCode: codes.Internal, Reason: ReasonInternalError, Message: message, Err: err}
}

func Unavailable(message string, err error) *Error {
	if message == "" {
		message = "Сервис временно недоступен"
	}
	return &Error{HTTPStatus: http.StatusServiceUnavailable, GRPCCode: codes.Unavailable, Reason: ReasonServiceUnavailable, Message: message, Err: err}
}

// ToGRPC преобразует доменную ошибку в gRPC status с ErrorInfo(Reason).
func ToGRPC(err error) error {
	if err == nil {
		return nil
	}

	var appErr *Error
	if !errors.As(err, &appErr) {
		appErr = Internal("Внутренняя ошибка сервера", err)
	}

	st := status.New(appErr.GRPCCode, appErr.Message)
	stWithDetails, detailErr := st.WithDetails(&errdetails.ErrorInfo{
		Reason: appErr.Reason,
		Domain: Domain,
	})
	if detailErr != nil {
		return st.Err()
	}
	return stWithDetails.Err()
}

// FromGRPC преобразует gRPC-ошибку или *Error в структурированную *Error для HTTP-ответа.
func FromGRPC(err error) *Error {
	if err == nil {
		return nil
	}

	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr
	}

	st, ok := status.FromError(err)
	if !ok {
		return Internal("Внутренняя ошибка сервера", err)
	}

	reason := defaultReasonForCode(st.Code())
	for _, detail := range st.Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok && info.Reason != "" {
			reason = info.Reason
			break
		}
	}

	httpStatus := grpcCodeToHTTP(st.Code())
	if reason == ReasonMediaTooLarge {
		httpStatus = http.StatusRequestEntityTooLarge
	}
	msg := st.Message()
	if httpStatus >= http.StatusInternalServerError && st.Code() == codes.Internal {
		msg = "Внутренняя ошибка сервера"
	}

	return &Error{
		HTTPStatus: httpStatus,
		GRPCCode:   st.Code(),
		Reason:     reason,
		Message:    msg,
		Err:        err,
	}
}

// ToHTTPResponse формирует HTTP-код и единое JSON-тело ответа из любой ошибки.
func ToHTTPResponse(err error, requestID string) (int, HTTPResponse) {
	appErr := FromGRPC(err)
	if appErr == nil {
		return http.StatusOK, HTTPResponse{Code: http.StatusOK, RequestID: requestID}
	}
	return appErr.HTTPStatus, HTTPResponse{
		Code:      appErr.HTTPStatus,
		Error:     appErr.Message,
		Reason:    appErr.Reason,
		RequestID: requestID,
	}
}

func grpcCodeToHTTP(code codes.Code) int {
	switch code {
	case codes.InvalidArgument, codes.FailedPrecondition, codes.OutOfRange:
		return http.StatusBadRequest
	case codes.Unauthenticated:
		return http.StatusUnauthorized
	case codes.PermissionDenied:
		return http.StatusForbidden
	case codes.NotFound:
		return http.StatusNotFound
	case codes.AlreadyExists, codes.Aborted:
		return http.StatusConflict
	case codes.ResourceExhausted:
		return http.StatusTooManyRequests
	case codes.Unavailable, codes.DeadlineExceeded:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func defaultReasonForCode(code codes.Code) string {
	switch code {
	case codes.InvalidArgument, codes.FailedPrecondition, codes.OutOfRange:
		return ReasonInvalidArgument
	case codes.Unauthenticated:
		return ReasonUnauthorized
	case codes.PermissionDenied:
		return ReasonForbidden
	case codes.NotFound:
		return ReasonNotFound
	case codes.AlreadyExists, codes.Aborted:
		return ReasonAlreadyExists
	case codes.ResourceExhausted:
		return ReasonRateLimited
	case codes.Unavailable, codes.DeadlineExceeded:
		return ReasonServiceUnavailable
	default:
		return ReasonInternalError
	}
}
