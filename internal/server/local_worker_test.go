package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestLocalWorkerEndpointSeparatesBrowserAndWorkerRoutes(t *testing.T) {
	web := fstest.MapFS{"index.html": {Data: []byte("app")}}
	server, err := New("127.0.0.1:0", web, false, nil, nil, "http://localhost:8080", nil, nil,
		&LocalWorkerEndpoint{URL: "https://localhost:8443", Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/ws", "/internal/worker/enroll", "/internal/worker/token", "/internal/worker/mcp/call"} {
		response := httptest.NewRecorder()
		server.httpServer.Handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound {
			t.Fatalf("browser endpoint exposed %s: %d", path, response.Code)
		}
	}
	response := httptest.NewRecorder()
	server.localWorkerServer.Handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("worker endpoint exposed browser UI: %d", response.Code)
	}
}

func TestInsecureLocalWorkerSharesBrowserListener(t *testing.T) {
	web := fstest.MapFS{"index.html": {Data: []byte("app")}}
	server, err := New("127.0.0.1:0", web, false, nil, nil, "http://localhost:8080", nil, nil,
		&LocalWorkerEndpoint{URL: "http://localhost:8080", InsecureLocal: true})
	if err != nil {
		t.Fatal(err)
	}
	if server.localWorkerServer != nil {
		t.Fatal("insecure local transport should use the main listener")
	}
	response := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if response.Code == http.StatusNotFound {
		t.Fatal("main listener rejected the worker route")
	}
}
