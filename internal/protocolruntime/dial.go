package protocolruntime

import (
	"context"
	"net"
	"strconv"
	"time"
)

// SetAllowedCIDRs uses the same outbound network policy as central Modbus.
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
