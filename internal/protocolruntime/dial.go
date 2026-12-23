package protocolruntime

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

type IngestFunc func(context.Context, model.RawMessage) error

// Store is the part of the platform store the protocol runtime uses: device
// registration, templates, protocol releases, access profiles and execution
// leases.
type Store interface {
	ports.DeviceStore
	ports.ProductStore
	ports.ProtocolStore
	ports.OperationsStore
}

// ResolveAllowedTarget pins a resolved address before protocol libraries connect.
func ResolveAllowedTarget(ctx context.Context, host string, allowedCIDRs []string) (string, error) {
	host = strings.TrimSpace(host)
	if len(allowedCIDRs) == 0 {
		return host, nil
	}
	networks := make([]*net.IPNet, 0, len(allowedCIDRs))
	for _, value := range allowedCIDRs {
		_, network, err := net.ParseCIDR(strings.TrimSpace(value))
		if err != nil {
			return "", fmt.Errorf("invalid configured allowed CIDR %q", value)
		}
		networks = append(networks, network)
	}
	addresses := []net.IP{}
	if literal := net.ParseIP(host); literal != nil {
		addresses = append(addresses, literal)
	} else {
		resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return "", fmt.Errorf("resolve target host: %w", err)
		}
		for _, address := range resolved {
			addresses = append(addresses, address.IP)
		}
	}
	for _, address := range addresses {
		for _, network := range networks {
			if network.Contains(address) {
				return address.String(), nil
			}
		}
	}
	return "", fmt.Errorf("target host %q is outside allowed CIDRs", host)
}

func limitError(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max]
}

// SetAllowedCIDRs configures the outbound network policy for dial-mode listeners.
func (r *Listeners) SetAllowedCIDRs(cidrs []string) { r.allowedCIDRs = append([]string(nil), cidrs...) }

func (h *protocolListener) dial() {
	backoff := time.Second
	for h.ctx.Err() == nil {
		p := h.snapshot()
		ctx, cancel := context.WithTimeout(h.ctx, time.Duration(max(1, p.TimeoutMs))*time.Millisecond)
		host, err := ResolveAllowedTarget(ctx, p.Host, h.owner.allowedCIDRs)
		var conn net.Conn
		if err == nil {
			conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(p.Port)))
		}
		cancel()
		if err == nil {
			s := h.newSession(conn.RemoteAddr().String(), conn, nil)
			h.mu.Lock()
			if h.ctx.Err() != nil {
				h.mu.Unlock()
				conn.Close()
				return
			}
			h.lastError = ""
			h.sessions[s.remote] = s
			h.mu.Unlock()
			if len(h.snapshot().Queries) > 0 {
				s.ensurePoll()
			}
			s.receiveTCP()
			backoff = time.Second
		} else {
			h.mu.Lock()
			h.lastError = limitError(err.Error(), 512)
			h.mu.Unlock()
		}
		timer := time.NewTimer(backoff)
		select {
		case <-h.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(30*time.Second, backoff*2)
	}
}

func (s *listenerSession) ensurePoll() {
	if s.polling.CompareAndSwap(false, true) {
		go s.poll()
	}
}

func (s *listenerSession) poll() {
	defer s.polling.Store(false)
	last := map[string]time.Time{}
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-s.host.ctx.Done():
			return
		case now := <-timer.C:
			p := s.host.snapshot()
			if len(p.Queries) == 0 {
				return
			}
			s.mu.Lock()
			device := s.deviceID
			s.mu.Unlock()
			if device == "" && p.ConnectionMode == "dial" {
				device = p.DeviceID
			}
			nextWait := 2 * time.Second
			if device == "" {
				nextWait = 200 * time.Millisecond
			} else {
				for _, query := range p.Queries {
					interval := time.Duration(max(1, query.IntervalSec)) * time.Second
					elapsed := now.Sub(last[query.Type])
					if elapsed < interval {
						if rem := interval - elapsed; rem < nextWait {
							nextWait = rem
						}
						continue
					}
					command := map[string]any{}
					for k, v := range query.Params {
						command[k] = v
					}
					command["type"] = query.Type
					command["_scheduled"] = true
					last[query.Type] = now
					_, err := s.host.owner.Command(s.host.ctx, p.TenantID, p.ID, device, command)
					if err != nil {
						s.host.owner.warn("scheduled protocol query", err)
					}
					select {
					case <-s.done:
						return
					default:
					}
					if interval < nextWait {
						nextWait = interval
					}
				}
			}
			if nextWait < 200*time.Millisecond {
				nextWait = 200 * time.Millisecond
			}
			timer.Reset(nextWait)
		}
	}
}
