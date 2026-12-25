package ssh

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// ServeSocks listens on port inside Cloud Shell and dials SOCKS5 targets from
// the local machine, so traffic exits through the user's own connection.
func ServeSocks(ctx context.Context, client *ssh.Client, port int, diag io.Writer) error {
	var mu sync.Mutex
	say := func(format string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(diag, format+"\n", a...)
	}

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	listener, err := client.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("failed to listen on cloud shell %s: %w", addr, err)
	}
	defer listener.Close()
	say("SOCKS proxy: remote %s <=> local internet", addr)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		<-ctx.Done()
		listener.Close()
		client.Close()
	}()

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ok, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
				if err != nil || !ok {
					say("ssh connection lost")
					cancel()
					return
				}
			}
		}
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			cancel()
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			handleSocks(conn, say)
		}()
	}

	wg.Wait()
	return nil
}

func handleSocks(conn net.Conn, say func(string, ...any)) {
	defer conn.Close()
	r := bufio.NewReader(conn)

	var greeting [2]byte
	if _, err := io.ReadFull(r, greeting[:]); err != nil || greeting[0] != 5 {
		return
	}
	methods := make([]byte, greeting[1])
	if _, err := io.ReadFull(r, methods); err != nil {
		return
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return
	}

	var req [4]byte
	if _, err := io.ReadFull(r, req[:]); err != nil || req[0] != 5 || req[1] != 1 {
		writeSocksReply(conn, 7)
		return
	}

	host, err := readSocksAddr(r, req[3])
	if err != nil {
		writeSocksReply(conn, 8)
		return
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(r, portBuf[:]); err != nil {
		writeSocksReply(conn, 8)
		return
	}
	port := binary.BigEndian.Uint16(portBuf[:])

	target, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		say("socks connect to %s:%d failed: %v", host, port, err)
		writeSocksReply(conn, 5)
		return
	}
	if err := writeSocksReply(conn, 0); err != nil {
		target.Close()
		return
	}
	relay(conn, target)
}

func readSocksAddr(r *bufio.Reader, atyp byte) (string, error) {
	switch atyp {
	case 1:
		var ip [4]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return "", err
		}
		return net.IP(ip[:]).String(), nil
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return "", err
		}
		host := make([]byte, n[0])
		if _, err := io.ReadFull(r, host); err != nil {
			return "", err
		}
		return string(host), nil
	case 4:
		var ip [16]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return "", err
		}
		return net.IP(ip[:]).String(), nil
	default:
		return "", fmt.Errorf("unsupported address type: %d", atyp)
	}
}

func writeSocksReply(conn net.Conn, rep byte) error {
	_, err := conn.Write([]byte{5, rep, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}
