package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// dnsfwd is a deliberate split of privileges: macOS only routes lookups to port
// 53, binding 53 needs root, but the core that resolves should keep running as
// the user — running it as root made it write state, cache and logs as root and
// left the desktop app unable to update its own files. So root runs this relay
// and the resolving stays in the unprivileged core on 1053.
const dnsfwdDefaultUpstream = "127.0.0.1:1053"

func setupDNSFwdFlags(fs *flag.FlagSet, o *options) {
	fs.StringVar(&o.dnsFwdListen, "listen", "127.0.0.1:53", "")
	fs.StringVar(&o.dnsFwdUpstream, "upstream", dnsfwdDefaultUpstream, "")
}

func runDNSFwdCmd(ctx context.Context, o options) error {
	listen := o.dnsFwdListen
	if listen == "" {
		listen = "127.0.0.1:53"
	}
	upstream := o.dnsFwdUpstream
	if upstream == "" {
		upstream = dnsfwdDefaultUpstream
	}

	udpAddr, err := net.ResolveUDPAddr("udp", listen)
	if err != nil {
		return fmt.Errorf("dns relay: %w", err)
	}
	udpConn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return fmt.Errorf("dns relay: bind %s: %w", listen, err)
	}
	tcpListener, tcpErr := net.Listen("tcp", listen)
	if tcpErr != nil {
		// TCP is only needed for truncated answers; UDP keeps working without it.
		fmt.Fprintln(os.Stderr, errPal.warn("dns relay: TCP listener unavailable: "+tcpErr.Error()))
	}
	stageMsg(fmt.Sprintf("DNS 中继 %s → %s", listen, upstream))

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		_ = udpConn.Close()
		if tcpListener != nil {
			_ = tcpListener.Close()
		}
	}()

	if tcpListener != nil {
		go serveDNSTCP(ctx, tcpListener, upstream)
	}

	buf := make([]byte, 4096)
	for {
		n, from, readErr := udpConn.ReadFromUDP(buf)
		if readErr != nil {
			if ctx.Err() != nil || errors.Is(readErr, net.ErrClosed) {
				break
			}
			var netErr net.Error
			if errors.As(readErr, &netErr) && netErr.Timeout() {
				continue
			}
			break
		}
		query := append([]byte(nil), buf[:n]...)
		go answerDNS(udpConn, from, upstream, query)
	}
	// Let in-flight answers finish before the process exits.
	time.Sleep(50 * time.Millisecond)
	return nil
}

func answerDNS(conn *net.UDPConn, from *net.UDPAddr, upstream string, query []byte) {
	reply, err := exchangeUDP(upstream, query)
	if err != nil {
		return
	}
	_, _ = conn.WriteToUDP(reply, from)
}

func exchangeUDP(upstream string, query []byte) ([]byte, error) {
	conn, err := net.DialTimeout("udp", upstream, 3*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	reply := make([]byte, 4096)
	n, err := conn.Read(reply)
	if err != nil {
		return nil, err
	}
	return reply[:n], nil
}

func serveDNSTCP(ctx context.Context, listener net.Listener, upstream string) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			up, err := net.DialTimeout("tcp", upstream, 3*time.Second)
			if err != nil {
				return
			}
			defer up.Close()
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(up, c); done <- struct{}{} }()
			go func() { _, _ = io.Copy(c, up); done <- struct{}{} }()
			<-done
		}(conn)
	}
}
