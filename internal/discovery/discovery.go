// Package discovery discovers unmanaged host Docker containers and Compose
// projects so 1NAS-TOOLS can display and control existing workloads without
// modifying, recreating or disrupting them.
package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/host"
	"github.com/itecho23/1nas-tools/internal/model"
)

const (
	// ExternalIDPrefix identifies synthetic IDs assigned to discovered external
	// Docker workloads so routes under /api/v1/instances/{id} can dispatch cleanly.
	ExternalIDPrefix = "ext_"

	// ShowDesktopAuto shows an external workload on the Desktop when it exposes
	// a published port or has a user-configured WebURL.
	ShowDesktopAuto = -1
	ShowDesktopHide = 0
	ShowDesktopShow = 1

	// KindCompose indicates multiple or single containers grouped by a
	// com.docker.compose.project label.
	KindCompose = "compose"
	// KindContainer indicates a standalone container without a compose project label.
	KindContainer = "container"

	labelManaged        = "io.app-panel.managed"
	labelInstance       = "io.app-panel.instance"
	labelUpdater        = "io.app-panel.updater"
	labelComposeProject = "com.docker.compose.project"
	labelComposeService = "com.docker.compose.service"
	labelComposeWorkDir = "com.docker.compose.project.working_dir"
	labelComposeFiles   = "com.docker.compose.project.config_files"

	defaultCacheTTL = 3 * time.Second
)

// IsExternalID reports whether id refers to a discovered external workload.
func IsExternalID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), ExternalIDPrefix)
}

// ExternalIDForGroup returns the stable synthetic ID for groupKey.
func ExternalIDForGroup(groupKey string) string {
	sum := sha256.Sum256([]byte(groupKey))
	return ExternalIDPrefix + hex.EncodeToString(sum[:8])
}

// DockerBackend is the subset of Docker Engine API calls required by discovery.
// *host.DockerClient satisfies this interface in production; tests inject fakes.
type DockerBackend interface {
	Get(ctx context.Context, path string, out any) ([]byte, error)
	ContainerInspect(ctx context.Context, id string, out any) error
	ContainerStart(ctx context.Context, id string) error
	ContainerStop(ctx context.Context, id string, timeout time.Duration) error
	ContainerRestart(ctx context.Context, id string, timeout time.Duration) error
	ContainerRemove(ctx context.Context, id string, force bool) error
	ContainerLogs(ctx context.Context, id string, query url.Values) ([]byte, error)
}

// Pref stores user-customised display preferences for one discovered workload.
type Pref struct {
	GroupKey    string `json:"groupKey"`
	DisplayName string `json:"displayName,omitempty"`
	IconColor   string `json:"iconColor,omitempty"`
	WebURL      string `json:"webUrl,omitempty"`
	ShowDesktop int    `json:"showDesktop"`
	Hidden      bool   `json:"hidden,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

// ContainerRef describes one container belonging to a discovered workload.
type ContainerRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Service string `json:"service"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Status  string `json:"status"`
}

// ExternalApp is one discovered external Docker container or Compose project.
type ExternalApp struct {
	ID                string                `json:"id"`
	GroupKey          string                `json:"groupKey"`
	Kind              string                `json:"kind"`
	Name              string                `json:"name"`
	DefaultName       string                `json:"defaultName"`
	MatchedAppID      string                `json:"matchedAppId,omitempty"`
	IconColor         string                `json:"iconColor,omitempty"`
	Image             string                `json:"image"`
	Status            string                `json:"status"`
	CreatedAt         time.Time             `json:"createdAt"`
	Ports             []model.InstancePort  `json:"ports,omitempty"`
	Mounts            []model.InstanceMount `json:"mounts,omitempty"`
	Containers        []ContainerRef        `json:"containers"`
	ComposeProject    string                `json:"composeProject,omitempty"`
	ComposeWorkingDir string                `json:"composeWorkingDir,omitempty"`
	ComposeFiles      []string              `json:"composeFiles,omitempty"`
	WebURL            string                `json:"webUrl,omitempty"`
	ShowDesktopMode   int                   `json:"showDesktopMode"`
	ShowOnDesktop     bool                  `json:"showOnDesktop"`
	Hidden            bool                  `json:"hidden"`
}

// EnvItem is one environment variable inspected from an external container.
type EnvItem struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	Masked    bool   `json:"masked,omitempty"`
	Container string `json:"container,omitempty"`
}

// ContainerInspectSummary is read-only runtime metadata for one container.
type ContainerInspectSummary struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Service       string `json:"service"`
	Image         string `json:"image"`
	State         string `json:"state"`
	Status        string `json:"status"`
	NetworkMode   string `json:"networkMode,omitempty"`
	RestartPolicy string `json:"restartPolicy,omitempty"`
}

// InspectPort is one published port reported by inspect.
type InspectPort struct {
	Name          string `json:"name"`
	HostPort      int    `json:"hostPort"`
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol"`
	BindIP        string `json:"bindIp,omitempty"`
	LoopbackOnly  bool   `json:"loopbackOnly,omitempty"`
}

// InspectMount is one mount reported by inspect.
type InspectMount struct {
	Role     string `json:"role"`
	HostPath string `json:"hostPath,omitempty"`
	Target   string `json:"target"`
	Mode     string `json:"mode"`
	Type     string `json:"type"`
}

// InspectDetails holds read-only runtime configuration of an external workload.
type InspectDetails struct {
	Ports      []InspectPort             `json:"ports"`
	Mounts     []InspectMount            `json:"mounts"`
	Env        []EnvItem                 `json:"env"`
	Containers []ContainerInspectSummary `json:"containers"`
}

// Options configures a discovery Service.
type Options struct {
	DockerHost string
	Backend    DockerBackend
	CacheTTL   time.Duration
	Now        func() time.Time
}

// Service discovers and manages unmanaged host Docker workloads.
type Service struct {
	dockerHost string
	backend    DockerBackend
	cacheTTL   time.Duration
	now        func() time.Time

	clientMu sync.Mutex
	cacheMu  sync.Mutex
	cachedAt time.Time
	cached   []dockerContainer
	cacheOK  bool

	matcherMu      sync.Mutex
	matcherVersion string
	matcherDir     string
	matcherCount   int
	matcherMap     map[string]string
}

// New creates a discovery Service. It never fails when Docker is unavailable;
// errors are deferred to call time so panel startup is never blocked.
func New(opts Options) *Service {
	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = defaultCacheTTL
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		dockerHost: strings.TrimSpace(opts.DockerHost),
		backend:    opts.Backend,
		cacheTTL:   ttl,
		now:        now,
	}
}

func (s *Service) client() (DockerBackend, error) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	if s.backend != nil {
		return s.backend, nil
	}
	if s.dockerHost == "" {
		return nil, errors.New("DOCKER_HOST 未配置")
	}
	c, err := host.NewDockerClient(s.dockerHost)
	if err != nil {
		return nil, err
	}
	s.backend = c
	return c, nil
}

// Invalidate clears the short-lived container list cache so the next Discover
// reads fresh state from Docker immediately.
func (s *Service) Invalidate() {
	s.cacheMu.Lock()
	s.cacheOK = false
	s.cached = nil
	s.cacheMu.Unlock()
}

type dockerContainer struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	Created int64             `json:"Created"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
	Ports   []dockerPort      `json:"Ports"`
	Mounts  []dockerMount     `json:"Mounts"`
}

type dockerPort struct {
	IP          string `json:"IP"`
	PrivatePort int    `json:"PrivatePort"`
	PublicPort  int    `json:"PublicPort"`
	Type        string `json:"Type"`
}

type dockerMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	Mode        string `json:"Mode"`
	RW          bool   `json:"RW"`
}

func (s *Service) listRawContainers(ctx context.Context, forceRefresh bool) ([]dockerContainer, error) {
	if !forceRefresh {
		s.cacheMu.Lock()
		if s.cacheOK && s.now().Sub(s.cachedAt) < s.cacheTTL {
			out := append([]dockerContainer(nil), s.cached...)
			s.cacheMu.Unlock()
			return out, nil
		}
		s.cacheMu.Unlock()
	}

	c, err := s.client()
	if err != nil {
		return nil, err
	}
	listCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var containers []dockerContainer
	if _, err := c.Get(listCtx, "/containers/json?all=1", &containers); err != nil {
		return nil, err
	}

	s.cacheMu.Lock()
	s.cached = append([]dockerContainer(nil), containers...)
	s.cachedAt = s.now()
	s.cacheOK = true
	s.cacheMu.Unlock()
	return containers, nil
}

// DiscoverParams supplies panel context needed to filter, enrich and apply user
// preferences to discovered Docker workloads.
type DiscoverParams struct {
	ManagedIDs      map[string]struct{}
	SelfContainerID string
	Catalog         *catalog.Catalog
	Prefs           map[string]Pref
	ForceRefresh    bool
}

// Discover returns all unmanaged external Docker workloads (including hidden
// ones; callers filter by ExternalApp.Hidden when needed).
func (s *Service) Discover(ctx context.Context, params DiscoverParams) ([]ExternalApp, error) {
	containers, err := s.listRawContainers(ctx, params.ForceRefresh)
	if err != nil {
		return nil, err
	}
	imageMatcher := s.catalogImageMap(params.Catalog)

	type groupAcc struct {
		groupKey    string
		kind        string
		defaultName string
		project     string
		workingDir  string
		configFiles []string
		containers  []dockerContainer
	}
	groups := make(map[string]*groupAcc)
	order := make([]string, 0)

	for _, ctr := range containers {
		if shouldSkipContainer(ctr, params.ManagedIDs, params.SelfContainerID) {
			continue
		}
		project := strings.TrimSpace(ctr.Labels[labelComposeProject])
		var groupKey, kind, defaultName string
		if project != "" {
			groupKey = "project:" + project
			kind = KindCompose
			defaultName = project
		} else {
			name := cleanContainerName(ctr.Names, ctr.ID)
			groupKey = "container:" + name
			kind = KindContainer
			defaultName = name
		}
		acc, exists := groups[groupKey]
		if !exists {
			acc = &groupAcc{
				groupKey:    groupKey,
				kind:        kind,
				defaultName: defaultName,
				project:     project,
			}
			groups[groupKey] = acc
			order = append(order, groupKey)
		}
		if acc.workingDir == "" {
			acc.workingDir = strings.TrimSpace(ctr.Labels[labelComposeWorkDir])
		}
		if len(acc.configFiles) == 0 {
			if rawFiles := strings.TrimSpace(ctr.Labels[labelComposeFiles]); rawFiles != "" {
				for _, part := range strings.Split(rawFiles, ",") {
					if part = strings.TrimSpace(part); part != "" {
						acc.configFiles = append(acc.configFiles, part)
					}
				}
			}
		}
		acc.containers = append(acc.containers, ctr)
	}

	result := make([]ExternalApp, 0, len(order))
	for _, key := range order {
		acc := groups[key]
		id := ExternalIDForGroup(acc.groupKey)
		pref, hasPref := params.Prefs[acc.groupKey]

		// Sort containers deterministically by service/name.
		sort.SliceStable(acc.containers, func(i, j int) bool {
			return containerServiceName(acc.containers[i]) < containerServiceName(acc.containers[j])
		})

		refs := make([]ContainerRef, 0, len(acc.containers))
		var earliest int64
		matchedAppID := ""
		primaryImage := ""

		for _, ctr := range acc.containers {
			if earliest == 0 || (ctr.Created > 0 && ctr.Created < earliest) {
				earliest = ctr.Created
			}
			svcName := containerServiceName(ctr)
			refs = append(refs, ContainerRef{
				ID:      ctr.ID,
				Name:    cleanContainerName(ctr.Names, ctr.ID),
				Service: svcName,
				Image:   ctr.Image,
				State:   strings.ToLower(strings.TrimSpace(ctr.State)),
				Status:  strings.TrimSpace(ctr.Status),
			})
			if matched := matchCatalogApp(ctr.Image, imageMatcher); matched != "" && matchedAppID == "" {
				matchedAppID = matched
				primaryImage = ctr.Image
			}
			if primaryImage == "" && !isInfraImage(ctr.Image) {
				primaryImage = ctr.Image
			}
		}
		if primaryImage == "" && len(acc.containers) > 0 {
			primaryImage = acc.containers[0].Image
		}

		ports := aggregatePorts(id, acc.containers)
		mounts := aggregateMounts(id, acc.containers)
		status := aggregateStatus(acc.containers)

		displayName := acc.defaultName
		if hasPref && strings.TrimSpace(pref.DisplayName) != "" {
			displayName = strings.TrimSpace(pref.DisplayName)
		}
		showMode := ShowDesktopAuto
		if hasPref && (pref.ShowDesktop == ShowDesktopHide || pref.ShowDesktop == ShowDesktopShow || pref.ShowDesktop == ShowDesktopAuto) {
			showMode = pref.ShowDesktop
		}
		webURL := ""
		iconColor := ""
		hidden := false
		if hasPref {
			webURL = strings.TrimSpace(pref.WebURL)
			iconColor = strings.TrimSpace(pref.IconColor)
			hidden = pref.Hidden
		}
		showOnDesktop := computeShowOnDesktop(showMode, webURL, ports)

		createdAt := time.Time{}
		if earliest > 0 {
			createdAt = time.Unix(earliest, 0).UTC()
		}

		result = append(result, ExternalApp{
			ID:                id,
			GroupKey:          acc.groupKey,
			Kind:              acc.kind,
			Name:              displayName,
			DefaultName:       acc.defaultName,
			MatchedAppID:      matchedAppID,
			IconColor:         iconColor,
			Image:             primaryImage,
			Status:            status,
			CreatedAt:         createdAt,
			Ports:             ports,
			Mounts:            mounts,
			Containers:        refs,
			ComposeProject:    acc.project,
			ComposeWorkingDir: acc.workingDir,
			ComposeFiles:      acc.configFiles,
			WebURL:            webURL,
			ShowDesktopMode:   showMode,
			ShowOnDesktop:     showOnDesktop,
			Hidden:            hidden,
		})
	}

	sort.SliceStable(result, func(i, j int) bool {
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})
	return result, nil
}

func computeShowOnDesktop(mode int, webURL string, ports []model.InstancePort) bool {
	switch mode {
	case ShowDesktopShow:
		return true
	case ShowDesktopHide:
		return false
	default:
		return webURL != "" || len(ports) > 0
	}
}

func shouldSkipContainer(ctr dockerContainer, managedIDs map[string]struct{}, selfContainerID string) bool {
	if selfContainerID != "" && matchesContainerID(ctr.ID, selfContainerID) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(ctr.Labels[labelManaged]), "true") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(ctr.Labels[labelUpdater]), "true") {
		return true
	}
	if instID := strings.TrimSpace(ctr.Labels[labelInstance]); instID != "" {
		if _, ok := managedIDs[instID]; ok {
			return true
		}
	}
	if project := strings.TrimSpace(ctr.Labels[labelComposeProject]); project != "" {
		if _, ok := managedIDs[project]; ok {
			return true
		}
	}
	name := strings.ToLower(cleanContainerName(ctr.Names, ctr.ID))
	if name == "1nas-tools" || strings.HasPrefix(name, "1nas-tools-updater") || strings.HasPrefix(name, "1nas-update-") {
		return true
	}
	repo := normalizeImageRepo(ctr.Image)
	if repo == "1nas-tools" || strings.HasSuffix(repo, "/1nas-tools") {
		return true
	}
	return false
}

func matchesContainerID(a, b string) bool {
	a = strings.ToLower(strings.TrimSpace(a))
	b = strings.ToLower(strings.TrimSpace(b))
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if len(a) >= 12 && strings.HasPrefix(b, a) {
		return true
	}
	if len(b) >= 12 && strings.HasPrefix(a, b) {
		return true
	}
	return false
}

func cleanContainerName(names []string, id string) string {
	for _, raw := range names {
		trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "/")
		if trimmed != "" {
			return trimmed
		}
	}
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func containerServiceName(ctr dockerContainer) string {
	if svc := strings.TrimSpace(ctr.Labels[labelComposeService]); svc != "" {
		return svc
	}
	return cleanContainerName(ctr.Names, ctr.ID)
}

func aggregateStatus(containers []dockerContainer) string {
	anyRunning := false
	anyFailed := false
	for _, ctr := range containers {
		state := strings.ToLower(strings.TrimSpace(ctr.State))
		statusText := strings.ToLower(strings.TrimSpace(ctr.Status))
		switch state {
		case "running":
			if strings.Contains(statusText, "(unhealthy)") {
				anyFailed = true
			} else {
				anyRunning = true
			}
		case "restarting", "dead":
			anyFailed = true
		case "exited":
			if exitedNonZero(statusText) {
				anyFailed = true
			}
		}
	}
	if anyFailed {
		return model.InstanceStatusFailed
	}
	if anyRunning {
		return model.InstanceStatusRunning
	}
	return model.InstanceStatusStopped
}

func exitedNonZero(statusText string) bool {
	idx := strings.Index(statusText, "exited (")
	if idx < 0 {
		return false
	}
	rest := statusText[idx+len("exited ("):]
	end := strings.IndexByte(rest, ')')
	if end <= 0 {
		return false
	}
	code := strings.TrimSpace(rest[:end])
	return code != "" && code != "0"
}

// IsLoopbackIP reports whether bindIP only listens on host loopback.
func IsLoopbackIP(bindIP string) bool {
	ip := strings.TrimSpace(bindIP)
	return ip == "127.0.0.1" || ip == "::1" || strings.EqualFold(ip, "localhost")
}

func aggregatePorts(instanceID string, containers []dockerContainer) []model.InstancePort {
	type portKey struct {
		hostPort      int
		containerPort int
		protocol      string
	}
	byKey := make(map[portKey]model.InstancePort)
	for _, ctr := range containers {
		svc := containerServiceName(ctr)
		for _, p := range ctr.Ports {
			if p.PublicPort <= 0 || p.PrivatePort <= 0 {
				continue
			}
			proto := strings.ToLower(strings.TrimSpace(p.Type))
			if proto == "" {
				proto = "tcp"
			}
			ip := strings.TrimSpace(p.IP)
			key := portKey{hostPort: p.PublicPort, containerPort: p.PrivatePort, protocol: proto}
			candidate := model.InstancePort{
				InstanceID:    instanceID,
				Name:          fmt.Sprintf("%s-%d", svc, p.PrivatePort),
				HostPort:      p.PublicPort,
				ContainerPort: p.PrivatePort,
				Protocol:      proto,
				BindIP:        ip,
			}
			existing, ok := byKey[key]
			if !ok {
				byKey[key] = candidate
				continue
			}
			// Prefer non-loopback IPv4 over IPv6 "::" / "::1" duplicate bindings.
			if preferBindIP(candidate.BindIP, existing.BindIP) {
				byKey[key] = candidate
			}
		}
	}
	ports := make([]model.InstancePort, 0, len(byKey))
	for _, port := range byKey {
		ports = append(ports, port)
	}
	sort.SliceStable(ports, func(i, j int) bool {
		li := IsLoopbackIP(ports[i].BindIP)
		lj := IsLoopbackIP(ports[j].BindIP)
		if li != lj {
			return !li
		}
		wi := isLikelyWebPort(ports[i].ContainerPort) || isLikelyWebPort(ports[i].HostPort)
		wj := isLikelyWebPort(ports[j].ContainerPort) || isLikelyWebPort(ports[j].HostPort)
		if wi != wj {
			return wi
		}
		if ports[i].Protocol != ports[j].Protocol {
			return ports[i].Protocol == "tcp"
		}
		return ports[i].HostPort < ports[j].HostPort
	})
	return ports
}

func preferBindIP(candidate, existing string) bool {
	candV6 := strings.Contains(candidate, ":")
	existV6 := strings.Contains(existing, ":")
	if candV6 != existV6 {
		return !candV6
	}
	if IsLoopbackIP(existing) && !IsLoopbackIP(candidate) {
		return true
	}
	return false
}

func isLikelyWebPort(port int) bool {
	switch port {
	case 80, 443, 3000, 3001, 5000, 5244, 7878, 8000, 8080, 8081, 8096, 8123, 8384, 8443, 8888, 8989, 9000, 9091:
		return true
	default:
		return false
	}
}

func aggregateMounts(instanceID string, containers []dockerContainer) []model.InstanceMount {
	seen := make(map[string]struct{})
	mounts := make([]model.InstanceMount, 0)
	for _, ctr := range containers {
		svc := containerServiceName(ctr)
		for _, m := range ctr.Mounts {
			target := strings.TrimSpace(m.Destination)
			if target == "" {
				continue
			}
			hostPath := strings.TrimSpace(m.Source)
			if strings.EqualFold(m.Type, "volume") && strings.TrimSpace(m.Name) != "" {
				hostPath = strings.TrimSpace(m.Name)
			}
			key := svc + "|" + target + "|" + hostPath
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			mode := "rw"
			if !m.RW {
				mode = "ro"
			}
			mounts = append(mounts, model.InstanceMount{
				InstanceID: instanceID,
				Role:       mountRole(svc, target, len(containers) > 1),
				HostPath:   hostPath,
				Target:     target,
				Mode:       mode,
			})
		}
	}
	return mounts
}

func mountRole(service, target string, multi bool) string {
	base := strings.Trim(strings.TrimSpace(target), "/")
	if base == "" {
		base = "root"
	} else if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	if multi && service != "" {
		return service + ":" + base
	}
	return base
}

/* ---------- Direct container lifecycle operations ---------- */

// Start starts every container in app.
func (s *Service) Start(ctx context.Context, app ExternalApp) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	for _, ctr := range app.Containers {
		if err := c.ContainerStart(ctx, ctr.ID); err != nil {
			s.Invalidate()
			return fmt.Errorf("启动容器 %s 失败: %w", ctr.Name, err)
		}
	}
	s.Invalidate()
	return nil
}

// Stop stops every container in app.
func (s *Service) Stop(ctx context.Context, app ExternalApp) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	for _, ctr := range app.Containers {
		if err := c.ContainerStop(ctx, ctr.ID, 15*time.Second); err != nil {
			s.Invalidate()
			return fmt.Errorf("停止容器 %s 失败: %w", ctr.Name, err)
		}
	}
	s.Invalidate()
	return nil
}

// Restart restarts every container in app.
func (s *Service) Restart(ctx context.Context, app ExternalApp) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	for _, ctr := range app.Containers {
		if err := c.ContainerRestart(ctx, ctr.ID, 15*time.Second); err != nil {
			s.Invalidate()
			return fmt.Errorf("重启容器 %s 失败: %w", ctr.Name, err)
		}
	}
	s.Invalidate()
	return nil
}

// Remove stops (if needed) and removes every container in app while preserving
// volumes and host bind-mounted directories.
func (s *Service) Remove(ctx context.Context, app ExternalApp) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	for _, ctr := range app.Containers {
		if err := c.ContainerRemove(ctx, ctr.ID, true); err != nil {
			s.Invalidate()
			return fmt.Errorf("删除容器 %s 失败: %w", ctr.Name, err)
		}
	}
	s.Invalidate()
	return nil
}

/* ---------- Container inspect (read-only config + redacted env) ---------- */

type dockerInspectPayload struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Config struct {
		Image string   `json:"Image"`
		Env   []string `json:"Env"`
		Tty   bool     `json:"Tty"`
	} `json:"Config"`
	State struct {
		Status string `json:"Status"`
	} `json:"State"`
	HostConfig struct {
		NetworkMode   string `json:"NetworkMode"`
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
	Mounts []dockerMount `json:"Mounts"`
}

// Inspect gathers read-only runtime configuration and redacted environment
// variables for every container in app.
func (s *Service) Inspect(ctx context.Context, app ExternalApp) (*InspectDetails, error) {
	c, err := s.client()
	if err != nil {
		return nil, err
	}
	ports := make([]InspectPort, 0, len(app.Ports))
	for _, p := range app.Ports {
		ports = append(ports, InspectPort{
			Name:          p.Name,
			HostPort:      p.HostPort,
			ContainerPort: p.ContainerPort,
			Protocol:      p.Protocol,
			BindIP:        p.BindIP,
			LoopbackOnly:  IsLoopbackIP(p.BindIP),
		})
	}
	details := &InspectDetails{
		Ports:      ports,
		Mounts:     []InspectMount{},
		Env:        []EnvItem{},
		Containers: make([]ContainerInspectSummary, 0, len(app.Containers)),
	}
	seenMount := make(map[string]struct{})
	redactor := compose.NewRedactor()
	multi := len(app.Containers) > 1

	for _, ref := range app.Containers {
		var raw dockerInspectPayload
		if err := c.ContainerInspect(ctx, ref.ID, &raw); err != nil {
			return nil, fmt.Errorf("检查容器 %s 失败: %w", ref.Name, err)
		}
		image := strings.TrimSpace(raw.Config.Image)
		if image == "" {
			image = ref.Image
		}
		state := strings.TrimSpace(raw.State.Status)
		if state == "" {
			state = ref.State
		}
		details.Containers = append(details.Containers, ContainerInspectSummary{
			ID:            shortID(ref.ID),
			Name:          ref.Name,
			Service:       ref.Service,
			Image:         image,
			State:         state,
			Status:        ref.Status,
			NetworkMode:   strings.TrimSpace(raw.HostConfig.NetworkMode),
			RestartPolicy: strings.TrimSpace(raw.HostConfig.RestartPolicy.Name),
		})
		for _, m := range raw.Mounts {
			target := strings.TrimSpace(m.Destination)
			if target == "" {
				continue
			}
			mType := strings.ToLower(strings.TrimSpace(m.Type))
			if mType == "" {
				mType = "bind"
			}
			hostPath := strings.TrimSpace(m.Source)
			if mType == "volume" && strings.TrimSpace(m.Name) != "" {
				hostPath = strings.TrimSpace(m.Name)
			}
			key := ref.Service + "|" + mType + "|" + target + "|" + hostPath
			if _, ok := seenMount[key]; ok {
				continue
			}
			seenMount[key] = struct{}{}
			mode := "rw"
			if !m.RW {
				mode = "ro"
			}
			details.Mounts = append(details.Mounts, InspectMount{
				Role:     mountRole(ref.Service, target, multi),
				HostPath: hostPath,
				Target:   target,
				Mode:     mode,
				Type:     mType,
			})
		}
		for _, pair := range raw.Config.Env {
			k, v, ok := strings.Cut(pair, "=")
			if !ok || strings.TrimSpace(k) == "" {
				continue
			}
			item := EnvItem{Key: k}
			if multi {
				item.Container = ref.Service
			}
			if IsSensitiveEnvKey(k) {
				item.Value = "••••••••"
				item.Masked = true
			} else {
				redacted := redactor.Redact(v)
				item.Value = redacted
				item.Masked = redacted != v
			}
			details.Env = append(details.Env, item)
		}
	}
	return details, nil
}

func shortID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// IsSensitiveEnvKey reports whether an environment variable name likely holds a
// credential or secret that must be masked before returning to the browser.
func IsSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	for _, token := range []string{
		"PASSWORD", "PASSWD", "SECRET", "TOKEN", "API_KEY", "APIKEY",
		"ACCESS_KEY", "PRIVATE_KEY", "CREDENTIAL", "AUTH", "JWT", "COOKIE",
		"DATABASE_URL", "DB_PASS", "MYSQL_ROOT", "POSTGRES_PASS", "REDIS_PASS",
		"DSN", "SIGNING_KEY", "ENCRYPTION_KEY", "MASTER_KEY",
	} {
		if strings.Contains(upper, token) {
			return true
		}
	}
	return strings.HasSuffix(upper, "_PASS") || strings.HasSuffix(upper, "_KEY")
}

/* ---------- Container logs (multiplexed & TTY aware, redacted) ---------- */

// Logs reads and parses logs from one service (or all containers) in app.
func (s *Service) Logs(ctx context.Context, app ExternalApp, opts compose.LogOptions) ([]compose.LogLine, error) {
	c, err := s.client()
	if err != nil {
		return nil, err
	}
	tail := opts.Tail
	if tail <= 0 {
		tail = 200
	}
	if tail > compose.MaxLogTail {
		tail = compose.MaxLogTail
	}
	targets := app.Containers
	if service := strings.TrimSpace(opts.Service); service != "" {
		filtered := make([]ContainerRef, 0, 1)
		for _, ctr := range app.Containers {
			if ctr.Service == service || ctr.Name == service {
				filtered = append(filtered, ctr)
			}
		}
		if len(filtered) == 0 {
			return nil, fmt.Errorf("实例没有服务：%s", service)
		}
		targets = filtered
	}

	query := url.Values{}
	query.Set("stdout", "1")
	query.Set("stderr", "1")
	query.Set("timestamps", "1")
	query.Set("tail", strconv.Itoa(tail))
	if since := strings.TrimSpace(opts.Since); since != "" {
		resolved, err := resolveDockerSince(since, s.now())
		if err != nil {
			return nil, err
		}
		query.Set("since", resolved)
	}

	redactor := compose.NewRedactor()
	all := make([]compose.LogLine, 0)
	for _, ctr := range targets {
		raw, err := c.ContainerLogs(ctx, ctr.ID, query)
		if err != nil {
			return nil, fmt.Errorf("读取容器 %s 日志失败: %w", ctr.Name, err)
		}
		decoded := DecodeDockerLogStream(raw)
		parsed := parseContainerLogLines(decoded, ctr.Service, redactor)
		all = append(all, parsed...)
	}
	if len(targets) > 1 {
		sort.SliceStable(all, func(i, j int) bool {
			if all[i].Time == "" || all[j].Time == "" {
				return false
			}
			return all[i].Time < all[j].Time
		})
	}
	return all, nil
}

func resolveDockerSince(since string, now time.Time) (string, error) {
	if d, err := time.ParseDuration(since); err == nil && d > 0 {
		return strconv.FormatInt(now.Add(-d).Unix(), 10), nil
	}
	if ts, err := time.Parse(time.RFC3339Nano, since); err == nil {
		return strconv.FormatInt(ts.Unix(), 10), nil
	}
	if ts, err := time.Parse(time.RFC3339, since); err == nil {
		return strconv.FormatInt(ts.Unix(), 10), nil
	}
	return "", fmt.Errorf("since 参数无效: %s", since)
}

// DecodeDockerLogStream strips Docker's 8-byte multiplexed stdout/stderr frame
// headers when present, falling back to raw text for TTY containers.
func DecodeDockerLogStream(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if !looksMultiplexed(raw) {
		return string(raw)
	}
	var out strings.Builder
	out.Grow(len(raw))
	offset := 0
	for offset+8 <= len(raw) {
		stream := raw[offset]
		if (stream != 1 && stream != 2 && stream != 0) || raw[offset+1] != 0 || raw[offset+2] != 0 || raw[offset+3] != 0 {
			// Fallback: append remaining raw bytes rather than silently dropping data.
			out.Write(raw[offset:])
			break
		}
		size := int(binary.BigEndian.Uint32(raw[offset+4 : offset+8]))
		offset += 8
		if size < 0 || offset+size > len(raw) {
			out.Write(raw[offset:])
			break
		}
		out.Write(raw[offset : offset+size])
		offset += size
	}
	return out.String()
}

func looksMultiplexed(raw []byte) bool {
	if len(raw) < 8 {
		return false
	}
	stream := raw[0]
	if (stream != 1 && stream != 2) || raw[1] != 0 || raw[2] != 0 || raw[3] != 0 {
		return false
	}
	size := int(binary.BigEndian.Uint32(raw[4:8]))
	return size >= 0 && 8+size <= len(raw)
}

func parseContainerLogLines(decoded, containerName string, redactor *compose.Redactor) []compose.LogLine {
	lines := make([]compose.LogLine, 0)
	for _, raw := range strings.Split(strings.ReplaceAll(decoded, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		line := compose.LogLine{Container: containerName}
		if stamp, rest, ok := strings.Cut(raw, " "); ok && looksRFC3339(stamp) {
			line.Time = stamp
			line.Text = redactor.Redact(rest)
		} else if looksRFC3339(raw) {
			line.Time = raw
			line.Text = ""
		} else {
			line.Text = redactor.Redact(raw)
		}
		lines = append(lines, line)
	}
	return lines
}

func looksRFC3339(value string) bool {
	if len(value) < 20 {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

/* ---------- Catalog image → icon matcher ---------- */

var composeImageLineRe = regexp.MustCompile(`(?m)^\s*image:\s*["']?([^"'\s#]+)["']?`)

func (s *Service) catalogImageMap(cat *catalog.Catalog) map[string]string {
	if cat == nil || len(cat.Apps) == 0 {
		return nil
	}
	s.matcherMu.Lock()
	defer s.matcherMu.Unlock()
	if s.matcherMap != nil && s.matcherVersion == cat.Version && s.matcherDir == cat.Dir && s.matcherCount == len(cat.Apps) {
		return s.matcherMap
	}
	mapping := make(map[string]string, len(cat.Apps)*2)
	for _, app := range cat.Apps {
		dir := cat.AppDir(app.ID)
		if dir == "" || app.Compose == "" {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, app.Compose))
		if err != nil {
			continue
		}
		for _, match := range composeImageLineRe.FindAllSubmatch(body, -1) {
			img := strings.TrimSpace(string(match[1]))
			if img == "" || strings.Contains(img, "${") {
				continue
			}
			repo := normalizeImageRepo(img)
			if repo == "" || isInfraImage(repo) {
				continue
			}
			if _, exists := mapping[repo]; !exists {
				mapping[repo] = app.ID
			}
			// Also register short repo without registry host (e.g. linuxserver/qbittorrent).
			if short := stripRegistryHost(repo); short != "" && short != repo && !isInfraImage(short) {
				if _, exists := mapping[short]; !exists {
					mapping[short] = app.ID
				}
			}
		}
	}
	s.matcherVersion = cat.Version
	s.matcherDir = cat.Dir
	s.matcherCount = len(cat.Apps)
	s.matcherMap = mapping
	return mapping
}

func matchCatalogApp(image string, imageMap map[string]string) string {
	if len(imageMap) == 0 {
		return ""
	}
	repo := normalizeImageRepo(image)
	if repo == "" || isInfraImage(repo) {
		return ""
	}
	if appID, ok := imageMap[repo]; ok {
		return appID
	}
	if short := stripRegistryHost(repo); short != "" {
		if appID, ok := imageMap[short]; ok {
			return appID
		}
	}
	return ""
}

// normalizeImageRepo strips digest, tag and docker.io/library prefixes so
// "docker.io/gitea/gitea:1.22.6" and "gitea/gitea:latest" both map to "gitea/gitea".
func normalizeImageRepo(ref string) string {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if ref == "" {
		return ""
	}
	if idx := strings.IndexByte(ref, '@'); idx >= 0 {
		ref = ref[:idx]
	}
	lastSlash := strings.LastIndexByte(ref, '/')
	lastColon := strings.LastIndexByte(ref, ':')
	if lastColon > lastSlash {
		ref = ref[:lastColon]
	}
	ref = strings.TrimPrefix(ref, "docker.io/")
	ref = strings.TrimPrefix(ref, "registry-1.docker.io/")
	ref = strings.TrimPrefix(ref, "index.docker.io/")
	ref = strings.TrimPrefix(ref, "library/")
	return strings.Trim(ref, "/")
}

func stripRegistryHost(repo string) string {
	first, rest, ok := strings.Cut(repo, "/")
	if !ok {
		return repo
	}
	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return strings.TrimPrefix(rest, "library/")
	}
	return repo
}

var infraImageNames = map[string]struct{}{
	"postgres": {}, "mariadb": {}, "mysql": {}, "redis": {}, "valkey": {},
	"mongo": {}, "memcached": {}, "sqlite": {}, "alpine": {}, "busybox": {},
	"ubuntu": {}, "debian": {}, "nginx": {}, "caddy": {}, "traefik": {},
	"docker": {}, "dind": {}, "registry": {}, "watchtower": {},
}

func isInfraImage(image string) bool {
	repo := stripRegistryHost(normalizeImageRepo(image))
	if repo == "" {
		return false
	}
	if _, ok := infraImageNames[repo]; ok {
		return true
	}
	if idx := strings.LastIndexByte(repo, '/'); idx >= 0 {
		if _, ok := infraImageNames[repo[idx+1:]]; ok {
			return true
		}
	}
	return false
}
