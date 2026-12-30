package service

import (
	"context"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type kiroTestUpstream struct {
	HTTPUpstream
	t *testing.T
}

func (u kiroTestUpstream) DoWithTLS(req *http.Request, proxy string, id int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	require.Equal(u.t, "codewhisperer.us-east-1.amazonaws.com", req.URL.Host)
	require.Equal(u.t, "Bearer test-token", req.Header.Get("Authorization"))
	require.Contains(u.t, proxy, "127.0.0.1:1080")
	data, err := io.ReadAll(req.Body)
	require.NoError(u.t, err)
	require.Contains(u.t, string(data), "claude-sonnet-4.6")
	require.Equal(u.t, 1, strings.Count(string(data), "sample-question"))
	return &http.Response{Body: io.NopCloser(strings.NewReader(`{"content":"hello-kiro"}`)), Header: make(http.Header), StatusCode: 200}, nil
}
func TestKiroGatewayFormats(t *testing.T) {
	for _, format := range []string{"messages", "chat", "responses"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s-%t", format, stream), func(t *testing.T) {
				id := int64(5)
				account := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeKiro, Credentials: map[string]any{"access_token": "test-token"}, ProxyID: &id, Proxy: &Proxy{ID: id, Protocol: "http", Host: "127.0.0.1", Port: 1080}}
				gateway := &GatewayService{cfg: &config.Config{}, httpUpstream: kiroTestUpstream{t: t}}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest("POST", "/", nil)
				data := `"messages":[{"role":"user","content":"sample-question"}]`
				if format == "responses" {
					data = `"input":"sample-question"`
				}
				body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4-6","stream":%t,%s}`, stream, data))
				parsed := &ParsedRequest{Body: NewRequestBodyRef(body), Model: "claude-sonnet-4-6", Stream: stream}
				var res *ForwardResult
				var err error
				ctx := context.Background()
				switch format {
				case "messages":
					res, err = gateway.Forward(ctx, c, account, parsed)
				case "chat":
					res, err = gateway.ForwardAsChatCompletions(ctx, c, account, body, parsed)
				case "responses":
					res, err = gateway.ForwardAsResponses(ctx, c, account, body, parsed)
				}
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Equal(t, stream, res.Stream)
				require.Equal(t, 200, rec.Code)
				require.Contains(t, rec.Body.String(), "hello-kiro")
				require.Equal(t, stream, strings.Contains(rec.Body.String(), "data: "))
				require.NotContains(t, rec.Body.String(), "test-token")
			})
		}
	}
}

func TestKiroTestFailure(t *testing.T) {
	creds := kiro.Credentials{AccessToken: "token-value", ProfileARN: "test-arn"}
	failure := func(body string) string {
		return kiroTestFailure(&http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(body))}, creds)
	}
	unsupported := failure(`{"message":"This version of Kiro is no longer supported. Please update to the latest version of Kiro to continue."}`)
	require.Contains(t, unsupported, kiro.KiroIDEVersion)
	require.Contains(t, unsupported, "400")
	detail := failure(`{"reason":"ValidationException","message":"token-value test-arn https://example.org/?secret=value"}`)
	require.Contains(t, detail, "ValidationException")
	for _, private := range []string{creds.AccessToken, creds.ProfileARN, "secret=value"} {
		require.NotContains(t, detail, private)
	}
	require.Equal(t, "Kiro HTTP 400", failure("private raw body"))
}
