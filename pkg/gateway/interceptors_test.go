package gateway

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/adrien19/nzovu/internal/domainerror"
	"github.com/adrien19/nzovu/pkg/log"
)

func TestErrorContractInterceptor(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	tests := []struct {
		name        string
		handler     error
		wantCode    codes.Code
		wantMessage string
	}{
		{name: "domain error", handler: domainerror.New(domainerror.InvalidArgument, "invalid queue", nil), wantCode: codes.InvalidArgument, wantMessage: "invalid queue"},
		{name: "internal detail is masked", handler: errors.New("database password leaked"), wantCode: codes.Internal, wantMessage: "internal server error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ErrorContractInterceptor(logger)(context.Background(), nil, &grpc.UnaryServerInfo{}, func(context.Context, interface{}) (interface{}, error) {
				return nil, tt.handler
			})
			grpcStatus := status.Convert(err)
			assert.Equal(t, tt.wantCode, grpcStatus.Code())
			assert.Equal(t, tt.wantMessage, grpcStatus.Message())
		})
	}
}

func TestHTTPErrorContract(t *testing.T) {
	err := domainerror.ToGRPC(domainerror.New(domainerror.InvalidArgument, "invalid queue", errors.New("private detail")))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/queues", bytes.NewReader(nil))
	runtime.DefaultHTTPErrorHandler(context.Background(), runtime.NewServeMux(), &runtime.JSONPb{}, recorder, request, err)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"code":3,"message":"invalid queue"}`, recorder.Body.String())
	assert.NotContains(t, recorder.Body.String(), "private detail")
}

func TestHTTPErrorContractMasksInternalDetails(t *testing.T) {
	err := domainerror.ToGRPC(errors.New("database password leaked"))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/queues", bytes.NewReader(nil))
	runtime.DefaultHTTPErrorHandler(context.Background(), runtime.NewServeMux(), &runtime.JSONPb{}, recorder, request, err)

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.JSONEq(t, `{"code":13,"message":"internal server error"}`, recorder.Body.String())
	assert.NotContains(t, recorder.Body.String(), "database password leaked")
}

func TestAuthInterceptor(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	tests := []struct {
		name     string
		enabled  bool
		metadata metadata.MD
		wantCode codes.Code
	}{
		{name: "disabled", wantCode: codes.OK},
		{name: "missing credentials", enabled: true, wantCode: codes.Unauthenticated},
		{name: "invalid API key", enabled: true, metadata: metadata.Pairs("api-key", "wrong"), wantCode: codes.Unauthenticated},
		{name: "valid API key", enabled: true, metadata: metadata.Pairs("api-key", "secret"), wantCode: codes.OK},
		{name: "valid bearer token", enabled: true, metadata: metadata.Pairs("authorization", "Bearer secret"), wantCode: codes.OK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.metadata != nil {
				ctx = metadata.NewIncomingContext(ctx, tt.metadata)
			}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) {
				called = true
				return "ok", nil
			}

			_, err := AuthInterceptor(logger, tt.enabled, []string{"secret"}, AuthFailureLimit{})(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}, handler)
			assert.Equal(t, tt.wantCode, status.Code(err))
			assert.Equal(t, tt.wantCode == codes.OK, called)
		})
	}
}

func TestAuthInterceptorThrottlesFailedAttempts(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	auth := AuthInterceptor(logger, true, []string{"secret"}, AuthFailureLimit{RequestsPerSecond: 0.001, Burst: 2, MaxBuckets: 100})
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
	handlerCalls := 0
	handler := func(context.Context, interface{}) (interface{}, error) {
		handlerCalls++
		return "ok", nil
	}
	invoke := func(address, apiKey string) error {
		ctx := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(address), Port: 5000}})
		ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("api-key", apiKey))
		_, err := auth(ctx, nil, info, handler)
		return err
	}

	require.NoError(t, invoke("192.0.2.1", "secret"), "successful attempts must not consume the failure budget")
	assert.Equal(t, codes.Unauthenticated, status.Code(invoke("192.0.2.1", "wrong-1")))
	assert.Equal(t, codes.Unauthenticated, status.Code(invoke("192.0.2.1", "wrong-2")))
	assert.Equal(t, codes.ResourceExhausted, status.Code(invoke("192.0.2.1", "wrong-3")))
	assert.Equal(t, codes.ResourceExhausted, status.Code(invoke("192.0.2.1", "secret")), "a throttled client must not be able to confirm a valid key")
	require.NoError(t, invoke("192.0.2.2", "secret"), "other clients are unaffected")
	assert.Equal(t, 2, handlerCalls)
}

func TestAuthInterceptorThrottlesMissingCredentials(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	auth := AuthInterceptor(logger, true, []string{"secret"}, AuthFailureLimit{RequestsPerSecond: 0.001, Burst: 1, MaxBuckets: 100})
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
	handler := func(context.Context, interface{}) (interface{}, error) { return "ok", nil }
	ctx := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 5000}})

	_, err := auth(ctx, nil, info, handler)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	_, err = auth(ctx, nil, info, handler)
	assert.Equal(t, codes.ResourceExhausted, status.Code(err))
}

func TestAuthInterceptorThrottlesGatewayClientsSeparately(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	auth := AuthInterceptor(logger, true, []string{"secret"}, AuthFailureLimit{RequestsPerSecond: 0.001, Burst: 1, MaxBuckets: 100})
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
	handler := func(context.Context, interface{}) (interface{}, error) { return "ok", nil }
	gatewayPeer := &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9000}}
	invoke := func(remoteAddr, apiKey string) error {
		ctx := peer.NewContext(context.Background(), gatewayPeer)
		md := gatewayRequestMetadata(ctx, &http.Request{RemoteAddr: remoteAddr})
		md.Set("api-key", apiKey)
		ctx = metadata.NewIncomingContext(ctx, md)
		_, err := auth(ctx, nil, info, handler)
		return err
	}

	assert.Equal(t, codes.Unauthenticated, status.Code(invoke("192.0.2.1:5000", "wrong")))
	assert.Equal(t, codes.ResourceExhausted, status.Code(invoke("192.0.2.1:5001", "wrong")))
	require.NoError(t, invoke("192.0.2.2:5000", "secret"), "gateway clients from other addresses are unaffected")
}

func TestIncomingHeaderMatcher(t *testing.T) {
	key, ok := incomingHeaderMatcher("Api-Key")
	require.True(t, ok)
	assert.Equal(t, "api-key", key)

	key, ok = incomingHeaderMatcher("Authorization")
	require.True(t, ok)
	assert.Equal(t, "authorization", key)
}

func TestRateLimitingInterceptor(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	interceptor := RateLimitingInterceptor(logger, 1, 2, 100)
	ctx := context.WithValue(context.Background(), authenticatedPrincipalKey{}, credentialPrincipal("secret"))
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
	handlerCalls := 0
	handler := func(context.Context, interface{}) (interface{}, error) {
		handlerCalls++
		return "ok", nil
	}

	_, err := interceptor(ctx, nil, info, handler)
	require.NoError(t, err)
	_, err = interceptor(ctx, nil, info, handler)
	require.NoError(t, err)
	_, err = interceptor(ctx, nil, info, handler)
	assert.Equal(t, codes.ResourceExhausted, status.Code(err))
	assert.Equal(t, 2, handlerCalls)
}

func TestRateLimitingSeparatesAuthenticatedPrincipals(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	rateLimiter := RateLimitingInterceptor(logger, 1, 1, 100)
	auth := AuthInterceptor(logger, true, []string{"key-one", "key-two"}, AuthFailureLimit{})
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
	handler := func(context.Context, interface{}) (interface{}, error) { return "ok", nil }

	invoke := func(apiKey string) error {
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("api-key", apiKey))
		_, err := auth(ctx, nil, info, func(authenticatedContext context.Context, req interface{}) (interface{}, error) {
			return rateLimiter(authenticatedContext, req, info, handler)
		})
		return err
	}

	require.NoError(t, invoke("key-one"))
	assert.Equal(t, codes.ResourceExhausted, status.Code(invoke("key-one")))
	require.NoError(t, invoke("key-two"))
}

func TestRateLimitingSeparatesGatewayClients(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	interceptor := RateLimitingInterceptor(logger, 1, 1, 100)
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
	handler := func(context.Context, interface{}) (interface{}, error) { return "ok", nil }
	gatewayPeer := &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9000}}

	invoke := func(remoteAddr string) error {
		request := &http.Request{RemoteAddr: remoteAddr}
		ctx := peer.NewContext(context.Background(), gatewayPeer)
		ctx = metadata.NewIncomingContext(ctx, gatewayRequestMetadata(ctx, request))
		_, err := interceptor(ctx, nil, info, handler)
		return err
	}

	require.NoError(t, invoke("192.0.2.1:5000"))
	assert.Equal(t, codes.ResourceExhausted, status.Code(invoke("192.0.2.1:5001")))
	require.NoError(t, invoke("192.0.2.2:5000"))
}

func TestRateLimitClientIDRejectsUnverifiedGatewayMetadata(t *testing.T) {
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(gatewayClientIDMetadataKey, "gateway:192.0.2.1:invalid"))
	ctx = peer.NewContext(ctx, &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.2"), Port: 9000}})
	assert.Equal(t, "peer:192.0.2.2", rateLimitClientID(ctx))
}

func TestRateLimitingRejectsNewPeerAtBucketCapacity(t *testing.T) {
	logger := log.NewLogger(log.WithLevel(logrus.PanicLevel))
	interceptor := RateLimitingInterceptor(logger, 1, 1, 2)
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
	handlerCalls := 0
	handler := func(context.Context, interface{}) (interface{}, error) {
		handlerCalls++
		return "ok", nil
	}

	invoke := func(address string) error {
		ctx := peer.NewContext(context.Background(), &peer.Peer{
			Addr: &net.TCPAddr{IP: net.ParseIP(address), Port: 9000},
		})
		_, err := interceptor(ctx, nil, info, handler)
		return err
	}

	require.NoError(t, invoke("192.0.2.1"))
	require.NoError(t, invoke("192.0.2.2"))
	assert.Equal(t, codes.ResourceExhausted, status.Code(invoke("192.0.2.3")))
	assert.Equal(t, 2, handlerCalls)
}
