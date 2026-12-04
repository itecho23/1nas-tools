package host

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDockerClientWriteOperations(t *testing.T) {
	type request struct {
		Method string
		Path   string
		Query  url.Values
		Body   string
	}
	var (
		mu   sync.Mutex
		seen []request
		fail bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: string(body)})
		mu.Unlock()

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/images/create":
			if fail {
				fmt.Fprintln(w, `{"error":"pull access denied"}`)
				return
			}
			fmt.Fprintln(w, `{"status":"Pulling from repo"}`)
			fmt.Fprintln(w, `{"status":"Status: Downloaded"}`)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/images/"):
			fmt.Fprint(w, `{"Id":"sha256:image","RepoTags":["repo/panel:2.0.0"],"Architecture":"amd64"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			fmt.Fprint(w, `{"Id":"created-id","Warnings":[]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/id/start":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/id/stop":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/id/rename":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/containers/id":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/containers/id/json":
			fmt.Fprint(w, `{"Id":"id","Name":"/1nas-tools","Config":{"Image":"repo/panel:1.0.0"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := NewDockerClient(server.URL)
	if err != nil {
		t.Fatalf("NewDockerClient: %v", err)
	}
	ctx := context.Background()

	if err := client.ImagePull(ctx, "repo/panel:2.0.0"); err != nil {
		t.Fatalf("ImagePull: %v", err)
	}
	var image struct {
		ID           string `json:"Id"`
		Architecture string `json:"Architecture"`
	}
	if err := client.ImageInspect(ctx, "repo/panel:2.0.0", &image); err != nil {
		t.Fatalf("ImageInspect: %v", err)
	}
	if image.ID != "sha256:image" || image.Architecture != "amd64" {
		t.Fatalf("image = %+v", image)
	}
	id, err := client.ContainerCreate(ctx, "1nas-tools-next", []byte(`{"Image":"repo/panel:2.0.0"}`))
	if err != nil || id != "created-id" {
		t.Fatalf("ContainerCreate = %q, %v", id, err)
	}
	if err := client.ContainerStart(ctx, "id"); err != nil {
		t.Fatalf("ContainerStart: %v", err)
	}
	if err := client.ContainerStop(ctx, "id", 7*time.Second); err != nil {
		t.Fatalf("ContainerStop: %v", err)
	}
	if err := client.ContainerRename(ctx, "id", "1nas-tools-prev"); err != nil {
		t.Fatalf("ContainerRename: %v", err)
	}
	if err := client.ContainerRemove(ctx, "id", true); err != nil {
		t.Fatalf("ContainerRemove: %v", err)
	}
	var inspect struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Config struct {
			Image string `json:"Image"`
		} `json:"Config"`
	}
	if err := client.ContainerInspect(ctx, "id", &inspect); err != nil {
		t.Fatalf("ContainerInspect: %v", err)
	}
	if inspect.Name != "/1nas-tools" || inspect.Config.Image != "repo/panel:1.0.0" {
		t.Fatalf("inspect = %+v", inspect)
	}

	mu.Lock()
	requests := append([]request(nil), seen...)
	mu.Unlock()

	byPath := map[string]request{}
	for _, entry := range requests {
		byPath[entry.Method+" "+entry.Path] = entry
	}
	pull := byPath["POST /images/create"]
	if pull.Query.Get("fromImage") != "repo/panel" || pull.Query.Get("tag") != "2.0.0" {
		t.Fatalf("pull query = %v", pull.Query)
	}
	create := byPath["POST /containers/create"]
	if create.Query.Get("name") != "1nas-tools-next" {
		t.Fatalf("create name = %q", create.Query.Get("name"))
	}
	if create.Body != `{"Image":"repo/panel:2.0.0"}` {
		t.Fatalf("create body = %q", create.Body)
	}
	stop := byPath["POST /containers/id/stop"]
	if stop.Query.Get("t") != "7" {
		t.Fatalf("stop t = %q", stop.Query.Get("t"))
	}
	rename := byPath["POST /containers/id/rename"]
	if rename.Query.Get("name") != "1nas-tools-prev" {
		t.Fatalf("rename name = %q", rename.Query.Get("name"))
	}
	remove := byPath["DELETE /containers/id"]
	if remove.Query.Get("force") != "1" {
		t.Fatalf("remove force = %q", remove.Query.Get("force"))
	}

	mu.Lock()
	fail = true
	mu.Unlock()
	if err := client.ImagePull(ctx, "repo/panel:2.0.0"); err == nil || !strings.Contains(err.Error(), "pull access denied") {
		t.Fatalf("ImagePull error = %v", err)
	}
}
