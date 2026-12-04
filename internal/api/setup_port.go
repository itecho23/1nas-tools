package api

import (
	"net/http"
	"strconv"
)

// PortControl lets the setup assistant move the panel's HTTP listener to
// another port. cmd/panel provides it; nil means the port cannot be changed.
type PortControl struct {
	// Editable is false for Docker deployments, where the host port is a
	// Compose mapping the panel cannot change from inside its container.
	Editable bool
	Reason   string
	// Reserve binds port without serving on it yet. commit starts serving on
	// the new port (the old listener is closed shortly afterwards) and
	// persists the choice; release frees the reservation.
	Reserve func(port int) (commit func(), release func(), err error)
}

type setupPortInfo struct {
	Current  int    `json:"current"`
	Editable bool   `json:"editable"`
	Reason   string `json:"reason,omitempty"`
}

func (s *Server) portInfo() setupPortInfo {
	info := setupPortInfo{Current: s.cfg.ListenPort()}
	if s.portControl != nil && s.portControl.Reserve != nil {
		info.Editable = s.portControl.Editable
		info.Reason = s.portControl.Reason
	} else {
		info.Reason = "当前运行方式不支持在这里修改端口"
	}
	return info
}

type portCheckResponse struct {
	Port      int    `json:"port"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

// checkPort reports whether port can be used, and why not.
func (s *Server) checkPort(port int) (bool, string) {
	if port < 1 || port > 65535 {
		return false, "端口范围为 1-65535"
	}
	if port == s.cfg.ListenPort() {
		return true, ""
	}
	info := s.portInfo()
	if !info.Editable {
		return false, info.Reason
	}
	_, release, err := s.portControl.Reserve(port)
	if err != nil {
		return false, "端口已被占用"
	}
	release()
	return true, ""
}

func (s *Server) handleSetupPortCheck(w http.ResponseWriter, r *http.Request) {
	if s.initialized.Load() {
		writeError(w, http.StatusConflict, CodeAlreadyInitialized, "管理器已经完成初始化", nil)
		return
	}
	port, err := strconv.Atoi(r.URL.Query().Get("port"))
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "port 必须是整数", nil)
		return
	}
	available, reason := s.checkPort(port)
	writeJSON(w, http.StatusOK, portCheckResponse{Port: port, Available: available, Reason: reason})
}
