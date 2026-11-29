package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeSearchTransport struct{ t *testing.T }

func (f fakeSearchTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var request struct {
		Tools    []map[string]string `json:"tools"`
		Thinking map[string]string   `json:"thinking"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		f.t.Fatal(err)
	}
	if len(request.Tools) != 1 || request.Tools[0]["type"] != "deepseek_web_search" || request.Thinking["type"] != "disabled" {
		f.t.Fatalf("unexpected outbound tools or thinking selection: %+v", request)
	}
	answer := `{"choices":[{"finish_reason":"stop","message":{"content":"已核实。","annotations":[{"type":"url_citation","url_citation":{"title":"官方发布页","url":"https://www.python.org/example/"}}],"server_tool_calls":[{"calls":[{"type":"deepseek_web_search","status":"completed"}]}]}}]}`
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(answer)), Header: make(http.Header)}, nil
}

func TestSearchToolIsolation(t *testing.T) {
	server := voiceServer{config: settings{LocalToken: "only-for-test"}, key: "not-a-key",
		cloud: &http.Client{Transport: fakeSearchTransport{t}}}
	httpServer := httptest.NewServer(server.searchHandler())
	defer httpServer.Close()
	unauthorized, err := http.Get(httpServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	unauthorized.Body.Close()
	if unauthorized.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated response %d", unauthorized.StatusCode)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "probe", Version: "1.0"}, nil)
	ctx := context.Background()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   httpServer.URL,
		HTTPClient: &http.Client{Transport: searchAuthTransport{"only-for-test"}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, tool := range tools.Tools {
		names[tool.Name] = true
	}
	if len(names) != 2 || !names["search_web"] || !names["inspect_photo"] {
		t.Fatalf("unexpected advertised tools: %v", names)
	}
	reply, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "search_web", Arguments: map[string]any{"query": "查官方网站上的发布日期"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.IsError || len(reply.Content) != 1 {
		t.Fatal("search tool failed")
	}
	text, ok := reply.Content[0].(*mcp.TextContent)
	if !ok || !strings.Contains(text.Text, "https://www.python.org/example/") {
		t.Fatal("source missing")
	}
}

func TestPatchPreservesFileTools(t *testing.T) {
	blob := []byte(`{"tools":{"write_file":{"enabled":true},"exec":{"enabled":false},"mcp":{"enabled":false}}}`)
	result, err := addSearchServer(blob, "dummy")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Tools map[string]json.RawMessage `json:"tools"`
	}
	if err = json.Unmarshal(result, &got); err != nil {
		t.Fatal(err)
	}
	if string(got.Tools["write_file"]) == "" || !strings.Contains(string(got.Tools["mcp"]), "deepseek_web") {
		t.Fatal("configured search missing or write tool lost")
	}
	if !strings.Contains(string(got.Tools["exec"]), "false") {
		t.Fatal("exec changed")
	}
}

func TestNoSearchClaimWithoutEvidence(t *testing.T) {
	var response searchResponse
	if err := json.Unmarshal([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"猜测的答案。"}}]}`), &response); err != nil {
		t.Fatal(err)
	}
	if _, err := formatSearchResult(response); err == nil {
		t.Fatal("unverified text treated as web search")
	}
}
