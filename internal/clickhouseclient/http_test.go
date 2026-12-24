package clickhouseclient

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func Test_httpClient_execErrorDoesNotLeakParams(t *testing.T) {
	client, err := NewHTTPClient(HTTPClientConfig{
		Host:      "127.0.0.1",
		Port:      1,
		BasicAuth: &BasicAuth{Username: "default"},
	})
	if err != nil {
		t.Fatalf("NewHTTPClient() error = %v", err)
	}

	err = client.Exec(context.Background(), "CREATE USER `u` IDENTIFIED WITH sha256_hash BY {secret_0:String};", map[string]string{"secret_0": "supersecret"})
	if err == nil {
		t.Fatal("expected connection error")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Errorf("error message leaks query parameter value: %v", err)
	}
}

func Test_httpClient_jwtSendsBearerToken(t *testing.T) {
	var gotAuth string
	var gotUser bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _, gotUser = r.BasicAuth()
	}))
	defer srv.Close()

	addr := srv.Listener.Addr().(*net.TCPAddr)
	client, err := NewHTTPClient(HTTPClientConfig{
		Protocol:  "https",
		Host:      "127.0.0.1",
		Port:      uint16(addr.Port), //nolint:gosec // G115: a listener port always fits in uint16.
		JWTAuth:   &JWTAuth{Token: "header.payload.sig"},
		TLSConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient() error = %v", err)
	}

	if err := client.Exec(context.Background(), "SELECT 1"); err != nil {
		t.Fatalf("Exec() error = %v", err)
	}
	if gotAuth != "Bearer header.payload.sig" {
		t.Errorf("Authorization header = %q, want bearer token", gotAuth)
	}
	if gotUser {
		t.Error("expected no basic auth credentials alongside the JWT")
	}
}

func TestNewHTTPClient_requiresExactlyOneAuth(t *testing.T) {
	_, err := NewHTTPClient(HTTPClientConfig{
		Host:      "127.0.0.1",
		Port:      1,
		BasicAuth: &BasicAuth{Username: "default"},
		JWTAuth:   &JWTAuth{Token: "t"},
	})
	if err == nil {
		t.Fatal("expected an error when both basic auth and JWT are set")
	}
}
