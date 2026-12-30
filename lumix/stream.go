package lumix

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultStreamPort is the UDP port the phone app asks the camera to stream to.
const DefaultStreamPort = 49199

// Stream receives the camera's live view. The camera sends one UDP datagram
// per frame to whoever last called startstream: a short binary header followed
// by a complete JPEG. It stops sending unless it keeps hearing from the client,
// so Run polls the camera every few seconds.
type Stream struct {
	c    *Client
	port int

	mu     sync.Mutex
	cond   *sync.Cond
	frame  []byte
	seq    uint64
	last   time.Time
	closed bool
	paused atomic.Bool
}

// SetPaused stops (or resumes) the requests that keep the live view going.
// Pause it while the camera is known to be away, so it is not polled.
func (s *Stream) SetPaused(p bool) { s.paused.Store(p) }

// NewStream prepares a live view receiver on the given local UDP port
// (0 means DefaultStreamPort).
func NewStream(c *Client, port int) *Stream {
	if port == 0 {
		port = DefaultStreamPort
	}
	s := &Stream{c: c, port: port}
	s.cond = sync.NewCond(&s.mu)
	return s
}

// Run receives frames until ctx is cancelled, then tells the camera to stop.
func (s *Stream) Run(ctx context.Context) error {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: s.port})
	if err != nil {
		return err
	}
	defer func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.cond.Broadcast()
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	go s.keepAlive(ctx)

	buf := make([]byte, 65536)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				sctx, c2 := context.WithTimeout(context.Background(), 2*time.Second)
				s.c.Raw(sctx, P{"mode", "stopstream"})
				c2()
				return nil
			}
			return err
		}
		if jpeg := ExtractJPEG(buf[:n]); jpeg != nil {
			s.mu.Lock()
			s.frame = bytes.Clone(jpeg)
			s.seq++
			s.last = time.Now()
			s.mu.Unlock()
			s.cond.Broadcast()
		}
	}
}

// keepAlive (re)starts the stream whenever frames are not arriving and
// otherwise polls getstate, which is what keeps the camera streaming.
func (s *Stream) keepAlive(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		s.mu.Lock()
		stale := time.Since(s.last) > 3*time.Second
		s.mu.Unlock()
		if !s.paused.Load() {
			rctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			if stale {
				s.c.Raw(rctx, P{"mode", "startstream"}, P{"value", strconv.Itoa(s.port)})
			} else {
				s.c.Raw(rctx, P{"mode", "getstate"})
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ErrStreamClosed is returned by Next once Run has ended.
var ErrStreamClosed = errors.New("live view stopped")

// Next blocks until a frame newer than after is available and returns it with
// its sequence number. Pass 0 to get the latest frame as soon as there is one.
func (s *Stream) Next(ctx context.Context, after uint64) ([]byte, uint64, error) {
	stop := context.AfterFunc(ctx, func() {
		s.mu.Lock() // so the wakeup cannot slip between the check and Wait
		s.mu.Unlock()
		s.cond.Broadcast()
	})
	defer stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.seq <= after || s.frame == nil {
		if s.closed {
			return nil, 0, ErrStreamClosed
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		s.cond.Wait()
	}
	return s.frame, s.seq, nil
}

// ExtractJPEG returns the JPEG carried by a live view datagram, or nil. The
// header length varies by model and firmware (roughly 130-320 bytes), so the
// image is located by its start-of-image marker followed by another marker.
func ExtractJPEG(pkt []byte) []byte {
	for i := 0; i+3 < len(pkt); i++ {
		if pkt[i] == 0xFF && pkt[i+1] == 0xD8 && pkt[i+2] == 0xFF {
			return pkt[i:]
		}
	}
	return nil
}
