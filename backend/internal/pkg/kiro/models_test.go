package kiro

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestKiroModelPagination(t *testing.T) {
	calls := 0
	client := NewClient(Credentials{AccessToken: "example", ProfileARN: "profile"}, &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer example" || q.Get("profileArn") != "profile" || q.Get("origin") != "AI_EDITOR" {
			t.Fatal("missing catalog context")
		}
		body := `{"models":[{"modelId":"glm-5"}],"nextToken":"a+b"}`
		if calls == 2 {
			if q.Get("nextToken") != "a+b" {
				t.Fatal("missing page token")
			}
			body = `{"models":[{"modelId":"glm-5"},{"modelId":"auto"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	ids, err := client.ListAvailableModels(context.Background())
	if err != nil || calls != 2 || !reflect.DeepEqual(ids, []string{"auto", "glm-5"}) {
		t.Fatalf("unexpected catalog %v: %v", ids, err)
	}
}

func TestKiroModelErrors(t *testing.T) {
	for _, status := range []int{200, 401, 403, 500} {
		client := NewClient(Credentials{AccessToken: "example"}, &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("private data"))}, nil
		})})
		_, err := client.ListAvailableModels(context.Background())
		if err == nil || strings.Contains(err.Error(), "private data") || errors.Is(err, ErrModelsUnauthorized) != (status == 401) {
			t.Fatalf("status %d: %v", status, err)
		}
	}
}
