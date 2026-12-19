package agentcli

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"vernier/internal/agentcli/deskclient"
)

var portRetryBackoffs = []time.Duration{
	150 * time.Millisecond,
	350 * time.Millisecond,
}

func (c *client) rebindPort(port int) {
	if c == nil || !deskclient.ValidPort(port) {
		return
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", port)
	if c.origin == origin {
		return
	}
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
	if c.stream != nil {
		c.stream.CloseIdleConnections()
	}
	c.origin = origin
	c.http, c.stream = deskclient.BuildDeskHTTPClients(origin)
}

func (c *client) tryReResolvePort() bool {
	if c == nil || !c.autoPort {
		return false
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	nextPort, ok := lookupLivePortFn.ReResolveLiveClientPort(cwd, c.origin)
	if !ok {
		return false
	}
	c.rebindPort(nextPort)
	return true
}

func (c *client) doDesk(ctx context.Context, method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	res, err := c.doDeskOnce(ctx, method, rawPath, data, bearer)
	if err == nil || !c.autoPort || !deskclient.IsConnectionRefused(err) {
		return res, err
	}
	for _, backoff := range portRetryBackoffs {
		if !c.tryReResolvePort() {
			if sleepErr := deskclient.SleepWithContext(ctx, backoff); sleepErr != nil {
				return nil, sleepErr
			}
			c.tryReResolvePort()
		}
		res, err = c.doDeskOnce(ctx, method, rawPath, data, bearer)
		if err == nil || !deskclient.IsConnectionRefused(err) {
			return res, err
		}
	}
	return nil, err
}

func (c *client) doDeskOnce(ctx context.Context, method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	return deskclient.Do(ctx, c.origin, c.http, c.applyHeaders, method, rawPath, data, bearer)
}
