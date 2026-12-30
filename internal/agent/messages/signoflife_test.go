package messages

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSignOfLife(t *testing.T) {
	var arrived *http.Request
	var body []byte
	status, answer := http.StatusOK, "OK"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived = r
		body, _ = io.ReadAll(r.Body)
		if status >= 300 && status < 400 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer server.Close()
	address := server.URL + "/ping/secret-id?status=up"
	messenger := New(nil, nil, nil)
	if err := messenger.SignOfLife(t.Context(), address); err != nil {
		t.Fatal(err)
	}
	if arrived.Method != http.MethodGet || arrived.URL.String() != "/ping/secret-id?status=up" || len(body) != 0 || arrived.UserAgent() != "nodekeep" || len(arrived.Header) != 2 {
		t.Errorf("%s %s with %v and %q", arrived.Method, arrived.URL, arrived.Header, body)
	}
	for _, test := range []struct {
		status       int
		answer, want string
	}{
		{http.StatusNoContent, "", ""},
		{http.StatusOK, "OK (not found)", "does not know this address"},
		{http.StatusOK, "<!DOCTYPE html><html lang=en>", "a web page"},
		{http.StatusNotFound, `{"ok":false}`, "does not know this address"},
		{http.StatusFound, "", "another address"},
		{http.StatusBadGateway, "", "the code 502"},
	} {
		status, answer = test.status, test.answer
		err := messenger.SignOfLife(t.Context(), address)
		if (err == nil) != (test.want == "") || err != nil && (!strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "secret-id")) {
			t.Errorf("%d %q: %v", test.status, test.answer, err)
		}
		if arrived.URL.Path == "/elsewhere" {
			t.Error("it has followed the service to another address")
		}
	}
	server.Close()
	if err := messenger.SignOfLife(t.Context(), address); err == nil || !strings.Contains(err.Error(), "does not answer") || strings.Contains(err.Error(), "secret-id") {
		t.Errorf("error = %v", err)
	}
}

// A service that takes its time must not hold up the shutdown of the node.
func TestSignOfLifeEndsWithTheAgent(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		stop()
		<-r.Context().Done()
	}))
	defer server.Close()
	begin := time.Now()
	if err := New(nil, nil, nil).SignOfLife(ctx, server.URL+"/ping"); !errors.Is(err, context.Canceled) || time.Since(begin) > 5*time.Second {
		t.Errorf("after %s, err = %v", time.Since(begin), err)
	}
}
