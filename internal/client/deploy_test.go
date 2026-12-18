package client_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nccloud/hyperlift-cli/internal/client"
)

func TestDeployUpload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "zip" || r.URL.Path != "/hyperlift/applications/demo/deploy" || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/zip" || r.Header.Get("X-Upload-Id") == "" || r.Header.Get(client.HeaderAPIKey) != "sample" {
			t.Error("wrong request")
		}

		_, _ = fmt.Fprint(w, `{"id":"demo","buildId":7}`)
	}))
	defer server.Close()

	c := client.New(client.Options{BaseURL: server.URL, APIKey: "sample"})

	got, err := c.Deploy(t.Context(), "demo", []byte("zip"))
	if err != nil || got.BuildID != 7 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestDeployRefusesRedirectAndDifferentApp(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hyperlift/applications/demo/deploy":
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		case "/hyperlift/applications/second/deploy":
			_, _ = fmt.Fprint(w, `{"id":"wrong","buildId":8}`)
		default:
			t.Error("followed a redirect")
		}
	}))
	defer server.Close()

	c := client.New(client.Options{BaseURL: server.URL})
	for _, id := range []string{"demo", "second"} {
		if _, err := c.Deploy(t.Context(), id, []byte("zip")); err == nil {
			t.Fatal("unsafe response accepted")
		}
	}
}
