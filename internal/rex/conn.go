package rex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	protocol = "rex.control.v1"
	// The revision of Rex's control API that these messages were written for.
	apiRevision = 31
	dialTimeout = 5 * time.Second
)

// conn is Rex's control connection. One of them carries every question of a
// scan, where the CLI needs a new process for each.
type conn struct {
	ws     *websocket.Conn
	cancel context.CancelFunc

	mu      sync.Mutex
	next    int
	waiting map[string]chan answer
	failed  error
}

type answer struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Payload json.RawMessage `json:"payload"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func dial(ctx context.Context, endpoint string) (*conn, error) {
	socket, ok := strings.CutPrefix(endpoint, "unix://")
	if !ok {
		return nil, errors.New("not a local server: " + endpoint)
	}
	socket, err := url.PathUnescape(socket)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://localhost/api/control", &websocket.DialOptions{
		Subprotocols: []string{protocol},
		HTTPClient: &http.Client{Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "unix", socket)
			},
		}},
	})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(16 << 20)

	hello := map[string]any{
		"type": "hello", "api_revision": apiRevision,
		"client": map[string]string{"kind": "cli", "name": "prx"},
	}
	var welcome struct{ Type, Protocol string }
	err = wsjson.Write(ctx, ws, hello)
	if err == nil {
		err = wsjson.Read(ctx, ws, &welcome)
	}
	if err == nil && (welcome.Type != "welcome" || welcome.Protocol != protocol) {
		err = errors.New("rex: unexpected greeting")
	}
	if err != nil {
		ws.CloseNow()
		return nil, err
	}

	reading, stop := context.WithCancel(context.Background())
	c := &conn{ws: ws, cancel: stop, waiting: map[string]chan answer{}}
	go c.read(reading)
	// Lets this connection ask about every session, without joining one.
	if err := c.call(ctx, "session.attach_all", map[string]string{"event_scope": "session"}, nil); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *conn) read(ctx context.Context) {
	for {
		var a answer
		if err := wsjson.Read(ctx, c.ws, &a); err != nil {
			c.mu.Lock()
			c.failed = errors.New("rex connection: " + err.Error())
			for _, ch := range c.waiting {
				close(ch)
			}
			c.waiting = nil
			c.mu.Unlock()
			return
		}
		if a.Type != "response" {
			continue
		}
		c.mu.Lock()
		if ch, ok := c.waiting[a.ID]; ok {
			delete(c.waiting, a.ID)
			ch <- a
		}
		c.mu.Unlock()
	}
}

func (c *conn) call(ctx context.Context, method string, args, into any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	ch := make(chan answer, 1)
	c.mu.Lock()
	if c.failed != nil {
		c.mu.Unlock()
		return c.failed
	}
	c.next++
	id := strconv.Itoa(c.next)
	c.waiting[id] = ch
	c.mu.Unlock()

	request := map[string]any{"type": "request", "id": id, "method": method}
	if args != nil {
		request["payload"] = args
	}
	if err := wsjson.Write(ctx, c.ws, request); err != nil {
		return errors.New("rex " + method + ": " + err.Error())
	}
	select {
	case <-ctx.Done():
		return errors.New("rex " + method + ": " + ctx.Err().Error())
	case a, ok := <-ch:
		if !ok {
			return errors.New("rex " + method + ": the connection closed")
		}
		if a.Error != nil {
			return errors.New("rex " + method + ": " + a.Error.Message)
		}
		if into == nil {
			return nil
		}
		if err := json.Unmarshal(a.Payload, into); err != nil {
			return errors.New("rex " + method + ": " + err.Error())
		}
		return nil
	}
}

func (c *conn) close() {
	c.cancel()
	c.ws.CloseNow()
}
