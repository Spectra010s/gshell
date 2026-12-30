package ssh

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Forward describes one local port relayed to Cloud Shell localhost.
type Forward struct {
	Bind       string
	LocalPort  int
	RemotePort int
}

// ParseForward parses "remote:local". The remote port is on Cloud Shell localhost.
func ParseForward(spec, bind string) (Forward, error) {
	parts := strings.Split(spec, ":")
	if len(parts) != 2 {
		return Forward{}, fmt.Errorf("invalid forward spec: %s", spec)
	}

	f := Forward{Bind: bind}
	var err error
	if f.RemotePort, err = parsePort(parts[0]); err != nil {
		return Forward{}, fmt.Errorf("invalid remote port: %s", parts[0])
	}
	if f.LocalPort, err = parsePort(parts[1]); err != nil {
		return Forward{}, fmt.Errorf("invalid local port: %s", parts[1])
	}
	return f, nil
}

func parsePort(s string) (int, error) {
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("invalid port: %s", s)
	}
	return p, nil
}

func (f Forward) localAddr() string {
	return net.JoinHostPort(f.Bind, strconv.Itoa(f.LocalPort))
}

func (f Forward) remoteAddr() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(f.RemotePort))
}

// ForwardLocal listens on each local port and relays connections to Cloud Shell
// localhost. connect is called on start and again whenever the SSH connection
// drops, so the forwards survive network changes. It blocks until ctx is canceled.
func ForwardLocal(ctx context.Context, connect func(context.Context) (*ssh.Client, error), forwards []Forward, diag io.Writer) error {
	var mu sync.Mutex
	say := func(format string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(diag, format+"\n", a...)
	}

	var listeners []net.Listener
	closeAll := func() {
		for _, l := range listeners {
			l.Close()
		}
	}
	defer closeAll()

	for _, f := range forwards {
		l, err := net.Listen("tcp", f.localAddr())
		if err != nil {
			return fmt.Errorf("failed to listen on %s: %w", f.localAddr(), err)
		}
		listeners = append(listeners, l)
	}

	var current *ssh.Client
	getClient := func() *ssh.Client {
		mu.Lock()
		defer mu.Unlock()
		return current
	}
	setClient := func(c *ssh.Client) {
		mu.Lock()
		current = c
		mu.Unlock()
	}

	var connMu sync.Mutex
	var active []net.Conn
	closeActive := func() {
		connMu.Lock()
		for _, c := range active {
			c.Close()
		}
		connMu.Unlock()
	}

	var wg sync.WaitGroup

	for i, l := range listeners {
		f := forwards[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				local, err := l.Accept()
				if err != nil {
					return
				}
				connMu.Lock()
				active = append(active, local)
				connMu.Unlock()
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer func() {
						connMu.Lock()
						for i, c := range active {
							if c == local {
								active = append(active[:i], active[i+1:]...)
								break
							}
						}
						connMu.Unlock()
					}()
					c := getClient()
					if c == nil {
						say("failed to forward remote port %d: not connected", f.RemotePort)
						local.Close()
						return
					}
					remote, err := c.Dial("tcp", f.remoteAddr())
					if err != nil {
						say("failed to forward remote port %d: %v", f.RemotePort, err)
						local.Close()
						return
					}
					relay(local, remote)
				}()
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		reconnected := false
		for {
			if ctx.Err() != nil {
				return
			}
			c, err := connect(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				say("failed to connect to cloud shell: %v", err)
				if !sleepCtx(ctx, 3*time.Second) {
					return
				}
				continue
			}
			setClient(c)
			if reconnected {
				say("reconnected to cloud shell")
			} else {
				for _, f := range forwards {
					say("Forwarding ports: remote %d <=> local %s", f.RemotePort, f.localAddr())
				}
			}

			closed := make(chan struct{})
			go func() {
				_ = c.Wait()
				close(closed)
			}()

			ticker := time.NewTicker(60 * time.Second)
			lost := false
			misses := 0
			for {
				select {
				case <-ctx.Done():
					ticker.Stop()
					c.Close()
					setClient(nil)
					return
				case <-closed:
					lost = true
				case <-ticker.C:
					// Cloud Shell's sshd answers REQUEST_FAILURE to this request;
					// only a transport error means the connection is not responding.
					_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
					if err != nil {
						misses++
						lost = misses >= 3
					} else {
						misses = 0
					}
				}
				if lost {
					ticker.Stop()
					setClient(nil)
					c.Close()
					reconnected = true
					say("connection lost, reconnecting")
					if !sleepCtx(ctx, 3*time.Second) {
						return
					}
					break
				}
			}
		}
	}()

	<-ctx.Done()
	closeAll()
	closeActive()
	if c := getClient(); c != nil {
		c.Close()
	}
	wg.Wait()
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func relay(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		copyHalf(a, b)
	}()
	go func() {
		defer wg.Done()
		copyHalf(b, a)
	}()
	wg.Wait()
	a.Close()
	b.Close()
}

func copyHalf(dst, src net.Conn) {
	io.Copy(dst, src)
	if c, ok := dst.(interface{ CloseWrite() error }); ok {
		c.CloseWrite()
	}
}
