package api

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/discovery"
	"github.com/itecho23/1nas-tools/internal/model"
)

func TestExternalDockerDiscoveryAndManagementAPI(t *testing.T) {
	var mu sync.Mutex
	giteaState := "running"
	giteaRemoved := false
	actionCalls := []string{}

	fakeDocker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/containers/json":
			items := []map[string]any{
				{
					"Id":      "panel111111111111111",
					"Names":   []string{"/1nas-tools"},
					"Image":   "echo2341/1nas-tools:latest",
					"Created": time.Now().Add(-2 * time.Hour).Unix(),
					"State":   "running",
					"Status":  "Up 2 hours",
				},
				{
					"Id":      "redis111111111111111",
					"Names":   []string{"/local-redis"},
					"Image":   "redis:7",
					"Created": time.Now().Add(-time.Hour).Unix(),
					"State":   "running",
					"Status":  "Up 1 hour",
				},
			}
			if !giteaRemoved {
				items = append(items, map[string]any{
					"Id":      "gitea111111111111111",
					"Names":   []string{"/gitea"},
					"Image":   "gitea/gitea:1.22.6",
					"Created": time.Now().Add(-3 * time.Hour).Unix(),
					"State":   giteaState,
					"Status":  "Up 3 hours (healthy)",
					"Ports": []map[string]any{
						{"IP": "127.0.0.1", "PrivatePort": 3000, "PublicPort": 30300, "Type": "tcp"},
					},
					"Mounts": []map[string]any{
						{"Type": "bind", "Source": "/opt/gitea", "Destination": "/data", "RW": true},
					},
				})
			}
			_ = json.NewEncoder(w).Encode(items)
		case r.Method == http.MethodGet && r.URL.Path == "/containers/gitea111111111111111/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":   "gitea111111111111111",
				"Name": "/gitea",
				"Config": map[string]any{
					"Image": "gitea/gitea:1.22.6",
					"Env":   []string{"USER_UID=1000", "GITEA_SECRET_KEY=topsecret123"},
				},
				"State": map[string]any{"Status": giteaState},
				"HostConfig": map[string]any{
					"NetworkMode":   "bridge",
					"RestartPolicy": map[string]any{"Name": "unless-stopped"},
				},
				"Mounts": []map[string]any{
					{"Type": "bind", "Source": "/opt/gitea", "Destination": "/data", "RW": true},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/containers/gitea111111111111111/logs":
			var buf bytes.Buffer
			line := "2026-12-04T08:00:00.000000000Z gitea ready PASSWORD=hidden\n"
			hdr := make([]byte, 8)
			hdr[0] = 1
			binary.BigEndian.PutUint32(hdr[4:8], uint32(len(line)))
			buf.Write(hdr)
			buf.WriteString(line)
			_, _ = w.Write(buf.Bytes())
		case r.Method == http.MethodPost && r.URL.Path == "/containers/gitea111111111111111/stop":
			actionCalls = append(actionCalls, "stop")
			giteaState = "exited"
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/gitea111111111111111/start":
			actionCalls = append(actionCalls, "start")
			giteaState = "running"
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/gitea111111111111111/restart":
			actionCalls = append(actionCalls, "restart")
			giteaState = "running"
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/containers/gitea111111111111111":
			actionCalls = append(actionCalls, "remove")
			giteaRemoved = true
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeDocker.Close()

	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.DockerHost = fakeDocker.URL
	})
	if res := env.doSetup(t, testPassword); res.status != http.StatusCreated {
		t.Fatalf("setup = %d", res.status)
	}
	cookie, csrf := env.login(t)

	// 1. GET /api/v1/instances seamlessly lists gitea (with matched catalog icon) and local-redis, skipping 1nas-tools.
	listRes := env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, "")
	if listRes.status != http.StatusOK {
		t.Fatalf("GET /instances = %d, body = %s", listRes.status, listRes.body)
	}
	var listPayload instanceListResponse
	if err := decodeInto(listRes.body, &listPayload); err != nil {
		t.Fatalf("decode instances: %v", err)
	}
	if listPayload.Count != 2 {
		t.Fatalf("count = %d, want 2: %+v", listPayload.Count, listPayload.Instances)
	}
	var giteaItem, redisItem *instanceItem
	for i := range listPayload.Instances {
		item := &listPayload.Instances[i]
		if item.External != nil && item.External.DefaultName == "gitea" {
			giteaItem = item
		}
		if item.External != nil && item.External.DefaultName == "local-redis" {
			redisItem = item
		}
	}
	if giteaItem == nil || redisItem == nil {
		t.Fatalf("missing expected external items: %+v", listPayload.Instances)
	}
	if giteaItem.Source != catalogSourceExternal || !discovery.IsExternalID(giteaItem.ID) {
		t.Fatalf("giteaItem source/id = %s / %s", giteaItem.Source, giteaItem.ID)
	}
	if giteaItem.IconURL != "/api/v1/catalog/apps/gitea/icon" || !giteaItem.External.ShowOnDesktop {
		t.Fatalf("giteaItem icon/desktop = %q / %v", giteaItem.IconURL, giteaItem.External.ShowOnDesktop)
	}
	if redisItem.External.ShowOnDesktop {
		t.Fatalf("headless redis should default to ShowOnDesktop=false")
	}

	// 2. GET /api/v1/instances/{id}/config returns read-only inspect with masked secret & loopback flag.
	cfgRes := env.request(t, http.MethodGet, "/api/v1/instances/"+giteaItem.ID+"/config", nil, cookie, "")
	if cfgRes.status != http.StatusOK {
		t.Fatalf("GET external config = %d, body = %s", cfgRes.status, cfgRes.body)
	}
	var cfgPayload instanceConfigResponse
	if err := decodeInto(cfgRes.body, &cfgPayload); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if !cfgPayload.ReadOnly || len(cfgPayload.Ports) != 1 || !cfgPayload.Ports[0].LoopbackOnly {
		t.Fatalf("external config = %+v", cfgPayload)
	}
	for _, envVar := range cfgPayload.ExternalEnv {
		if envVar.Key == "GITEA_SECRET_KEY" && (!envVar.Masked || strings.Contains(envVar.Value, "topsecret123")) {
			t.Fatalf("secret env leaked: %+v", envVar)
		}
	}

	// PUT config on external container is rejected with 409.
	if res := env.request(t, http.MethodPut, "/api/v1/instances/"+giteaItem.ID+"/config", map[string]any{}, cookie, csrf); res.status != http.StatusConflict {
		t.Fatalf("PUT external config = %d, want 409", res.status)
	}

	// 3. GET /api/v1/instances/{id}/logs returns demuxed, secret-redacted logs.
	logsRes := env.request(t, http.MethodGet, "/api/v1/instances/"+giteaItem.ID+"/logs?tail=50", nil, cookie, "")
	if logsRes.status != http.StatusOK {
		t.Fatalf("GET external logs = %d, body = %s", logsRes.status, logsRes.body)
	}
	var logsPayload instanceLogsResponse
	if err := decodeInto(logsRes.body, &logsPayload); err != nil {
		t.Fatalf("decode logs: %v", err)
	}
	if len(logsPayload.Lines) != 1 || strings.Contains(logsPayload.Lines[0].Text, "hidden") {
		t.Fatalf("external logs = %+v", logsPayload)
	}

	// 4. PATCH /api/v1/instances/{id}/external updates displayName, webUrl, and hidden flag.
	badURL := env.request(t, http.MethodPatch, "/api/v1/instances/"+giteaItem.ID+"/external", map[string]any{
		"webUrl": "javascript:alert(1)",
	}, cookie, csrf)
	if badURL.status != http.StatusBadRequest {
		t.Fatalf("javascript webUrl status = %d, want 400", badURL.status)
	}

	patchRes := env.request(t, http.MethodPatch, "/api/v1/instances/"+giteaItem.ID+"/external", map[string]any{
		"displayName": "代码仓库",
		"webUrl":      "https://git.home.lan",
		"hidden":      true,
	}, cookie, csrf)
	if patchRes.status != http.StatusOK {
		t.Fatalf("PATCH external = %d, body = %s", patchRes.status, patchRes.body)
	}
	var patched instanceItem
	if err := decodeInto(patchRes.body, &patched); err != nil {
		t.Fatalf("decode patched: %v", err)
	}
	if patched.Name != "代码仓库" || patched.External.WebURL != "https://git.home.lan" || !patched.External.Hidden {
		t.Fatalf("patched = %+v", patched)
	}

	// Default list now hides gitea and reports hiddenExternalCount=1; includeHidden=1 shows it again.
	afterHide := env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, "")
	var hiddenList instanceListResponse
	_ = decodeInto(afterHide.body, &hiddenList)
	if hiddenList.Count != 1 || hiddenList.HiddenExternalCount != 1 {
		t.Fatalf("after hide list = count:%d hidden:%d", hiddenList.Count, hiddenList.HiddenExternalCount)
	}
	withHidden := env.request(t, http.MethodGet, "/api/v1/instances?includeHidden=1", nil, cookie, "")
	var fullList instanceListResponse
	_ = decodeInto(withHidden.body, &fullList)
	if fullList.Count != 2 || fullList.HiddenExternalCount != 1 {
		t.Fatalf("includeHidden list = count:%d hidden:%d", fullList.Count, fullList.HiddenExternalCount)
	}

	// 5. POST /api/v1/instances/{id}/actions stop & start run through task engine cleanly.
	waitTask := func(taskID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			res := env.request(t, http.MethodGet, "/api/v1/tasks/"+taskID, nil, cookie, "")
			var tk model.Task
			if err := decodeInto(res.body, &tk); err == nil {
				if tk.Status == model.TaskStatusSucceeded {
					return
				}
				if tk.Status == model.TaskStatusFailed {
					t.Fatalf("task %s failed: %s", taskID, tk.ErrorMessage)
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("task %s timed out", taskID)
	}

	stopRes := env.request(t, http.MethodPost, "/api/v1/instances/"+giteaItem.ID+"/actions", map[string]any{"action": "stop"}, cookie, csrf)
	if stopRes.status != http.StatusAccepted {
		t.Fatalf("stop external = %d, body = %s", stopRes.status, stopRes.body)
	}
	var stopTask taskActionResponse
	_ = decodeInto(stopRes.body, &stopTask)
	waitTask(stopTask.TaskID)

	restartRes := env.request(t, http.MethodPost, "/api/v1/instances/"+giteaItem.ID+"/actions", map[string]any{"action": "restart"}, cookie, csrf)
	if restartRes.status != http.StatusAccepted {
		t.Fatalf("restart external = %d, body = %s", restartRes.status, restartRes.body)
	}
	var restartTask taskActionResponse
	_ = decodeInto(restartRes.body, &restartTask)
	waitTask(restartTask.TaskID)

	// 6. DELETE /api/v1/instances/{id} removes external container via Docker API.
	delRes := env.request(t, http.MethodDelete, "/api/v1/instances/"+giteaItem.ID, nil, cookie, csrf)
	if delRes.status != http.StatusAccepted {
		t.Fatalf("delete external = %d, body = %s", delRes.status, delRes.body)
	}
	var delTask taskActionResponse
	_ = decodeInto(delRes.body, &delTask)
	waitTask(delTask.TaskID)

	mu.Lock()
	calls := strings.Join(actionCalls, ",")
	mu.Unlock()
	if calls != "stop,restart,remove" {
		t.Fatalf("docker action calls = %q, want stop,restart,remove", calls)
	}

	// Backups overview remains isolated (does not include external containers).
	bkRes := env.request(t, http.MethodGet, "/api/v1/backups", nil, cookie, "")
	if bkRes.status != http.StatusOK || strings.Contains(string(bkRes.body), giteaItem.ID) {
		t.Fatalf("backups leaked external container: %d %s", bkRes.status, bkRes.body)
	}
}
