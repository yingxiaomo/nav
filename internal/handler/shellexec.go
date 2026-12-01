package handler

import (
	"log/slog"
	"net/http"

	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/remote"
	"github.com/YingXiaoMo/nav/internal/secret"
)

// SSHExecRequest SSH 执行请求
type SSHExecRequest struct {
	Host    string `json:"host"`
	User    string `json:"user"`
	Pass    string `json:"pass"`
	Port    int    `json:"port,omitempty"`
	Command string `json:"command"`
}

// SSHExecResponse SSH 执行响应
type SSHExecResponse struct {
	Output string `json:"output"`
}

// SSHExec handles POST /api/v1/ssh/exec — 远程 SSH 命令执行（⌘K /ssh 用）
func (h *Handler) SSHExec() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req SSHExecRequest
		if !model.DecodeJSON(r, &req) || req.Command == "" {
			model.RespondError(w, http.StatusBadRequest, "请提供 SSH 连接信息和命令")
			return
		}

		pass, err := secret.Decrypt(req.Pass)
		if err != nil {
			model.RespondError(w, http.StatusBadRequest, "SSH 密码不可用，请检查服务端加密密钥")
			return
		}
		addr := sshAddr(req.Host, req.Port)

		exec := remote.NewSSHExec(h.HostKeys)
		output, err := exec.ExecSSHContext(r.Context(), addr, req.User, pass, req.Command)

		if err != nil {
			slog.Error("SSH 执行失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "SSH 执行失败: "+err.Error())
			return
		}

		model.RespondJSON(w, http.StatusOK, SSHExecResponse{Output: output})
	}
}
