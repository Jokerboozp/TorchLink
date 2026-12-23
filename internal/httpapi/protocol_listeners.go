package httpapi

import (
	"context"
	"errors"
	"iot-platform/internal/protocolruntime"
	"net"
	"net/http"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/protocolworker"
)

type protocolCommander interface {
	Command(context.Context, string, string, string, map[string]any) (map[string]any, error)
}

func (s *Server) SetProtocolListeners(listeners protocolCommander) {
	s.protocolListeners = listeners
	if status, ok := listeners.(interface {
		Status(string, string) (string, string, int64)
	}); ok {
		s.onboarding.ListenerStatus = status.Status
	}
}

func (s *Server) protocolDeviceCommand(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	var command map[string]any
	if decode(w, r, &command) != nil {
		return
	}
	if strings.TrimSpace(firstNonBlankString(command["type"])) == "" {
		problem(w, 422, "请填写协议包支持的命令 type")
		return
	}
	if command["confirmed"] != true {
		problem(w, 422, "请人工确认设备命令")
		return
	}
	delete(command, "confirmed")
	profileID := r.PathValue("id")
	var p model.DeviceAccessProfile
	var err error
	if productID, ok := model.ProductListenerProductID(profileID); ok {
		prod, prodErr := s.engine.Repo.GetProduct(r.Context(), claims(r).TenantID, productID)
		if prodErr != nil {
			problem(w, 404, "接入实例不存在")
			return
		}
		var enabled bool
		p, enabled = prod.ListenerProfile()
		if !enabled {
			problem(w, 422, "接入实例已停用")
			return
		}
	} else {
		p, err = s.engine.Repo.GetDeviceAccessProfile(r.Context(), claims(r).TenantID, profileID)
		if err != nil {
			problem(w, 404, "接入实例不存在")
			return
		}
	}
	if !p.Enabled {
		problem(w, 422, "接入实例已停用")
		return
	}
	if p.EdgeNodeID != "" {
		problem(w, 422, "边缘节点功能已移除，不能执行旧现场命令")
		return
	}
	if s.protocolListeners == nil {
		problem(w, 503, "通用协议接入服务未启动")
		return
	}
	delete(command, "requestId")
	delete(command, "_scheduled")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := s.protocolListeners.Command(ctx, claims(r).TenantID, r.PathValue("id"), r.PathValue("deviceId"), command)
	if errors.Is(err, protocolruntime.ErrListenerNotLocal) {
		// With access coordination the request was routed to the lease
		// holder; reaching here means no replica currently runs the listener.
		if s.cfg.AccessCoordination {
			problem(w, http.StatusServiceUnavailable, "该接入点的监听当前没有在任何接入副本上运行，设备连接不在线；请确认接入点已启用并稍后重试")
		} else {
			problem(w, http.StatusConflict, "该接入点的设备连接不在处理本请求的副本上；多副本部署请开启接入协调（IOT_ACCESS_COORDINATION），或改为单副本运行接入网关")
		}
		return
	}
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	s.audit(r, "protocol.command", "device", r.PathValue("deviceId"), map[string]any{"profileId": r.PathValue("id"), "commandType": command["type"]})
	write(w, 200, result)
}

func firstNonBlankString(value any) string { text, _ := value.(string); return text }

func validateListenerProfile(v model.DeviceAccessProfile) error {
	if !protocolSegmentV2.MatchString(v.ID) || v.ProductID == "" || v.ProtocolID == "" || v.ProtocolVersion == "" {
		return errors.New("接入实例标识、产品和协议版本不能为空")
	}
	if v.Network != "tcp" && v.Network != "udp" {
		return errors.New("监听网络须为 tcp 或 udp")
	}
	if v.ConnectionMode != "dial" && net.ParseIP(v.Host) == nil {
		return errors.New("监听地址须为本机 IP，例如 0.0.0.0 或 127.0.0.1")
	}
	if v.Port < 1 || v.Port > 65535 {
		return errors.New("监听端口须为 1 至 65535")
	}
	if v.TimeoutMs < 1 || v.TimeoutMs > 30000 {
		return errors.New("命令超时须为 1 至 30000 毫秒")
	}
	return nil
}

func listenerSupports(release model.ProtocolRelease, network string) bool {
	transport := strings.ToUpper(release.Transport)
	return release.ParserType == parser.GoProtocolParserName && release.Artifact["runtime"] == protocolworker.Runtime &&
		protocolworker.HasCapability(release, "ingress") && (transport == strings.ToUpper(network) || transport == "TCP_UDP")
}
