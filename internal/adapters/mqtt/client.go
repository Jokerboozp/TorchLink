package mqttadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"iot-platform/internal/model"
)

type Client struct {
	subscribed   atomic.Int64
	conn         net.Conn
	connMu       sync.Mutex
	inbox        *durableInbox
	ctx          context.Context
	cancel       context.CancelFunc
	routeMu      sync.RWMutex
	routes       map[string]ingressHandler
	filters      map[string]byte
	reconnecting atomic.Bool
	sharedGroup  string
	broker       string
	clientID     string
	credentials  mqtt.CredentialsProvider
	client       mqtt.Client
	log          *slog.Logger
	jobs         chan func()
	stop         chan struct{}
	stopOnce     sync.Once
}

func (c *Client) logger() *slog.Logger {
	if c.log != nil {
		return c.log
	}
	return slog.Default()
}

func New(broker, user, password, clientID string) (*Client, error) {
	return NewWithCredentials(broker, clientID, func() (string, string) { return user, password })
}

func NewWithCredentials(broker, clientID string, credentials mqtt.CredentialsProvider) (*Client, error) {
	return newClient(broker, clientID, credentials, nil)
}
func newClient(broker, clientID string, credentials mqtt.CredentialsProvider, inbox *durableInbox) (*Client, error) {
	ctx, cancel := context.WithCancel(context.Background())
	adapter := &Client{log: slog.Default(), broker: broker, credentials: credentials, inbox: inbox, ctx: ctx, cancel: cancel, routes: map[string]ingressHandler{}, filters: map[string]byte{}}
	if inbox == nil {
		adapter.startDispatch()
	} else {
		adapter.stop = make(chan struct{})
	}
	adapter.clientID = clientID
	opts := mqtt.NewClientOptions().AddBroker(broker).SetClientID(clientID).SetCredentialsProvider(credentials).SetConnectRetry(false).SetAutoReconnect(true).SetMaxReconnectInterval(5 * time.Second).SetOrderMatters(true).SetCleanSession(inbox == nil).SetAutoAckDisabled(inbox != nil)
	opts.SetCustomOpenConnectionFn(adapter.openConnection)
	opts.SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) { adapter.receive(m) })
	opts.SetOnConnectHandler(func(client mqtt.Client) { adapter.subscribed.Store(0); adapter.resubscribe(client) })
	opts.SetConnectionLostHandler(func(mqtt.Client, error) { adapter.subscribed.Store(0) })
	adapter.client = mqtt.NewClient(opts)
	token := adapter.client.Connect()
	if !token.WaitTimeout(10 * time.Second) {
		adapter.Close()
		return nil, fmt.Errorf("mqtt connect timeout")
	}
	if token.Error() != nil {
		adapter.Close()
		return nil, token.Error()
	}
	if inbox != nil {
		inbox.start(adapter)
	}
	return adapter, nil
}

// ClientID is the broker session identity, used to read its broker-side counters.
func (c *Client) ClientID() string { return c.clientID }

func (c *Client) Publish(ctx context.Context, topic string, payload []byte, qos byte, retained bool) error {
	if !c.client.IsConnectionOpen() {
		return fmt.Errorf("mqtt not connected")
	}
	token := c.client.Publish(topic, qos, retained, payload)
	done := token.Done()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return token.Error()
	}
}
func (c *Client) SubscribeRaw(handler func(context.Context, model.RawMessage) error) error {
	return c.register("raw", []string{"/external/raw/#", "/iot/raw/#", "/jetlinks/raw/#"}, func(ctx context.Context, topic string, payload []byte) error {
		raw, err := decodeRawMQTTPayload(payload)
		if err != nil {
			return Reject(err)
		}
		if err := applyRawTopicIdentity(topic, &raw); err != nil {
			return Reject(err)
		}
		if raw.Transport == "" {
			raw.Transport = "MQTT"
		}
		if raw.Source == "" {
			raw.Source = "external-mqtt"
		}
		raw.ReceivedAt = ReceivedAt(ctx)
		if raw.MessageID == "" {
			now := time.Now()
			if raw.ReceivedAt > 0 {
				now = time.UnixMilli(raw.ReceivedAt)
			}
			raw.Normalize(now)
		}
		if err := raw.Validate(); err != nil {
			return Reject(err)
		}
		return handler(ctx, raw)
	})
}

// decodeRawMQTTPayload accepts either a model.RawMessage JSON envelope (with a
// top-level "payload" field) or a raw business payload (JSON or text/bytes)
// published directly by devices using custom Go MQTT protocol packages.
func decodeRawMQTTPayload(payload []byte) (model.RawMessage, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return model.RawMessage{}, fmt.Errorf("empty raw mqtt payload")
	}
	if trimmed[0] == '{' && json.Valid(trimmed) {
		var probe map[string]json.RawMessage
		if json.Unmarshal(trimmed, &probe) == nil {
			if _, hasPayload := probe["payload"]; hasPayload {
				var raw model.RawMessage
				if err := json.Unmarshal(trimmed, &raw); err != nil {
					return model.RawMessage{}, err
				}
				return raw, nil
			}
		}
	}
	raw := model.RawMessage{Transport: "MQTT"}
	if json.Valid(trimmed) {
		raw.PayloadFormat = "json"
		raw.Payload = append(json.RawMessage(nil), trimmed...)
	} else {
		raw.PayloadFormat = "text"
		raw.Payload, _ = json.Marshal(string(payload))
	}
	return raw, nil
}
func (c *Client) SubscribeDeviceState(handler func(context.Context, model.DeviceState) error) error {
	return c.register("state", []string{"/iot/device/state/#"}, func(ctx context.Context, topic string, payload []byte) error {
		var state model.DeviceState
		if err := json.Unmarshal(payload, &state); err != nil {
			return Reject(err)
		}
		if err := applyStateTopicIdentity(topic, &state); err != nil {
			return Reject(err)
		}
		return handler(ctx, state)
	})
}
func topicParts(topic string) []string {
	return strings.Split(strings.Trim(topic, "/"), "/")
}
func applyRawTopicIdentity(topic string, raw *model.RawMessage) error {
	parts := topicParts(topic)
	if len(parts) != 5 || (parts[0] != "external" && parts[0] != "iot" && parts[0] != "jetlinks") || parts[1] != "raw" || parts[2] == "" || parts[3] == "" || parts[4] == "" {
		return fmt.Errorf("expected /external/raw/{tenant}/{product}/{device}, /iot/raw/{tenant}/{product}/{device} or /jetlinks/raw/{tenant}/{product}/{device}")
	}
	raw.TenantID, raw.ProductID, raw.DeviceID = parts[2], parts[3], parts[4]
	return nil
}
func applyStateTopicIdentity(topic string, state *model.DeviceState) error {
	parts := topicParts(topic)
	if len(parts) != 6 || parts[0] != "iot" || parts[1] != "device" || parts[2] != "state" || parts[3] == "" || parts[4] == "" || parts[5] == "" {
		return fmt.Errorf("expected /iot/device/state/{tenant}/{product}/{device}")
	}
	state.TenantID, state.ProductID, state.DeviceID = parts[3], parts[4], parts[5]
	return nil
}
func (c *Client) Health(context.Context) error {
	if c.inbox != nil {
		if err := c.inbox.health(); err != nil {
			return err
		}
	}
	if !c.client.IsConnectionOpen() {
		return fmt.Errorf("mqtt disconnected")
	}
	return nil
}
func (c *Client) Close() error {
	c.stopOnce.Do(func() {
		if c.cancel != nil {
			c.cancel()
		}
		if c.stop != nil {
			close(c.stop)
		}
		if c.client != nil {
			c.client.Disconnect(250)
		}
		if c.inbox != nil {
			c.inbox.close()
		}
	})
	return nil
}

// Legacy embedded constructor only. Production uses the durable inbox and its
// fixed workers; neither path starts an application goroutine per message.
func (c *Client) startDispatch() {
	c.jobs = make(chan func(), 128)
	c.stop = make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			for {
				select {
				case <-c.stop:
					return
				case job := <-c.jobs:
					job()
				}
			}
		}()
	}
}
func (c *Client) enqueue(topic string, job func()) bool {
	select {
	case <-c.stop:
		return false
	default:
	}
	select {
	case c.jobs <- job:
		return true
	default:
		c.logger().Error("MQTT ingress busy: leaving delivery unacknowledged for session redelivery", "topic", topic)
		return false
	}
}

// ConfigureSharedSubscriptions is called before registering subscriptions.
func (c *Client) ConfigureSharedSubscriptions(group string) error {
	if group == "" || len(group) > 64 || strings.ContainsAny(group, "/+#\x00") {
		return fmt.Errorf("invalid MQTT shared subscription group")
	}
	c.sharedGroup = group
	return nil
}
func (c *Client) subscription(topic string) string {
	if c.sharedGroup == "" {
		return topic
	}
	return "$share/" + c.sharedGroup + "/" + topic
}

func (c *Client) SubscriptionCount() int64 {
	if c.client == nil || !c.client.IsConnectionOpen() {
		return 0
	}
	return c.subscribed.Load()
}
