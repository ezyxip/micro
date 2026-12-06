package servicehttp

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Listener pairs an HTTP server with its blocking serve function.
type Listener struct {
	Server *http.Server
	Serve  func() error
}

// Run serves all listeners and shuts them down together on cancellation or failure.
func Run(ctx context.Context, listeners ...Listener) error {
	failed := make(chan error, len(listeners))
	for _, listener := range listeners {
		go func() { failed <- listener.Serve() }()
	}
	remaining := len(listeners)
	var err error
	select {
	case <-ctx.Done():
	case result := <-failed:
		remaining--
		if !errors.Is(result, http.ErrServerClosed) {
			err = result
		}
	}
	timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stopped := make(chan error, len(listeners))
	for _, listener := range listeners {
		go func() {
			if err := listener.Server.Shutdown(timeout); err != nil {
				stopped <- errors.Join(err, listener.Server.Close())
				return
			}
			stopped <- nil
		}()
	}
	for range listeners {
		err = errors.Join(err, <-stopped)
	}
	for range remaining {
		if result := <-failed; !errors.Is(result, http.ErrServerClosed) {
			err = errors.Join(err, result)
		}
	}
	return err
}
