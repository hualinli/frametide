// Package response defines the JSON protocol for non-streaming HTTP endpoints.
package response

import (
	"context"
	"errors"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	"frametide/internal/apperr"
)

type Envelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

const codeKey = "http.business_code"

func Success(c *app.RequestContext, status int, data any) {
	c.JSON(status, Envelope{Code: 0, Message: "success", Data: data})
}

func Code(c *app.RequestContext) int {
	code, _ := c.Get(codeKey)
	n, _ := code.(int)
	return n
}

// Only explicitly registered errors may supply a response message.
var statuses = map[*apperr.Error]int{
	apperr.InvalidComment: 400, apperr.CommentConflict: 409,
	apperr.InvalidWatch:  400,
	apperr.InvalidFolder: 400, apperr.InvalidOperation: 400, apperr.LikeBusy: 503,
	apperr.InvalidFollow:  400,
	apperr.FollowLimit:    409,
	apperr.InvalidProfile: 400,
	apperr.InvalidAvatar:  400,
	apperr.InvalidPage:    400,
	apperr.Quota:          409, apperr.VideoInvalid: 400, apperr.VideoConflict: 409, apperr.CoverInvalid: 400,
	apperr.Internal:           http.StatusInternalServerError,
	apperr.InvalidJSON:        http.StatusBadRequest,
	apperr.ExpectedJSON:       http.StatusUnsupportedMediaType,
	apperr.Busy:               http.StatusTooManyRequests,
	apperr.Unavailable:        http.StatusServiceUnavailable,
	apperr.Overloaded:         503,
	apperr.Timeout:            http.StatusGatewayTimeout,
	apperr.NotFound:           http.StatusNotFound,
	apperr.MethodNotAllowed:   http.StatusMethodNotAllowed,
	apperr.InvalidUsername:    http.StatusBadRequest,
	apperr.InvalidPassword:    http.StatusBadRequest,
	apperr.UsernameTaken:      http.StatusConflict,
	apperr.MissingCredentials: http.StatusBadRequest,
	apperr.InvalidCredentials: http.StatusUnauthorized,
	apperr.InvalidSession:     http.StatusUnauthorized,
	apperr.InvalidUpload:      http.StatusBadRequest,
	apperr.UploadConflict:     http.StatusConflict,
	apperr.UploadExpired:      http.StatusGone,
	apperr.ObjectMissing:      http.StatusConflict,
}

func Fail(c *app.RequestContext, err error) {
	var public *apperr.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		public = apperr.Timeout
	case !errors.As(err, &public) || statuses[public] == 0:
		public = apperr.Internal
	}
	switch public {
	case apperr.InvalidSession:
		c.Header("WWW-Authenticate", "Bearer")
	case apperr.Busy, apperr.Overloaded, apperr.Unavailable, apperr.LikeBusy:
		if len(c.Response.Header.Peek("Retry-After")) == 0 {
			c.Header("Retry-After", "1")
		}
	}
	c.Set(codeKey, public.Code)
	c.AbortWithStatusJSON(statuses[public], Envelope{Code: public.Code, Message: public.Message, Data: nil})
}
