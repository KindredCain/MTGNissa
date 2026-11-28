package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"mtgnissa/internal/config"
	"mtgnissa/internal/httpresponse"
)

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
	err      error
}

func (w *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return w.err
}

func TestSearchTimeoutScopeAndWriteGrace(t *testing.T) {
	tests := []struct {
		method string
		path   string
		target string
		search bool
	}{
		{http.MethodGet, "/api/v1/cards", "/api/v1/cards?set_code=PLST&language=en", true},
		{http.MethodGet, "/api/v1/search", "/api/v1/search?q=rare", true},
		{http.MethodGet, "/api/v1/decks/:deck_id/cards/search", "/api/v1/decks/7/cards/search?q=rare", true},
		{http.MethodPost, "/api/v1/search", "/api/v1/search", false},
		{http.MethodGet, "/api/v1/decks/:deck_id/cards/name_suggestions", "/api/v1/decks/7/cards/name_suggestions", false},
		{http.MethodGet, "/api/v1/decks/:deck_id/cards/:printing_uuid/preview", "/api/v1/decks/7/cards/card/preview", false},
		{http.MethodGet, "/api/v1/decks/:deck_id", "/api/v1/decks/7", false},
		{http.MethodGet, "/api/v1/cards/:printing_uuid", "/api/v1/cards/card", false},
		{http.MethodGet, "/api/v1/tokens", "/api/v1/tokens?set_code=TST", false},
	}
	for _, test := range tests {
		t.Run(test.method+" "+test.target, func(t *testing.T) {
			router := gin.New()
			router.Use(requestTimeout(config.HTTPRequestTimeout))
			var deadline time.Time
			router.Handle(test.method, test.path, func(c *gin.Context) {
				deadline, _ = c.Request.Context().Deadline()
				httpresponse.WriteJSON(c, http.StatusOK, nil)
			})
			writer := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			start := time.Now()
			router.ServeHTTP(writer, httptest.NewRequest(test.method, test.target, nil))
			want := config.HTTPRequestTimeout
			if test.search {
				want = 180 * time.Second
			}
			if writer.Code != http.StatusOK || deadline.Before(start.Add(want)) || deadline.After(time.Now().Add(want)) {
				t.Fatalf("status=%d deadline=%v, want %v", writer.Code, deadline, want)
			}
			if test.search && writer.deadline.Sub(deadline) != 5*time.Second {
				t.Fatalf("write deadline=%v, execution deadline=%v", writer.deadline, deadline)
			}
			if !test.search && !writer.deadline.IsZero() {
				t.Fatal("changed an unrelated route's write deadline")
			}
		})
	}
}

func TestSearchWriteDeadlineFailureStopsHandler(t *testing.T) {
	router := gin.New()
	router.Use(requestTimeout(config.HTTPRequestTimeout))
	router.GET("/api/v1/search", func(c *gin.Context) {
		t.Fatal("handler ran without a usable write deadline")
	})
	writer := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder(), err: io.ErrClosedPipe}
	router.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/api/v1/search", nil))
	if writer.Code != http.StatusInternalServerError || !strings.Contains(writer.Body.String(), `"code":"internal_error"`) {
		t.Fatalf("unexpected response: %d %s", writer.Code, writer.Body.String())
	}
}

func TestSearchClientDisconnectCancelsHandler(t *testing.T) {
	for _, path := range []string{"/api/v1/cards", "/api/v1/search", "/api/v1/decks/:deck_id/cards/search"} {
		t.Run(path, func(t *testing.T) {
			started := make(chan struct{})
			finished := make(chan error, 1)
			router := gin.New()
			router.Use(requestTimeout(config.HTTPRequestTimeout))
			router.GET(path, func(c *gin.Context) {
				close(started)
				<-c.Request.Context().Done()
				finished <- c.Request.Context().Err()
			})
			server := httptest.NewServer(router)
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			target := server.URL + strings.ReplaceAll(path, ":deck_id", "7")
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			if err != nil {
				t.Fatal(err)
			}
			clientDone := make(chan struct{})
			go func() {
				defer close(clientDone)
				response, err := server.Client().Do(request)
				if err == nil {
					response.Body.Close()
				}
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("request did not reach the handler")
			}
			cancel()
			select {
			case err := <-finished:
				if err != context.Canceled {
					t.Fatalf("handler context error=%v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("client cancellation did not reach the handler")
			}
			<-clientDone
		})
	}
}

func TestRequestTimeoutContextWithoutRequests(t *testing.T) {
	parent := context.Background()
	c := &gin.Context{Request: (&http.Request{}).WithContext(parent)}
	before := time.Now()
	requestTimeout(10 * time.Second)(c)
	deadline, ok := c.Request.Context().Deadline()
	if !ok || deadline.Before(before.Add(10*time.Second)) || deadline.After(time.Now().Add(10*time.Second)) {
		t.Fatalf("request deadline=%v exists=%v", deadline, ok)
	}
	if c.Request.Context().Err() != context.Canceled || parent.Err() != nil {
		t.Fatal("request cleanup failed or canceled the parent context")
	}
	parent, cancel := context.WithDeadline(context.Background(), time.Now().Add(time.Second))
	defer cancel()
	c = &gin.Context{Request: (&http.Request{}).WithContext(parent)}
	requestTimeout(10 * time.Second)(c)
	actual, _ := c.Request.Context().Deadline()
	expected, _ := parent.Deadline()
	if !actual.Equal(expected) || parent.Err() != nil {
		t.Fatal("middleware extended or canceled the caller's earlier deadline")
	}
}

func TestRequestBodyLogValuePreservesJSONStructure(t *testing.T) {
	body := []byte(`{"queue":[{"action":"add","card_id":"a"},{"action":"remove","card_id":"b"}]}`)
	encoded, err := json.Marshal(requestBodyLogValue(body))
	if err != nil {
		t.Fatalf("marshal logged request body: %v", err)
	}
	if string(encoded) != string(body) {
		t.Fatalf("logged request body = %s, want %s", encoded, body)
	}
}

func TestHTTPErrorInterception(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := New(Dependencies{Logger: log, LoadEnabled: true})
	tests := []struct {
		name        string
		method      string
		target      string
		body        string
		contentType string
		wantStatus  int
		wantCode    string
	}{
		{
			name:       "unsupported media type",
			method:     http.MethodPost,
			target:     "/api/v1/card_data/load",
			body:       `{"confirmation":"LOAD_CARD_DATA"}`,
			wantStatus: http.StatusUnsupportedMediaType,
			wantCode:   "unsupported_media_type",
		},
		{
			name:       "method not allowed",
			method:     http.MethodPut,
			target:     "/api/v1/card_data/load",
			wantStatus: http.StatusMethodNotAllowed,
			wantCode:   "method_not_allowed",
		},
		{
			name:       "unknown query parameter",
			method:     http.MethodGet,
			target:     "/api/v1/card_data/load/task-1?unexpected=true",
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:        "request too large",
			method:      http.MethodPost,
			target:      "/api/v1/card_data/load",
			body:        `{"confirmation":"` + strings.Repeat("x", 1<<20) + `"}`,
			contentType: "application/json",
			wantStatus:  http.StatusRequestEntityTooLarge,
			wantCode:    "request_too_large",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.target, strings.NewReader(test.body))
			if test.contentType != "" {
				request.Header.Set("Content-Type", test.contentType)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", response.Code, test.wantStatus, response.Body.String())
			}
			if !strings.Contains(response.Body.String(), `"code":"`+test.wantCode+`"`) {
				t.Fatalf("body does not contain error code %q: %s", test.wantCode, response.Body.String())
			}
		})
	}
}
