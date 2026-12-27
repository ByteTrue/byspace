package server

import (
	"context"
	"net"
	"net/http"
	"sync"

	"github.com/ByteTrue/byspace/internal/daemonapi"
)

// Owner IPC listener, ported from owner-ipc.ts.
//
// Local CLI, tray and desktop doors reach a password-protected daemon through this listener. The
// OS proves ownership of the socket/pipe; HTTP headers and peer addresses never do. A connection
// accepted here is marked in its request context, which is the only source of owner authority.

type ownerConn struct {
	net.Conn
}

type OwnerListener struct {
	net.Listener
	endpoint  string
	cleanup   func() error
	closeOnce sync.Once
	closeErr  error
}

// Endpoint is the published unix socket or Windows named-pipe path.
func (l *OwnerListener) Endpoint() string { return l.endpoint }

func (l *OwnerListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &ownerConn{Conn: conn}, nil
}

func (l *OwnerListener) Close() error {
	l.closeOnce.Do(func() {
		closeErr := l.Listener.Close()
		var cleanupErr error
		if l.cleanup != nil {
			cleanupErr = l.cleanup()
		}
		if closeErr != nil {
			l.closeErr = closeErr
		} else {
			l.closeErr = cleanupErr
		}
	})
	return l.closeErr
}

// DialOwnerEndpoint connects to a published owner IPC endpoint: a unix socket on Unix or a
// Windows named pipe protected by an owner-only DACL.
func DialOwnerEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	return daemonapi.DialOwnerEndpoint(ctx, endpoint)
}

// StartOwnerListener binds the owner-only unix socket (mode 0600 in a 0700 user-owned runtime
// directory) or, on Windows, a fresh random named pipe restricted to the current user. It removes
// a stale socket safely and refuses to replace anything that is not a stale socket or is still in
// use.
func StartOwnerListener(homeDir string) (*OwnerListener, error) {
	spec, err := resolveOwnerEndpoint(homeDir)
	if err != nil {
		return nil, err
	}
	if spec.prepare != nil {
		if err := spec.prepare(); err != nil {
			return nil, err
		}
	}
	ln, err := listenOwnerEndpoint(spec.endpoint)
	if err != nil {
		return nil, err
	}
	if spec.secure != nil {
		if err := spec.secure(); err != nil {
			_ = ln.Close()
			if spec.cleanup != nil {
				_ = spec.cleanup()
			}
			return nil, err
		}
	}
	return &OwnerListener{Listener: ln, endpoint: spec.endpoint, cleanup: spec.cleanup}, nil
}

type ownerContextKey struct{}

// OwnerConnContext is intended for http.Server.ConnContext so requests accepted by an
// OwnerListener carry the owner marker into ServeHTTP.
func OwnerConnContext(ctx context.Context, conn net.Conn) context.Context {
	if _, ok := conn.(*ownerConn); ok {
		return context.WithValue(ctx, ownerContextKey{}, true)
	}
	return ctx
}

// IsOwnerRequest reports whether this HTTP request arrived over the owner IPC listener.
func IsOwnerRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	owner, _ := r.Context().Value(ownerContextKey{}).(bool)
	return owner
}

func (s *Server) markOwnerSink(sink frameSink) {
	s.mu.Lock()
	if s.ownerSinks == nil {
		s.ownerSinks = make(map[frameSink]bool)
	}
	s.ownerSinks[sink] = true
	s.mu.Unlock()
}

func (s *Server) sinkIsOwner(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ownerSinks != nil && s.ownerSinks[sink]
}

type ownerEndpointSpec struct {
	endpoint string
	prepare  func() error
	secure   func() error
	cleanup  func() error
}
