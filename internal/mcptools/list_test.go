package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func TestListUsesSelectedCredential(t *testing.T) {
	toolServer := func(name string) http.Handler {
		mcpServer := server.NewMCPServer("test", "1.0", server.WithToolCapabilities(false))
		mcpServer.AddTool(mcp.NewTool(name, mcp.WithDescription(name+" description")), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultText("ok"), nil
		})
		return server.NewStreamableHTTPServer(mcpServer)
	}
	alice := toolServer("alice_tool")
	bob := toolServer("bob_tool")
	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer alice":
			alice.ServeHTTP(w, r)
		case "Bearer bob":
			bob.ServeHTTP(w, r)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer testServer.Close()
	for _, test := range []struct{ token, name string }{{"alice", "alice_tool"}, {"bob", "bob_tool"}} {
		tools, err := listWithClient(context.Background(), testServer.URL, map[string]string{"Authorization": "Bearer " + test.token}, testServer.Client())
		if err != nil {
			t.Fatal(err)
		}
		if len(tools) != 1 || tools[0].Name != test.name || tools[0].Description != test.name+" description" {
			t.Fatalf("%s tools = %#v", test.token, tools)
		}
	}
	if _, err := listWithClient(context.Background(), testServer.URL, nil, testServer.Client()); !errors.Is(err, transport.ErrUnauthorized) {
		t.Fatalf("anonymous list error = %v, want unauthorized", err)
	}
}

func TestToolTransportRejectsCrossOriginEndpoint(t *testing.T) {
	transport := &sameOriginTransport{base: http.DefaultTransport, origin: "https://mcp.example"}
	request, err := http.NewRequest(http.MethodPost, "https://other.example/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(request); err == nil {
		t.Fatal("sent selected identity credential to another origin")
	}
}

func TestListReportsRetiredEndpoint(t *testing.T) {
	testServer := httptest.NewServer(http.NotFoundHandler())
	defer testServer.Close()
	_, err := listWithClient(context.Background(), testServer.URL+"/sse", nil, testServer.Client())
	if !errors.Is(err, ErrEndpointNotFound) {
		t.Fatalf("retired endpoint error = %v, want ErrEndpointNotFound", err)
	}
}

func TestCallProxiesStaticHeaderWithoutReturningCredential(t *testing.T) {
	mcpServer := server.NewMCPServer("static-test", "1.0", server.WithToolCapabilities(false))
	mcpServer.AddTool(mcp.NewTool("read_status", mcp.WithDescription("Read status")), func(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if request.Params.Name != "read_status" {
			return mcp.NewToolResultError("unexpected tool"), nil
		}
		return mcp.NewToolResultText("status: ready"), nil
	})
	stream := server.NewStreamableHTTPServer(mcpServer)
	var requests atomic.Int32
	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("X-API-Key") != "private-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		stream.ServeHTTP(w, r)
	}))
	defer testServer.Close()

	result, err := callWithClient(context.Background(), testServer.URL, map[string]string{"X-API-Key": "private-key"}, "read_status", nil, nil, testServer.Client())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil || !strings.Contains(string(encoded), "status: ready") || strings.Contains(string(encoded), "private-key") || requests.Load() < 2 {
		t.Fatalf("static proxy result=%s, requests=%d, err=%v", encoded, requests.Load(), err)
	}
}
