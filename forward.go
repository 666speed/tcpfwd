package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

const (
	bufferSize  = 32 * 1024
	idleTimeout = 30 * time.Minute
)

var buffers = sync.Pool{New: func() any { return new([bufferSize]byte) }}

// Every connection has at most one pending write per direction. Backpressure
// propagates to the sender via TCP instead of buffering an unbounded stream.
type proxy struct {
	rule
	*policy
	listener *net.TCPListener

	active, rejected, failed atomic.Int64
	up, down                 atomic.Uint64
}

type policy struct {
	allow allowlist
	limit *shaper
	chunk int
}

func newPolicy(c config) *policy {
	p := &policy{allow: c.allow, chunk: bufferSize}
	if c.low > 0 {
		p.limit = newShaper(c.low, c.high, time.Duration(c.Period)*time.Second, c.Mode == "total")
		p.chunk = min(bufferSize, max(1024, c.low*1000))
	}
	return p
}

func listen(r rule, global *policy) (*proxy, error) {
	addr := netip.MustParseAddrPort(r.Listen)
	network := "tcp4"
	if addr.Addr().Is6() {
		network = "tcp6"
	}
	ln, err := net.ListenTCP(network, net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return nil, err
	}
	return &proxy{rule: r, listener: ln, policy: global}, nil
}

func (p *proxy) serve(slots chan struct{}) error {
	var backoff time.Duration
	for {
		client, err := p.listener.AcceptTCP()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			backoff = min(time.Second, max(5*time.Millisecond, 2*backoff))
			if backoff == time.Second {
				log.Printf("%s 接收连接失败: %v", p.Listen, err)
			}
			time.Sleep(backoff)
			continue
		}
		backoff = 0
		select {
		case slots <- struct{}{}:
			p.active.Add(1)
			go func() {
				defer func() { p.active.Add(-1); <-slots }()
				defer client.Close()
				p.handle(client)
			}()
		default:
			p.rejected.Add(1)
			client.Close()
		}
	}
}

func (p *proxy) handle(client *net.TCPConn) {
	prefix, err := p.allow.inspect(client)
	if err != nil {
		p.rejected.Add(1)
		return
	}
	dialer := net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := dialer.Dial("tcp", p.Target)
	if err != nil {
		if p.failed.Add(1) == 1 {
			log.Printf("%s 首次连接目标失败: %v", p.Listen, err)
		}
		return
	}
	upstream := conn.(*net.TCPConn)
	defer upstream.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A clean EOF only finishes one direction. On a write or read failure,
	// interrupt the other goroutine even if it is queued for bandwidth.
	pump := func(dst, src *net.TCPConn, upload bool, head []byte) {
		if err := p.copyStream(ctx, dst, src, upload, head); err != nil {
			cancel()
			dst.Close()
			src.Close()
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		pump(upstream, client, true, prefix)
	}()
	pump(client, upstream, false, nil)
	<-done
}

func (p *proxy) copyStream(ctx context.Context, dst, src *net.TCPConn, upload bool, head []byte) error {
	var in io.Reader = src
	if len(head) != 0 {
		in = io.MultiReader(bytes.NewReader(head), src)
	}
	counter := &p.down
	if upload {
		counter = &p.up
	}
	buf := buffers.Get().(*[bufferSize]byte)
	defer buffers.Put(buf)
	// Refresh both sockets on traffic in either direction. A long one-way
	// download must not expire because the upload side has gone quiet.
	var refresh time.Time
	for {
		if now := time.Now(); !now.Before(refresh) {
			src.SetDeadline(now.Add(idleTimeout))
			dst.SetDeadline(now.Add(idleTimeout))
			refresh = now.Add(10 * time.Second)
		}
		n, readErr := in.Read(buf[:p.chunk])
		if n > 0 {
			if p.limit != nil {
				if err := p.limit.wait(ctx, upload, n); err != nil {
					return err
				}
			}
			written, err := dst.Write(buf[:n])
			counter.Add(uint64(written))
			if err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return dst.CloseWrite()
		}
		if readErr != nil {
			return readErr
		}
	}
}

func (p *policy) status() string {
	speed := "不限速"
	if p.limit != nil {
		up, down := p.limit.currentRates()
		speed = fmt.Sprintf("上限 ↑%d ↓%d Mbps", up, down)
		if p.limit.combined {
			speed = fmt.Sprintf("合计上限 %d Mbps", up)
		}
	}
	return speed
}

func (p *proxy) status() string {
	return fmt.Sprintf("%s 连接 %d ↑%.1f MB ↓%.1f MB 拒绝 %d 目标失败 %d",
		p.Listen, p.active.Load(), float64(p.up.Load())/1e6,
		float64(p.down.Load())/1e6, p.rejected.Load(), p.failed.Load())
}
